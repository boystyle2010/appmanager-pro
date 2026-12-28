package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// safeAppRe = _SAFE_APP_RE.
var safeAppRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// InputError = ValueError / FileNotFoundError của app_backup (route trả 400 với câu này).
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// Service = app_backup với thư mục dữ liệu / AppData của máy này.
type Service struct {
	DataDir, AppDataDir string
	Docker              *docker.Client
	// ComposeCmd = compose_cmd(path, container) (["docker", "compose", (-p …), "-f", path, …]).
	ComposeCmd func(path, container string) ([]string, error)
	// ComposeFiles: mọi file compose của app khi nó chạy từ nhiều file. nil = chỉ một file.
	ComposeFiles func(container string) []string
	// Lookup đọc lại danh sách app: file compose + cách quản lý hiện tại. found = container còn tồn tại.
	Lookup func(ctx context.Context, container string) (composePath, manage string, found bool, err error)
	// RunRestore = _restore_run_version (container docker run, bước 4.3). nil → báo chưa hỗ trợ.
	RunRestore func(ctx context.Context, meta jsonx.Ordered, currentImageID string, log *[]string) (bool, string, error)
	Now        func() time.Time
}

// New tạo Service.
func New(dataDir, appDataDir string, dc *docker.Client) *Service {
	return &Service{DataDir: dataDir, AppDataDir: appDataDir, Docker: dc, Now: time.Now, ComposeCmd: func(p, _ string) ([]string, error) {
		return []string{"docker", "compose", "-f", p}, nil
	}}
}

func (s *Service) appDir(name string) (string, error) {
	if !safeAppRe.MatchString(name) {
		return "", &InputError{"Invalid app name"}
	}
	return filepath.Join(Root(s.DataDir), name), nil
}

// CreateOptions = tham số khoá của create_backup().
type CreateOptions struct {
	Container, SourceDir, Version  string
	MaxMB, Keep                    int
	Mounts                         []Mount
	FileMaxMB                      int // 0 = DefaultFileMaxMB
	ImageID, ImageRef, ImageDigest string
	ComposePath, Service           string
	ComposeText                    *string // nil = None
	RunSnapshot                    any     // nil = None (jsonx.Ordered khi có)
}

// Create = create_backup(): luôn tạo bản sao lưu (tối thiểu là phiên bản image + compose để khôi phục được).
// Kết quả: {ok, file, size, message, roots, skipped_mounts, skipped} hoặc {ok: false, message}.
func (s *Service) Create(o CreateOptions) jsonx.Ordered {
	note := ""
	var roots, skippedMounts []string
	skipped := []string{}
	var entries, files []Entry
	var size int64
	fileMaxMB := o.FileMaxMB
	if fileMaxMB == 0 {
		fileMaxMB = DefaultFileMaxMB
	}
	fileMax := int64(max(1, fileMaxMB)) * 1024 * 1024
	src := o.SourceDir
	backupRoot := Root(s.DataDir)
	switch {
	case src == "":
		note = "no config folder in " + s.AppDataDir
	case !isDir(src) || !pyx.Inside(src, s.AppDataDir):
		note = "data folder is not inside " + s.AppDataDir
		src = ""
	case pyx.Inside(backupRoot, src) || pyx.Realpath(src) == pyx.Realpath(s.DataDir) || pyx.Inside(s.DataDir, src):
		note = "AppManager Pro's own data is not archived"
		src = ""
	}
	if src != "" {
		roots, skippedMounts = PlanRoots(src, o.Mounts)
		limit := int64(max(1, o.MaxMB)) * 1024 * 1024
		var walked []Entry
		if len(roots) > 0 {
			walked = walkWanted(src, roots, fileMax, &skipped)
		}
		needed := map[string]bool{}
		for _, e := range walked {
			if e.Dir {
				continue
			}
			files = append(files, e)
			for parent := filepath.Dir(e.Rel); parent != "." && parent != "/" && parent != ""; parent = filepath.Dir(parent) {
				needed[filepath.Clean(parent)] = true
			}
		}
		for _, e := range walked {
			if e.Dir && needed[filepath.Clean(e.Rel)] {
				entries = append(entries, e)
			}
		}
		entries = append(entries, files...)
		for _, e := range entries {
			if !e.Dir && !isSymlink(e.Path) {
				if st, err := os.Stat(e.Path); err == nil {
					size += st.Size()
				}
			}
		}
		if size > limit {
			note = fmt.Sprintf("config files (%s) exceed %d MB — not archived", FormatBytes(float64(size)), o.MaxMB)
			entries, files, size = nil, nil, 0
		} else if len(files) == 0 {
			note = "no config files found"
		}
	}
	if len(files) == 0 {
		roots = nil // bản chỉ có phiên bản: khôi phục không đụng tới file nào
	}

	bdir, err := s.appDir(o.Container)
	if err != nil {
		return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "message", Val: "Backup failed: " + err.Error()}}
	}
	if err := os.MkdirAll(bdir, 0o777); err != nil {
		return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "message", Val: "Backup failed: " + err.Error()}}
	}
	name := s.Now().Format("20060102-150405") + ".tar.gz"
	target := filepath.Join(bdir, name)
	tmp := target + ".part"
	if err := writeArchive(tmp, entries); err != nil {
		os.Remove(tmp)
		return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "message", Val: "Backup failed: " + err.Error()}}
	}
	if err := os.Rename(tmp, target); err != nil {
		os.Remove(tmp)
		return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "message", Val: "Backup failed: " + err.Error()}}
	}
	source := ""
	if src != "" && len(files) > 0 {
		source = src
	}
	var composeText any
	if o.ComposeText != nil {
		composeText = *o.ComposeText
	}
	meta := jsonx.Ordered{
		{Key: "source", Val: source}, {Key: "version", Val: o.Version}, {Key: "version_only", Val: len(files) == 0},
		{Key: "created", Val: s.Now().Unix()}, {Key: "data_bytes", Val: size},
		{Key: "roots", Val: strList(roots)}, {Key: "file_max_bytes", Val: fileMax}, {Key: "skipped_mounts", Val: strList(skippedMounts)},
		{Key: "skipped", Val: strList(skipped[:min(200, len(skipped))])}, {Key: "skipped_count", Val: len(skipped)},
		{Key: "image_id", Val: o.ImageID}, {Key: "image_ref", Val: o.ImageRef}, {Key: "image_digest", Val: o.ImageDigest},
		{Key: "compose_path", Val: o.ComposePath}, {Key: "service", Val: o.Service}, {Key: "compose_text", Val: composeText},
		{Key: "run_snapshot", Val: o.RunSnapshot},
	}
	if s.ComposeFiles != nil && o.ComposePath != "" {
		if files := s.ComposeFiles(o.Container); len(files) > 1 {
			meta = append(meta, jsonx.KV{Key: "compose_files", Val: strList(files)})
		}
	}
	js, err := jsonx.Dumps(meta, jsonx.Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "})
	if err == nil {
		err = os.WriteFile(target+".json", []byte(js), 0o666)
	}
	if err != nil {
		return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "message", Val: "Backup failed: " + err.Error()}}
	}
	applyRetention(bdir, o.Keep)
	var arch int64
	if st, err := os.Stat(target); err == nil {
		arch = st.Size()
	}
	msg := fmt.Sprintf("Backup saved: %s (%d settings file(s), %s)", name, len(files), FormatBytes(float64(size)))
	if len(files) == 0 {
		what := "docker-compose.yml"
		if pyx.Truthy(o.RunSnapshot) {
			what = "container settings"
		}
		msg = fmt.Sprintf("Backup saved: %s (image + %s only; %s)", name, what, note)
	}
	return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "file", Val: name}, {Key: "size", Val: FormatBytes(float64(arch))},
		{Key: "message", Val: msg}, {Key: "roots", Val: strList(roots)}, {Key: "skipped_mounts", Val: strList(skippedMounts)},
		{Key: "skipped", Val: strList(skipped)}}
}

