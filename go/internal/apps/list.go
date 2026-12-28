// Package apps = phần đọc của docker_client.py: danh sách app (list_all_apps), app theo tên, thao tác container.
// JSON trả về giữ đúng tên trường + thứ tự khoá của bản Python (Home OS đọc các trường này).
package apps

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// Service gom mọi thứ cần để đọc danh sách app.
type Service struct {
	Docker        *docker.Client
	DB            *db.DB
	CasaOSAppsDir string
	AppDataDir    string
	Version       string // APP_VERSION
	Hostname      string // socket.gethostname()
	Now           func() time.Time
	// ComposeProjects = COMPOSE_PROJECTS: file compose (đường dẫn host) → tên project (stack Portainer).
	ComposeProjects map[string]string
	composeSets     map[string]composeSet // tên container → app chạy từ NHIỀU file compose (cập nhật mỗi lần liệt kê app)
	composes        composeCache
	projMu          sync.Mutex
}

// New dựng Service.
func New(d *db.DB, dk *docker.Client, casaos, appdata, version string) *Service {
	h, _ := os.Hostname()
	return &Service{Docker: dk, DB: d, CasaOSAppsDir: casaos, AppDataDir: appdata, Version: version, Hostname: h,
		Now: time.Now, ComposeProjects: map[string]string{}}
}

// App = một mục của danh sách (Ordered giữ thứ tự khoá) + vài trường đọc nhanh.
type App struct {
	jsonx.Ordered
	Name, ID, Title, Status, Source, ComposePath, CheckedAt string
	HasUpdate                                               bool
}

// List = kết quả list_all_apps().
type List struct {
	Environment, LastChecked string
	Summary                  jsonx.Ordered
	Apps                     []*App
}

// JSON = dict trả về của list_all_apps (khoá: environment, last_checked, summary, apps).
func (l *List) JSON() jsonx.Ordered {
	apps := make([]any, len(l.Apps))
	for i, a := range l.Apps {
		apps[i] = a.Ordered
	}
	return jsonx.Ordered{{Key: "environment", Val: l.Environment}, {Key: "last_checked", Val: l.LastChecked},
		{Key: "summary", Val: l.Summary}, {Key: "apps", Val: apps}}
}

// ---- bảng nhãn / phiên bản ----

var baseDistroRefs = map[string]bool{"ubuntu": true, "debian": true, "alpine": true, "fedora": true, "centos": true,
	"rockylinux": true, "almalinux": true, "archlinux": true, "opensuse": true}
var UbuntuReleaseRe = regexp.MustCompile(`^(1[4-9]|[2-3]\d)\.(04|10)$`)
var distroVersionRe = regexp.MustCompile(`^\d{1,2}(\.\d{1,2})?$`)

// GenericVersions = GENERIC_VERSIONS.
var GenericVersions = map[string]bool{"": true, "unknown": true, "none": true, "latest": true, "main": true, "master": true,
	"edge": true, "stable": true, "dev": true, "nightly": true, "beta": true}

// VersionFromLabels = version_from_labels().
func VersionFromLabels(labels map[string]string) string {
	baseRef := strings.ToLower(strings.TrimSpace(labels["org.opencontainers.image.ref.name"]))
	for _, k := range []string{"org.opencontainers.image.version", "build_version", "org.label-schema.version", "io.hass.version", "version"} {
		v := strings.TrimSpace(labels[k])
		if v == "" || GenericVersions[strings.ToLower(v)] {
			continue
		}
		if k == "org.opencontainers.image.version" && ((baseDistroRefs[baseRef] && distroVersionRe.MatchString(v)) || UbuntuReleaseRe.MatchString(v)) {
			continue
		}
		return v
	}
	return ""
}

// DetectRealVersion = detect_real_version().
func DetectRealVersion(imageTags []string, labels, imageLabels map[string]string) string {
	merged := map[string]string{}
	for k, v := range imageLabels {
		merged[k] = v
	}
	for k, v := range labels {
		merged[k] = v
	}
	if v := VersionFromLabels(merged); v != "" {
		return v
	}
	if len(imageTags) > 0 {
		p := strings.Split(imageTags[0], ":")
		return p[len(p)-1]
	}
	return "latest"
}

