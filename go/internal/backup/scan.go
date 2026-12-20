package backup

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// DefaultFileMaxMB = DEFAULT_FILE_MAX_MB.
const DefaultFileMaxMB = 50

// textNoExtMax = TEXT_NOEXT_MAX: file không đuôi / đuôi lạ chỉ khi ≤ 1 MB và là văn bản.
const textNoExtMax = 1024 * 1024

// skipNames = SKIP_NAMES: tên thư mục (mount đích / thư mục con) chứa media / dữ liệu nặng / tạo lại được.
var skipNames = set("media", "movies", "movie", "tv", "series", "music", "audio", "photos", "photo", "pictures", "images",
	"videos", "video", "downloads", "download", "torrents", "storage", "share", "shares", "files", "library",
	"sync", "syncthing", "backup", "backups", "cache", "caches", ".cache", "tmp", "temp", "transcode",
	"transcodes", "thumbnails", "thumbs", "trash", ".trash", ".recycle", "recycle", "host_root", "mnt")

// configExts = CONFIG_EXTS: cấu hình, database nhỏ, chứng chỉ & khoá, database Samba, khoá phiên / mật khẩu đã băm.
var configExts = set(".json", ".yaml", ".yml", ".toml", ".ini", ".conf", ".cfg", ".config", ".env", ".xml", ".properties",
	".plist", ".db", ".sqlite", ".sqlite3", ".db3", ".pem", ".crt", ".cer", ".key", ".p12", ".pfx",
	".htpasswd", ".htaccess", ".tdb", ".ldb", ".secret", ".token", ".passwd", ".shadow")

var dbExts = set(".db", ".sqlite", ".sqlite3", ".db3")

// notConfig: nhật ký / file tạm / file nén — không phải cài đặt.
var notConfig = set(".log", ".jsonl", ".ndjson", ".gz", ".zip", ".tar", ".bak", ".tmp", ".lock", ".pid", ".sock")

var logRe = regexp.MustCompile(`(?i)\.(log|jsonl|ndjson)(\.\d+)?(\.gz)?$`)

func set(xs ...string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// lowerPy ≈ str.lower() (đủ cho tên file: Unicode simple lowercase).
func lowerPy(s string) string { return strings.ToLower(s) }

// IsLog = _is_log(rel): file log (khôi phục luôn giữ bản hiện tại).
func IsLog(rel string) bool {
	if logRe.MatchString(rel) {
		return true
	}
	parts := pathParts(rel)
	for _, x := range parts[:max(0, len(parts)-1)] {
		if x = lowerPy(x); x == "log" || x == "logs" {
			return true
		}
	}
	return false
}

// pathParts = PurePath(rel).parts (đường dẫn tương đối: bỏ phần rỗng và ".").
func pathParts(rel string) []string {
	var out []string
	if strings.HasPrefix(rel, "/") {
		out = append(out, "/")
	}
	for _, p := range strings.Split(rel, "/") {
		if p != "" && p != "." {
			out = append(out, p)
		}
	}
	return out
}

func skipName(name string) bool { return skipNames[lowerPy(strings.Trim(name, "/"))] }

// isConfigFile = _is_config_file(path).
func isConfigFile(path string) bool {
	name := lowerPy(filepath.Base(path))
	suffix := lowerPy(pyx.Suffix(filepath.Base(path)))
	if configExts[suffix] {
		return true
	}
	for _, tail := range []string{"-wal", "-shm", "-journal"} {
		if strings.HasSuffix(name, tail) && dbExts[pyx.Suffix(name[:len(name)-len(tail)])] {
			return true
		}
	}
	if notConfig[suffix] {
		return false
	}
	st, err := os.Lstat(path)
	if err != nil || st.Size() > textNoExtMax {
		return false
	}
	if !st.Mode().IsRegular() && st.Mode()&os.ModeSymlink == 0 {
		return false // FIFO / socket / thiết bị: Python sẽ treo khi mở FIFO — bản Go bỏ qua
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	head := make([]byte, 4096)
	n, err := io.ReadFull(f, head)
	f.Close()
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return false
	}
	head = head[:n]
	if n == 0 || strings.IndexByte(string(head), 0) >= 0 {
		return false
	}
	var text string
	if n < 4096 {
		if !utf8.Valid(head) {
			return false
		}
		text = string(head)
	} else {
		text = decodeIgnore(head[:4000])
	}
	if suffix == "" || strings.HasPrefix(name, ".") {
		return true
	}
	t := strings.TrimLeftFunc(text, pyx.IsSpace)
	return strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")
}

// decodeIgnore = bytes.decode("utf-8", errors="ignore").
func decodeIgnore(b []byte) string {
	var sb strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r != utf8.RuneError || n > 1 {
			sb.WriteRune(r)
		}
		b = b[n:]
	}
	return sb.String()
}

