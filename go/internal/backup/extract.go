package backup

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// member = một mục trong bản sao lưu (tên đã bỏ "/" cuối của thư mục như tarfile).
type member struct {
	h    *tar.Header
	name string
}

func (m member) isDir() bool  { return m.h.Typeflag == tar.TypeDir }
func (m member) isSym() bool  { return m.h.Typeflag == tar.TypeSymlink }
func (m member) isLink() bool { return m.h.Typeflag == tar.TypeLink }

func openArchive(path string) (*os.File, *tar.Reader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		f.Close()
		return nil, nil, fmt.Errorf("not a gzip file")
	}
	return f, tar.NewReader(gz), nil
}

// readMembers = tar.getmembers().
func readMembers(path string) ([]member, error) {
	f, tr, err := openArchive(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []member
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		name := h.Name
		if h.Typeflag == tar.TypeDir || (h.Typeflag == tar.TypeReg && strings.HasSuffix(name, "/")) {
			h.Typeflag = tar.TypeDir
			name = strings.TrimRight(name, "/")
		}
		out = append(out, member{h, name})
	}
}

// safeMembers = _safe_members(): chặn đường dẫn thoát ra ngoài thư mục đích (giữ quyền & chủ sở hữu).
// FIX-20: hardlink trỏ ra NGOÀI thư mục bằng đường dẫn tương đối ("../…") cũng bị chặn (Python chỉ chặn "/…").
func safeMembers(path, root string) ([]member, error) {
	members, err := readMembers(path)
	if err != nil {
		return nil, err
	}
	root = pyx.Realpath(root)
	within := func(t string) bool { return t == root || strings.HasPrefix(t, strings.TrimRight(root, "/")+"/") }
	for _, m := range members {
		var target string
		if m.isSym() {
			target = pyx.Realpath(filepath.Dir(root + "/" + m.name))
		} else {
			target = pyx.Realpath(root + "/" + m.name)
		}
		if strings.HasPrefix(m.name, "/") || !within(target) {
			return nil, &unsafeError{"Unsafe path in backup: " + m.name}
		}
		if m.isLink() && (strings.HasPrefix(m.h.Linkname, "/") || !within(pyx.Realpath(root+"/"+m.h.Linkname))) {
			return nil, &unsafeError{"Unsafe link in backup: " + m.name}
		}
	}
	return members, nil
}

type unsafeError struct{ msg string }

func (e *unsafeError) Error() string { return e.msg }

func lexists(p string) bool { _, err := os.Lstat(p); return err == nil }

// extract = tar.extractall(dest, members=…, numeric_owner=True, filter="fully_trusted"): lỗi ghi = dừng; lỗi đặt
// chủ sở hữu / quyền / thời gian thì bỏ qua (errorlevel 1). Thư mục đặt thuộc tính sau cùng (tên giảm dần).
func extract(path, dest string, keep func(member) bool) error {
	f, tr, err := openArchive(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var dirs []member
	root := pyx.Realpath(dest)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := h.Name
		if h.Typeflag == tar.TypeDir || (h.Typeflag == tar.TypeReg && strings.HasSuffix(name, "/")) {
			h.Typeflag = tar.TypeDir
			name = strings.TrimRight(name, "/")
		}
		m := member{h, name}
		if !keep(m) {
			continue
		}
		target := strings.TrimRight(filepath.Join(root, name), "/")
		if up := filepath.Dir(target); up != "" && !exists(up) {
			if err := os.MkdirAll(up, 0o777); err != nil {
				return err
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.Mkdir(target, 0o700); err != nil {
				if !errors.Is(err, os.ErrExist) || !isDir(target) {
					return err
				}
			}
			dirs = append(dirs, m)
			continue
		case tar.TypeReg, tar.TypeRegA:
			out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			if lexists(target) {
				if err := os.Remove(target); err != nil {
					return err
				}
			}
			if err := os.Symlink(h.Linkname, target); err != nil {
				return err
			}
		case tar.TypeLink:
			src := filepath.Join(root, h.Linkname)
			if !exists(src) {
				return fmt.Errorf("unable to resolve link inside archive")
			}
			if lexists(target) {
				if err := os.Remove(target); err != nil {
					return err
				}
			}
			if err := os.Link(src, target); err != nil {
				return err
			}
		default:
			if err := mknod(target, h); err != nil {
				return err
			}
		}
		setAttrs(target, h)
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].name > dirs[j].name })
	for _, d := range dirs {
		setAttrs(strings.TrimRight(filepath.Join(root, d.name), "/"), d.h)
	}
	return nil
}

// setAttrs = chown (khi chạy bằng root, số uid/gid) + chmod + utime; symlink chỉ lchown.
func setAttrs(target string, h *tar.Header) {
	if os.Geteuid() == 0 {
		_ = os.Lchown(target, h.Uid, h.Gid)
	}
	if h.Typeflag == tar.TypeSymlink {
		return
	}
	_ = os.Chmod(target, fileMode(h.Mode))
	mt := h.ModTime
	if mt.IsZero() {
		mt = time.Unix(0, 0)
	}
	_ = os.Chtimes(target, mt, mt)
}

// fileMode: quyền trong tar (gồm setuid / setgid / sticky) → os.FileMode.
func fileMode(m int64) os.FileMode {
	mode := os.FileMode(m & 0o777)
	if m&0o4000 != 0 {
		mode |= os.ModeSetuid
	}
	if m&0o2000 != 0 {
		mode |= os.ModeSetgid
	}
	if m&0o1000 != 0 {
		mode |= os.ModeSticky
	}
	return mode
}