func strList(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

// writeArchive = tarfile.open(tmp, "w:gz", compresslevel=6) + tar.add(p, arcname=rel, recursive=False) từng mục.
// Giữ quyền / chủ sở hữu / mtime; symlink lưu là link; file cứng thứ hai cùng inode lưu là hardlink (như tarfile).
func writeArchive(path string, entries []Entry) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return err
	}
	gz, _ := gzip.NewWriterLevel(f, 6)
	tw := tar.NewWriter(gz)
	inodes := map[[2]uint64]string{}
	err = func() error {
		for _, e := range entries {
			if err := addEntry(tw, e, inodes); err != nil {
				return err
			}
		}
		if err := tw.Close(); err != nil {
			return err
		}
		return gz.Close()
	}()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func addEntry(tw *tar.Writer, e Entry, inodes map[[2]uint64]string) error {
	st, err := os.Lstat(e.Path)
	if err != nil {
		return err
	}
	link := ""
	if st.Mode()&os.ModeSymlink != 0 {
		if link, err = os.Readlink(e.Path); err != nil {
			return err
		}
	}
	h, err := tar.FileInfoHeader(st, link)
	if err != nil {
		return nil // socket…: tarfile bỏ qua ("Unsupported type")
	}
	name := strings.TrimLeft(e.Rel, "/")
	h.Name = name
	h.ModTime = st.ModTime().Truncate(time.Second)
	h.AccessTime, h.ChangeTime = time.Time{}, time.Time{}
	h.Format = tar.FormatUnknown
	if st.IsDir() {
		h.Name = name + "/"
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && st.Mode().IsRegular() {
		key := [2]uint64{uint64(sys.Dev), uint64(sys.Ino)}
		if prev, seen := inodes[key]; seen && sys.Nlink > 1 && prev != name {
			h.Typeflag, h.Linkname, h.Size = tar.TypeLink, prev, 0
		} else if !seen {
			inodes[key] = name
		}
	}
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	if h.Typeflag != tar.TypeReg {
		return nil
	}
	f, err := os.Open(e.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := io.CopyN(tw, f, h.Size)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if n != h.Size {
		return errors.New("unexpected end of data")
	}
	return nil
}

// applyRetention = _apply_retention(bdir, keep): giữ max(1, keep) bản mới nhất.
func applyRetention(bdir string, keep int) {
	files, _ := filepath.Glob(filepath.Join(bdir, "*.tar.gz"))
	var ok []string
	for _, f := range files {
		if NameRe.MatchString(filepath.Base(f)) {
			ok = append(ok, f)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ok)))
	for _, old := range ok[min(len(ok), max(1, keep)):] {
		os.Remove(old)
		os.Remove(old + ".json")
	}
}

// file = _backup_file(container, filename).
func (s *Service) file(container, filename string) (string, error) {
	if !NameRe.MatchString(filename) {
		return "", &InputError{"Invalid backup name"}
	}
	dir, err := s.appDir(container)
	if err != nil {
		return "", err
	}
	f := filepath.Join(dir, filename)
	if !exists(f) {
		return "", &InputError{"Backup not found"}
	}
	return f, nil
}

// Delete = delete_backup().
func (s *Service) Delete(container, filename string) error {
	f, err := s.file(container, filename)
	if err != nil {
		return err
	}
	os.Remove(f)
	os.Remove(f + ".json")
	return nil
}
