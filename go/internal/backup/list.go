// Package backup = app_backup.py (sao lưu / khôi phục file cài đặt của app). Đợt 2 mới có phần đọc (danh sách).
package backup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// NameRe = _NAME_RE: tên file sao lưu (YYYYMMDD-HHMMSS.tar.gz).
var NameRe = regexp.MustCompile(`^\d{8}-\d{6}\.tar\.gz$`)

// Root = BACKUP_ROOT (<data>/app-backups).
func Root(dataDir string) string { return filepath.Join(dataDir, "app-backups") }

// FormatBytes = format_bytes() của app_backup / system_monitor ("12 B", "1.5 KB" …).
func FormatBytes(n float64) string {
	if n < 0 {
		n = 0
	}
	for _, u := range []string{"B", "KB", "MB", "GB", "TB"} {
		if n < 1024 || u == "TB" {
			if u == "B" {
				return fmt.Sprintf("%d B", int64(n))
			}
			return fmt.Sprintf("%.1f %s", n, u)
		}
		n /= 1024
	}
	return fmt.Sprintf("%.1f TB", n)
}

// Item = một bản sao lưu (JSON: app, file, size, created, version, source).
type Item struct {
	App     string
	Created float64
	JSON    jsonx.Ordered
}

// List = list_backups(): mới nhất trước (sắp xếp ổn định theo created như Python).
func List(dataDir string) []Item {
	root := Root(dataDir)
	dirs, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []Item
	names := make([]string, 0, len(dirs))
	for _, d := range dirs {
		names = append(names, d.Name())
	}
	sort.Strings(names)
	for _, app := range names {
		adir := filepath.Join(root, app)
		if st, err := os.Stat(adir); err != nil || !st.IsDir() {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(adir, "*.tar.gz"))
		sort.Sort(sort.Reverse(sort.StringSlice(files)))
		for _, f := range files {
			base := filepath.Base(f)
			if !NameRe.MatchString(base) {
				continue
			}
			st, err := os.Stat(f)
			if err != nil {
				continue
			}
			var meta map[string]any
			if b, err := os.ReadFile(f + ".json"); err == nil {
				if v, err := jsonx.Loads(b); err == nil {
					if o, ok := v.(jsonx.Ordered); ok {
						meta = map[string]any{}
						for _, kv := range o {
							meta[kv.Key] = kv.Val
						}
					}
				}
			}
			var created any = st.ModTime().Unix()
			cf := float64(st.ModTime().Unix())
			if v, ok := meta["created"]; ok && truthy(v) {
				created = v
				if n, ok := v.(json.Number); ok {
					cf, _ = n.Float64()
				}
			}
			out = append(out, Item{App: app, Created: cf, JSON: jsonx.Ordered{
				{Key: "app", Val: app}, {Key: "file", Val: base}, {Key: "size", Val: FormatBytes(float64(st.Size()))},
				{Key: "created", Val: created}, {Key: "version", Val: orEmpty(meta["version"])}, {Key: "source", Val: orEmpty(meta["source"])},
			}})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	case json.Number:
		f, _ := x.Float64()
		return f != 0
	case []any:
		return len(x) > 0
	case jsonx.Ordered:
		return len(x) > 0
	}
	return true
}

func orEmpty(v any) any {
	if truthy(v) {
		return v
	}
	return ""
}