func isSymlink(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.Mode()&os.ModeSymlink != 0
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// wantedFile = _wanted_file(path, file_max): (có sao lưu không, lý do bỏ qua — rỗng nếu chỉ không phải file cài đặt).
func wantedFile(path string, fileMax int64) (bool, string) {
	if isSymlink(path) {
		return true, ""
	}
	if !isConfigFile(path) {
		return false, ""
	}
	st, err := os.Lstat(path)
	if err != nil {
		return false, "unreadable"
	}
	if st.Size() > fileMax {
		return false, fmt.Sprintf("larger than %d MB (%s)", fileMax/(1024*1024), FormatBytes(float64(st.Size())))
	}
	return true, ""
}

// Mount = phần tử Mounts của docker inspect (Type, Source, Destination).
type Mount struct{ Type, Source, Destination string }

// PlanRoots = plan_backup_roots(top, mounts): đường dẫn (tương đối so với thư mục app) cần sao lưu + mount bị bỏ qua.
func PlanRoots(top string, mounts []Mount) (roots, skipped []string) {
	topR := pyx.Realpath(top)
	seen := map[string]bool{}
	for _, m := range mounts {
		typ := m.Type
		if typ != "bind" || m.Source == "" {
			continue
		}
		sp := pyx.Realpath(m.Source)
		if sp != topR && !strings.HasPrefix(sp, strings.TrimRight(topR, "/")+"/") {
			continue // ngoài thư mục app (vd /DATA, /media, /) → không phải dữ liệu riêng của app
		}
		if skipName(baseName(m.Destination)) || (sp != topR && skipName(baseName(sp))) {
			skipped = append(skipped, m.Source+" -> "+m.Destination)
			continue
		}
		rel := "."
		if sp != topR {
			rel = strings.TrimPrefix(sp, strings.TrimRight(topR, "/")+"/")
		}
		seen[rel] = true
	}
	all := make([]string, 0, len(seen))
	for r := range seen {
		all = append(all, r)
	}
	sort.Slice(all, func(i, j int) bool {
		ci, cj := strings.Count(all[i], "/"), strings.Count(all[j], "/")
		if ci != cj {
			return ci < cj
		}
		return all[i] < all[j]
	})
	for _, r := range all {
		dup := false
		for _, f := range roots {
			if r == f || f == "." || strings.HasPrefix(r, f+"/") {
				dup = true
				break
			}
		}
		if !dup {
			roots = append(roots, r)
		}
	}
	return roots, skipped
}

// baseName = PurePath(p).name ("" cho "/" và "").
func baseName(p string) string {
	parts := pathParts(p)
	if len(parts) == 0 || parts[len(parts)-1] == "/" {
		return ""
	}
	return parts[len(parts)-1]
}

// Entry = một mục được sao lưu: đường dẫn thật, tên trong bản sao lưu, là thư mục.
type Entry struct {
	Path, Rel string
	Dir       bool
}

func join(top, rel string) string {
	if rel == "." {
		return top
	}
	return top + "/" + rel
}

// relpath = os.path.relpath(p, top) khi p được dựng từ top (chỉ bỏ tiền tố).
func relpath(p, top string) string {
	if p == top {
		return "."
	}
	return strings.TrimPrefix(p, strings.TrimRight(top, "/")+"/")
}

// listDir = os.scandir(): thứ tự của hệ thống file (không sắp xếp), thư mục = is_dir() (theo symlink).
func listDir(d string) (dirs, files []string, err error) {
	f, err := os.Open(d)
	if err != nil {
		return nil, nil, err
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		return nil, nil, err
	}
	for _, n := range names {
		if isDir(d + "/" + n) {
			dirs = append(dirs, n)
		} else {
			files = append(files, n)
		}
	}
	return dirs, files, nil
}

// walkWanted = _walk_wanted(top, roots, file_max, skipped).
func walkWanted(top string, roots []string, fileMax int64, skipped *[]string) []Entry {
	var out []Entry
	note := func(s string) {
		if skipped != nil {
			*skipped = append(*skipped, s)
		}
	}
	for _, rel := range roots {
		base := join(top, rel)
		if isSymlink(base) || isFile(base) {
			if ok, why := wantedFile(base, fileMax); ok {
				out = append(out, Entry{base, rel, false})
			} else if why != "" {
				note(rel + " (" + why + ")")
			}
			continue
		}
		if !isDir(base) {
			continue
		}
		var walk func(d string)
		walk = func(d string) {
			dirs, files, err := listDir(d)
			if err != nil {
				return // os.walk: thư mục không đọc được thì bỏ qua (không trả cả chính nó)
			}
			out = append(out, Entry{d, relpath(d, top), true})
			var keep []string
			for _, dn := range dirs {
				full := d + "/" + dn
				switch {
				case skipName(dn):
					note(relpath(full, top) + "/ (folder skipped)")
				case isSymlink(full):
					out = append(out, Entry{full, relpath(full, top), false}) // link thư mục: lưu link, không đi theo
				default:
					keep = append(keep, dn)
				}
			}
			for _, fn := range files {
				fp := d + "/" + fn
				if ok, why := wantedFile(fp, fileMax); ok {
					out = append(out, Entry{fp, relpath(fp, top), false})
				} else if why != "" {
					note(relpath(fp, top) + " (" + why + ")")
				}
			}
			for _, dn := range keep {
				walk(d + "/" + dn)
			}
		}
		walk(base)
	}
	return out
}
