// Package datasetup = app/core/data_setup.py: thiết lập thư mục Data App (AppManager phải được mount các thư mục chứa
// compose của app với CÙNG đường dẫn host). Kiểm tra app nào chưa đọc được compose, quét nhanh (nhãn Docker) / sâu
// (container phụ đọc ổ đĩa host, chỉ đọc), kiểm tra đường dẫn nhập tay, thêm / sửa / gỡ thư mục rồi tạo lại AppManager
// bằng container phụ tự cập nhật (phần tạo lại gắn ở bước 4.6 qua Service.Trigger).
package datasetup

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// ComposeNames = COMPOSE_NAMES.
var ComposeNames = []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"}

// forbidden = FORBIDDEN: thư mục hệ thống, không bao giờ đề xuất / cho phép mount.
var forbidden = map[string]bool{}

func init() {
	for _, p := range []string{"/", "/bin", "/boot", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/libx32", "/proc", "/root",
		"/run", "/sbin", "/srv", "/sys", "/tmp", "/usr", "/var", "/var/run", "/var/lib", "/var/lib/docker", "/var/log",
		"/home", "/opt", "/mnt", "/media", "/DATA", "/snap"} {
		forbidden[p] = true
	}
}

var forbiddenPrefixes = []string{"/proc/", "/sys/", "/dev/", "/run/", "/var/run/", "/var/lib/docker/", "/var/lib/containerd/",
	"/boot/", "/usr/", "/bin/", "/sbin/", "/lib/", "/etc/"}

var portainerStack = regexp.MustCompile(`^/var/lib/docker/volumes/[A-Za-z0-9][A-Za-z0-9_.-]*/_data/compose(/.*)?$`)

// NormalizeHostPath = normalize_host_path(): đường dẫn tuyệt đối đã chuẩn hoá, "" nếu không hợp lệ.
func NormalizeHostPath(p string) string {
	p = pyx.Strip(p)
	if !strings.HasPrefix(p, "/") || strings.Contains(p, "\x00") || utf8.RuneCountInString(p) > 400 {
		return ""
	}
	// posixpath.normpath giữ đúng 2 dấu "/" đầu; Python đổi tiếp thành 1 → giống path.Clean
	return path.Clean(p)
}

// PathAllowed = path_allowed(): (true, đường dẫn chuẩn) hoặc (false, câu lỗi).
func PathAllowed(raw string) (bool, string) {
	p := NormalizeHostPath(raw)
	if p == "" {
		return false, "Enter an absolute host path, e.g. /DATA/AppData"
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return false, "The path must not contain '..'"
		}
	}
	if portainerStack.MatchString(p) {
		return true, p
	}
	if forbidden[p] {
		return false, p + " is a system folder or too broad; choose the folder that holds your apps' data"
	}
	for _, x := range forbiddenPrefixes {
		if strings.HasPrefix(p, x) {
			return false, p + " is a system folder or too broad; choose the folder that holds your apps' data"
		}
	}
	if strings.Contains(p, "docker.sock") {
		return false, "This path cannot be mounted"
	}
	return true, p
}

// covers = _covers(parent, child).
func covers(parent, child string) bool {
	return child == parent || strings.HasPrefix(child, strings.TrimRight(parent, "/")+"/")
}

// PathlibStr = str(Path(p)) của pathlib (gộp "//", bỏ "." và "/" cuối; KHÔNG xử lý ".."; giữ "//" đầu đúng 2 dấu).
func PathlibStr(p string) string {
	if p == "" {
		return "."
	}
	lead := ""
	switch {
	case strings.HasPrefix(p, "//") && !strings.HasPrefix(p, "///"):
		lead = "//"
	case strings.HasPrefix(p, "/"):
		lead = "/"
	}
	var parts []string
	for _, x := range strings.Split(p, "/") {
		if x != "" && x != "." {
			parts = append(parts, x)
		}
	}
	if lead == "" && len(parts) == 0 {
		return "."
	}
	return lead + strings.Join(parts, "/")
}

// basename = posixpath.basename.
func basename(p string) string {
	return p[strings.LastIndex(p, "/")+1:]
}

// dirname = posixpath.dirname.
func dirname(p string) string {
	i := strings.LastIndex(p, "/") + 1
	head := p[:i]
	if head != "" && strings.Trim(head, "/") != "" {
		head = strings.TrimRight(head, "/")
	}
	return head
}

// pathlibParent = str(Path(p).parent).
func pathlibParent(p string) string {
	s := PathlibStr(p)
	i := strings.LastIndex(s, "/")
	switch {
	case i < 0:
		return "."
	case i == 0:
		return "/"
	case i == 1 && strings.HasPrefix(s, "//"):
		return "//"
	}
	return s[:i]
}

// pathlibJoin = str(Path(base) / name).
func pathlibJoin(base, name string) string {
	b := PathlibStr(base)
	if b == "." {
		return name
	}
	if strings.HasSuffix(b, "/") {
		return b + name
	}
	return b + "/" + name
}
