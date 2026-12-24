package secrets

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// mount là một dòng /proc/self/mountinfo, chỉ các trường cần để so.
type mount struct {
	root   string
	point  string
	source string
}

// parseMountinfo đọc mountinfo. Lỗi cú pháp một dòng thì bỏ dòng đó.
func parseMountinfo(text string) []mount {
	var out []mount
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		left, right, ok := strings.Cut(line, " - ")
		if !ok {
			continue
		}
		lf := strings.Fields(left)
		rf := strings.Fields(right)
		// mountinfo: id parent major:minor root point options [optional] - fstype source super
		if len(lf) < 5 || len(rf) < 2 {
			continue
		}
		out = append(out, mount{
			root:   unescape(lf[3]),
			point:  unescape(lf[4]),
			source: unescape(rf[1]),
		})
	}
	return out
}

func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			n, err := strconv.ParseUint(s[i+1:i+4], 8, 8)
			if err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// covering chọn mount có điểm gắn dài nhất phủ path.
func covering(ms []mount, path string) (mount, bool) {
	path = filepath.Clean(path)
	var best mount
	n := -1
	for _, m := range ms {
		p := filepath.Clean(m.point)
		if !covers(p, path) {
			continue
		}
		if len(p) > n {
			n = len(p)
			best = m
		}
	}
	return best, n >= 0
}

func covers(point, path string) bool {
	if point == "/" {
		return strings.HasPrefix(path, "/")
	}
	return path == point || strings.HasPrefix(path, point+"/")
}

// mountOK: /app/secret phải là một mount riêng, cặp nguồn+root khác mount của thư mục dữ liệu,
// và đường dẫn host của mount đó không nằm trong cây AppData. Cùng đĩa vẫn được.
// Không đọc được mountinfo, hoặc không suy ra được, là không được.
func mountOK(ms []mount, secretDir, dataDir, appDataDir string) error {
	if len(ms) == 0 {
		return fmt.Errorf("cannot read mount information")
	}
	sec, ok := covering(ms, secretDir)
	if !ok || filepath.Clean(sec.point) != filepath.Clean(secretDir) {
		return fmt.Errorf("%s is not its own mount", secretDir)
	}
	data, ok := covering(ms, dataDir)
	if !ok {
		return fmt.Errorf("cannot see the mount of %s", dataDir)
	}
	if sec.source == data.source && filepath.Clean(sec.root) == filepath.Clean(data.root) {
		return fmt.Errorf("%s is the same directory as the database", secretDir)
	}
	appHost, err := hostPath(ms, appDataDir)
	if err != nil {
		return err
	}
	if pathUnder(sec.root, appHost) {
		return fmt.Errorf("%s is inside the AppData tree (%s)", secretDir, appHost)
	}
	return nil
}

// hostPath là đường dẫn trên host của một đường dẫn trong container, theo mountinfo.
func hostPath(ms []mount, containerPath string) (string, error) {
	m, ok := covering(ms, containerPath)
	if !ok {
		return "", fmt.Errorf("cannot see the mount of %s", containerPath)
	}
	containerPath = filepath.Clean(containerPath)
	point := filepath.Clean(m.point)
	if !covers(point, containerPath) {
		return "", fmt.Errorf("cannot place %s on its mount", containerPath)
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(containerPath, point), "/")
	return filepath.Clean(filepath.Join(m.root, rel)), nil
}

func pathUnder(path, parent string) bool {
	path, parent = filepath.Clean(path), filepath.Clean(parent)
	return path == parent || strings.HasPrefix(path, parent+"/")
}

func readMountinfo() ([]mount, error) {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	ms := parseMountinfo(string(b))
	if len(ms) == 0 {
		return nil, fmt.Errorf("mount information is empty")
	}
	return ms, nil
}
