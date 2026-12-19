package datasetup

import (
	"os"
	"path/filepath"
	"sort"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// Phía container phụ (`amp data-scan <độ sâu>` / `amp data-check <đường dẫn>`) = _SCAN_SCRIPT / _CHECK_SCRIPT của bản
// Python: "/" của host mount chỉ đọc ở root (/host). In MỘT dòng JSON.

var (
	skipTop = set("proc", "sys", "dev", "run", "boot", "usr", "bin", "sbin", "lib", "lib32", "lib64", "libx32",
		"snap", "tmp", "lost+found", "etc")
	skipAny = set("node_modules", ".git", ".cache", "cache", "Cache", "__pycache__", "overlay2", "containerd",
		"Trash", ".Trash", ".recycle", "@eaDir", "#recycle", "Photos", "Movies", "Music", "Videos",
		"Downloads", "media", "Media", "thumbnails", "transcodes")
	skipPaths = set("/var/lib/docker", "/var/lib/containerd", "/var/log", "/var/cache", "/var/tmp", "/var/run")
	names     = set(ComposeNames...)
)

func set(xs ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// ScanHost tìm file compose dưới root (bỏ thư mục hệ thống / dữ liệu lớn, không theo symlink, độ sâu ≤ maxDepth).
// Thứ tự = thứ tự thư mục của hệ thống tệp (như os.scandir), tối đa 5000.
func ScanHost(root string, maxDepth int) []string {
	found := []string{}
	var walk func(p, rel string, depth int)
	walk = func(p, rel string, depth int) {
		f, err := os.Open(p)
		if err != nil {
			return
		}
		entries, _ := f.ReadDir(-1)
		f.Close()
		for _, e := range entries {
			if e.Type()&os.ModeSymlink != 0 {
				continue
			}
			full := filepath.Join(p, e.Name())
			if e.Type().IsRegular() && names[e.Name()] {
				found = append(found, rel+"/"+e.Name())
			} else if e.IsDir() && depth < maxDepth {
				r := rel + "/" + e.Name()
				if (depth == 0 && skipTop[e.Name()]) || skipAny[e.Name()] || skipPaths[r] {
					continue
				}
				walk(full, r, depth+1)
			}
		}
	}
	walk(root, "", 0)
	if len(found) > 5000 {
		found = found[:5000]
	}
	return found
}

// CheckHost = _CHECK_SCRIPT: thư mục root+p có không, bao nhiêu thư mục con có file compose (tên ≤ 12).
func CheckHost(root, p string) jsonx.Ordered {
	full := root + p
	exists := isDir(full)
	compose := 0
	apps := []any{}
	if exists {
		if f, err := os.Open(full); err == nil {
			entries, _ := f.ReadDir(-1)
			f.Close()
			sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
			if len(entries) > 2000 {
				entries = entries[:2000]
			}
			for _, e := range entries {
				if e.IsDir() {
					for _, n := range ComposeNames {
						if isFile(filepath.Join(full, e.Name(), n)) {
							compose++
							apps = append(apps, e.Name())
							break
						}
					}
				} else if names[e.Name()] {
					compose++
				}
			}
		}
	}
	if len(apps) > 12 {
		apps = apps[:12]
	}
	return jsonx.Ordered{{Key: "exists", Val: exists}, {Key: "compose", Val: compose}, {Key: "apps", Val: apps}}
}