func firstHostPort(ports docker.Obj) string {
	keys := make([]string, 0, len(ports))
	for k := range ports {
		keys = append(keys, k)
	}
	// dict của Python theo thứ tự JSON của Docker (Go map không giữ): Docker trả khoá đã sắp xếp
	sort.Strings(keys)
	for _, k := range keys {
		if b, ok := ports[k].([]any); ok && len(b) > 0 {
			if m, ok := b[0].(map[string]any); ok {
				if hp, _ := m["HostPort"].(string); hp != "" {
					return hp
				}
			}
		}
	}
	return ""
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// detectAppDataPath = _detect_appdata_path().
func (s *Service) detectAppDataPath(mounts []any, project, cname string) string {
	base := resolveLoose(s.AppDataDir)
	for _, x := range mounts {
		m, _ := x.(map[string]any)
		src, _ := m["Source"].(string)
		if src == "" {
			continue
		}
		p := resolveLoose(src)
		if p != base && strings.HasPrefix(p, strings.TrimSuffix(base, "/")+"/") {
			rel := strings.TrimPrefix(p, strings.TrimSuffix(base, "/")+"/")
			top := filepath.Join(base, strings.SplitN(rel, "/", 2)[0])
			if isDir(top) {
				return top
			}
		}
	}
	for _, c := range []string{project, cname} {
		if c != "" {
			if p := filepath.Join(s.AppDataDir, c); isDir(p) {
				return p
			}
		}
	}
	return ""
}

// parseUptime = _parse_uptime().
func parseUptime(startedAt, status string, now time.Time) string {
	if status != "running" || startedAt == "" || strings.HasPrefix(startedAt, "0001-01-01") {
		return ""
	}
	clean := strings.Replace(strings.SplitN(startedAt, ".", 2)[0], "Z", "", -1)
	t, err := time.Parse("2006-01-02T15:04:05", clean)
	if err != nil {
		return ""
	}
	secs := int64(now.Sub(t).Seconds())
	switch {
	case secs < 60:
		return itoa(secs) + "s"
	case secs/60 < 60:
		return itoa(secs/60) + "m"
	case secs/3600 < 24:
		return itoa(secs/3600) + "h " + itoa(secs/60%60) + "m"
	}
	hours := secs / 3600
	return itoa(hours/24) + "d " + itoa(hours%24) + "h"
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func localDigests(img docker.Obj) []string {
	out := []string{}
	if a, ok := img["RepoDigests"].([]any); ok {
		for _, x := range a {
			if s, _ := x.(string); strings.Contains(s, "@sha256:") {
				out = append(out, "sha256:"+strings.SplitN(s, "@sha256:", 2)[1])
			}
		}
	}
	return out
}

// ---- Portainer ----

// PortainerPrefix = PORTAINER_PREFIX.
const PortainerPrefix = "/data/compose/"

func PortainerComposeRoot(containers []docker.Obj) string {
	for _, c := range containers {
		img := strings.ToLower(docker.S(docker.M(c, "Config"), "Image"))
		if !strings.Contains(img, "portainer/portainer") && !strings.Contains(img, "portainer-ce") && !strings.Contains(img, "portainer-ee") {
			continue
		}
		mounts, _ := c["Mounts"].([]any)
		for _, x := range mounts {
			m, _ := x.(map[string]any)
			if d, _ := m["Destination"].(string); d == "/data" {
				if src, _ := m["Source"].(string); src != "" {
					return strings.TrimRight(src, "/") + "/compose"
				}
			}
		}
	}
	return ""
}

func TranslatePortainerPath(path, root string) string {
	if root != "" && path != "" && strings.HasPrefix(path+"/", PortainerPrefix) {
		return root + "/" + strings.Trim(path[len(PortainerPrefix):], "/")
	}
	return path
}

// ComposeHint = compose_hint(): vì sao không dùng được compose + thư mục nên mount.
func ComposeHint(workingDir, configFiles, portainerRoot string) (issue, expected, mount string) {
	if workingDir == "" && configFiles == "" {
		return "not_compose", "", ""
	}
	if configFiles != "" {
		expected = strings.TrimSpace(strings.Split(configFiles, ",")[0])
	}
	if expected == "" {
		expected = workingDir
	}
	if strings.HasPrefix(expected+"/", PortainerPrefix) {
		if portainerRoot == "" {
			return "portainer", expected, ""
		}
		return "not_mounted", TranslatePortainerPath(expected, portainerRoot), portainerRoot
	}
	folder := workingDir
	if folder == "" {
		folder = pyParent(expected)
	}
	parent := pyParent(folder)
	if strings.Count(parent, "/") >= 2 {
		return "not_mounted", expected, parent
	}
	return "not_mounted", expected, folder
}

// pyParent = str(Path(p).parent).
func pyParent(p string) string {
	if p == "" {
		return "."
	}
	d := filepath.Dir(strings.TrimRight(p, "/"))
	if strings.TrimRight(p, "/") == "" {
		return "/"
	}
	return d
}

// ---- cách quản lý (run_manager.manage_kind) ----

// HelperLabel = _HELPER_LABEL (container phụ của AppManager: không hiện trong danh sách).
const HelperLabel = "appmanager-pro.helper"

// externalPrefixes = _EXTERNAL_LABEL_PREFIXES: container do hệ thống khác quản lý (Swarm, K8s, Unraid…).
var externalPrefixes = []string{"com.docker.swarm.", "io.kubernetes.", "io.portainer.agent", "net.unraid.docker.",
	"com.synology.", "io.balena.", "io.rancher.", "org.nomadproject."}

// ManageKind = manage_kind(): compose / run / external / helper.
func ManageKind(labels map[string]string) string {
	if labels["com.docker.compose.project"] != "" {
		return "compose"
	}
	if labels[HelperLabel] != "" {
		return "helper"
	}
	for k := range labels {
		for _, p := range externalPrefixes {
			if strings.HasPrefix(k, p) {
				return "external"
			}
		}
	}
	return "run"
}

// composeSet = các file của một app chạy bằng `docker compose -f a.yml -f b.yml`.
type composeSet struct {
	files           []string
	project, folder string
	portainer       bool
	problem         string // vì sao không dùng được đủ các file ("" = dùng được): app không được chạy lại bằng một file
}

// ComposeFilesError: app chạy từ nhiều file compose mà không dùng được đủ các file.
type ComposeFilesError struct {
	Container, Problem string
	Files              []string
}

func (e *ComposeFilesError) Error() string {
	who := e.Container
	if who == "" {
		who = "This app"
	}
	return fmt.Sprintf("%s runs from several compose files and they cannot all be used (%s): %s", who, e.Problem, strings.Join(e.Files, ", "))
}

// ComposeFiles: mọi file compose của container khi nó chạy từ nhiều file và dùng được hết; nil = chỉ một file / không dùng được.
func (s *Service) ComposeFiles(container string) []string {
	s.projMu.Lock()
	defer s.projMu.Unlock()
	set := s.composeSets[container]
	if set.problem != "" {
		return nil
	}
	return append([]string(nil), set.files...)
}

// CheckComposeFiles kiểm lại ngay trước khi chạy một lệnh đã dựng từ trước: mọi file -f còn đó không (nhiều file). Lệnh của
// cả một lần cập nhật được dựng MỘT lần lúc bắt đầu: danh sách app được đọc lại liên tục, dựng lại giữa chừng có thể ra
// lệnh khác (FIX-60).
func CheckComposeFiles(cmd []string, container string) error {
	var files []string
	for i := 0; i+1 < len(cmd); i++ {
		if cmd[i] == "-f" {
			files = append(files, cmd[i+1])
		}
	}
	if len(files) < 2 {
		return nil
	}
	for _, f := range files {
		if !isFile(f) {
			return &ComposeFilesError{Container: container, Problem: f + " cannot be read", Files: files}
		}
	}
	return nil
}

// ComposeCmd = compose_cmd(path, container): lệnh docker compose cho một app. App chạy từ nhiều file: phải đưa đủ các
// file, đúng thứ tự — thiếu một file là mất cấu hình trong file đó, nên không dùng được đủ thì trả lỗi chứ không chạy bằng
// một file (FIX-60). Stack Portainer cần đúng tên project (-p) và file biến stack.env.
func (s *Service) ComposeCmd(path, container string) ([]string, error) {
	cmd := []string{"docker", "compose"}
	s.projMu.Lock()
	set := s.composeSets[container]
	project := s.ComposeProjects[path]
	s.projMu.Unlock()
	if len(set.files) > 0 {
		if set.problem == "" && !contains(set.files, path) {
			set.problem = path + " is not one of them"
		}
		if set.problem != "" {
			return nil, &ComposeFilesError{Container: container, Problem: set.problem, Files: set.files}
		}
		cmd = append(cmd, "-p", set.project, "--project-directory", set.folder)
		if env := filepath.Join(filepath.Dir(set.files[0]), "stack.env"); set.portainer && isFile(env) {
			cmd = append(cmd, "--env-file", env)
		}
		for _, f := range set.files {
			cmd = append(cmd, "-f", f)
		}
		return cmd, CheckComposeFiles(cmd, container)
	}
	if project != "" {
		cmd = append(cmd, "-p", project)
		if env := filepath.Join(filepath.Dir(path), "stack.env"); isFile(env) {
			cmd = append(cmd, "--env-file", env)
		}
	}
	return append(cmd, "-f", path), nil
}
