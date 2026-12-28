package datasetup

import (
	"context"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// HelperName = SCAN_HELPER_NAME; ScanTimeout = SCAN_TIMEOUT.
const (
	HelperName   = "appmanager-pro-data-scan"
	ScanTimeout  = 600 * time.Second
	CheckTimeout = 60 * time.Second
	DismissedKey = "data_setup_dismissed"
)

// Service giữ client Docker + trạng thái quét sâu (_scan_state).
type Service struct {
	Docker     *docker.Client
	AppDataDir string // APPDATA_DIR (thô; so sánh qua PathlibStr như Path của Python)
	Hostname   func() string
	Getenv     func(string) string
	// HelperCommand: entrypoint + lệnh của container phụ chạy bằng image của AppManager (bản Go: `amp data-scan|data-check`).
	HelperCommand func(kind string, args []string) (entrypoint, cmd []string)
	// Trigger = updater._trigger_self_update_helper(own_compose, mode="recreate", …, extra_job) — gắn ở bước 4.6.
	Trigger func(ctx context.Context, ownCompose string, extra jsonx.Ordered) error
	Now     func() time.Time
	// Compose: file compose của một container theo danh sách app (AppManager chạy từ nhiều file). nil = file đầu tiên.
	Compose func(ctx context.Context, container string) string

	mu    sync.Mutex
	state scanState
}

type scanState struct {
	running           bool
	started, finished int64
	candidates        []jsonx.Ordered
	err               string
}

// New tạo Service với mặc định giống bản Python.
func New(dc *docker.Client, appDataDir string) *Service {
	return &Service{Docker: dc, AppDataDir: appDataDir, Hostname: func() string { h, _ := os.Hostname(); return h },
		Getenv: os.Getenv, Now: time.Now, HelperCommand: defaultHelperCommand}
}

func defaultHelperCommand(kind string, args []string) ([]string, []string) {
	bin := os.Getenv("AMP_HELPER_BIN")
	if bin == "" {
		bin = "amp"
	}
	return []string{bin}, append([]string{kind}, args...)
}

// EnvFlag = env_flag(): DATA_SETUP_PROMPT khác "false".
func (s *Service) EnvFlag() bool {
	v := s.Getenv("DATA_SETUP_PROMPT")
	if v == "" {
		v = "true"
	}
	return strings.ToLower(v) != "false"
}

func (s *Service) appData() string { return PathlibStr(s.AppDataDir) }

// ownContainer = _own_container(): theo hostname, không có thì tên "appmanager-pro".
func (s *Service) ownContainer(ctx context.Context) (docker.Obj, error) {
	if o, err := s.Docker.InspectContainer(ctx, s.Hostname()); err == nil {
		return o, nil
	}
	return s.Docker.InspectContainer(ctx, "appmanager-pro")
}

// ownComposeFile: AppManager chạy từ nhiều file compose thì là file khai báo chính nó, không phải file đầu tiên.
func (s *Service) ownComposeFile(ctx context.Context, own docker.Obj) string {
	cfg, _ := docker.M(docker.M(own, "Config"), "Labels")["com.docker.compose.project.config_files"].(string)
	if s.Compose != nil && strings.Contains(cfg, ",") {
		if p := s.Compose(ctx, docker.Name(own)); p != "" {
			return p
		}
	}
	return ownCompose(own)
}

func ownCompose(own docker.Obj) string {
	labels := docker.M(docker.M(own, "Config"), "Labels")
	cfg, _ := labels["com.docker.compose.project.config_files"].(string)
	first, _, _ := strings.Cut(cfg, ",")
	return strings.TrimSpace(first)
}

// ownMountPaths = _own_mount_paths(): bind mount có nguồn = đích.
func ownMountPaths(own docker.Obj) []string {
	var out []string
	mounts, _ := own["Mounts"].([]any)
	for _, x := range mounts {
		m, _ := x.(map[string]any)
		src, _ := m["Source"].(string)
		dst, _ := m["Destination"].(string)
		if t, _ := m["Type"].(string); t == "bind" && src != "" && src == dst {
			out = append(out, src)
		}
	}
	return out
}

type composeApp struct{ name, workingDir, config string }

// composeApps = _compose_apps(): mọi container do Compose tạo (trừ AppManager).
func (s *Service) composeApps(ctx context.Context, ownID string) ([]composeApp, error) {
	cs, err := s.Docker.Containers(ctx, true)
	if err != nil {
		return nil, err
	}
	proot := apps.PortainerComposeRoot(cs)
	var out []composeApp
	for _, c := range cs {
		if docker.S(c, "Id") == ownID {
			continue
		}
		labels := docker.M(docker.M(c, "Config"), "Labels")
		wdRaw, _ := labels["com.docker.compose.project.working_dir"].(string)
		cfgRaw, _ := labels["com.docker.compose.project.config_files"].(string)
		first, _, _ := strings.Cut(cfgRaw, ",")
		wd := apps.TranslatePortainerPath(wdRaw, proot)
		cfg := apps.TranslatePortainerPath(strings.TrimSpace(first), proot)
		if wd == "" && cfg == "" {
			continue
		}
		if wd == "" {
			wd = pathlibParent(cfg)
		}
		out = append(out, composeApp{strings.TrimPrefix(docker.S(c, "Name"), "/"), wd, cfg})
	}
	return out, nil
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func readable(a composeApp) bool {
	if a.config != "" && isFile(a.config) {
		return true
	}
	for _, n := range ComposeNames {
		if isFile(pathlibJoin(a.workingDir, n)) {
			return true
		}
	}
	return false
}

// DataStatus = data_status().
func (s *Service) DataStatus(ctx context.Context) (jsonx.Ordered, error) {
	own, err := s.ownContainer(ctx)
	if err != nil {
		return jsonx.Ordered{{Key: "available", Val: false}, {Key: "needs_setup", Val: false},
			{Key: "reason", Val: "Not running in Docker (" + err.Error() + ")"}}, nil
	}
	cfg := s.ownComposeFile(ctx, own)
	list, err := s.composeApps(ctx, docker.S(own, "Id"))
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, a := range list {
		if !readable(a) {
			missing = append(missing, a.name)
		}
	}
	folders := s.dataFolders(ctx, own, list)
	mounted := []any{}
	for _, f := range folders {
		p, _ := f.Get("path")
		mounted = append(mounted, p)
	}
	return jsonx.Ordered{{Key: "available", Val: true}, {Key: "needs_setup", Val: len(missing) > 0},
		{Key: "mounted", Val: mounted}, {Key: "folders", Val: anyList(folders)},
		{Key: "missing_apps", Val: strList(missing, 50)}, {Key: "missing_count", Val: len(missing)},
		{Key: "total_apps", Val: len(list)}, {Key: "own_compose", Val: cfg}, {Key: "can_apply", Val: cfg != ""}}, nil
}

func isDataMount(p string) bool {
	if strings.Contains(p, "docker.sock") || !isDir(p) {
		return false
	}
	ok, _ := PathAllowed(p)
	return ok || strings.HasPrefix(p, "/var/lib/casaos")
}

// dataFolders = data_folders().
func (s *Service) dataFolders(ctx context.Context, own docker.Obj, list []composeApp) []jsonx.Ordered {
	cfg := s.ownComposeFile(ctx, own)
	ad := s.appData()
	out := []jsonx.Ordered{}
	for _, p := range ownMountPaths(own) {
		if !isDataMount(p) {
			continue
		}
		set := map[string]bool{}
		for _, a := range list {
			if covers(p, a.workingDir) {
				set[a.name] = true
			}
		}
		names := sortedKeys(set)
		out = append(out, jsonx.Ordered{{Key: "path", Val: p}, {Key: "apps", Val: strList(names, 50)},
			{Key: "app_count", Val: len(names)}, {Key: "casaos", Val: strings.HasPrefix(p, "/var/lib/casaos")},
			{Key: "backup_root", Val: covers(p, ad) || covers(ad, p)}, {Key: "has_self", Val: cfg != "" && covers(p, cfg)}})
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func strList(xs []string, limit int) []any {
	out := []any{}
	for i, x := range xs {
		if limit >= 0 && i >= limit {
			break
		}
		out = append(out, x)
	}
	return out
}

func anyList(xs []jsonx.Ordered) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }
