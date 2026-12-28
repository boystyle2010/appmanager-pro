package pyx

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// WriteText ghi file nguyên tử (FIX-46): file tạm cùng thư mục → fsync → đổi tên, giữ quyền và chủ của file cũ.
// Mất điện / hết dung lượng giữa chừng thì file cũ còn nguyên. File đích là symlink → từ chối: thư mục app thường
// được mount vào container, container đó có thể trỏ docker-compose.yml sang file của app khác.
func WriteText(path, text string) error { return writeFile(path, text, false) }

// WriteOver như WriteText nhưng symlink ở đường dẫn đích bị THAY bằng file thật (file .bak, file tạm của mình).
func WriteOver(path, text string) error { return writeFile(path, text, true) }

// checkFolder (FIX-55): từ chối khi một thư mục trên đường dẫn là symlink dẫn sang chỗ của app khác. Vẫn cho phép symlink
// người dùng tự đặt để chuyển dữ liệu sang ổ khác: cả /DATA, cả AppData, hoặc thư mục của riêng một app.
func checkFolder(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	folder := filepath.Dir(abs)
	refuse := func(link string) error {
		return fmt.Errorf("%s is a symbolic link to another folder; AppManager does not write through links. Replace it with a real folder first", link)
	}
	if real := Realpath(dirOf(path)); !sameApp(folder, real) { // dirOf: theo nhân hệ điều hành, không gộp ".." trước
		return fmt.Errorf("%s leads to %s through a symbolic link, which belongs to another app; AppManager does not write through links. Use the compose file at its real path instead", folder, real)
	}
	for _, r := range roots() {
		root, real := r[0], r[1]
		base := root
		if !within(folder, base) {
			if base = real; !within(folder, base) {
				continue
			}
		}
		cur, depth := base, 0
		for _, part := range strings.Split(folder[len(base):], "/") {
			if part == "" {
				continue
			}
			cur = filepath.Join(cur, part)
			if isLink(cur) && (depth > 0 || within(Realpath(cur), real)) {
				return refuse(cur)
			}
			depth++
		}
		return nil
	}
	if parent := Realpath(filepath.Dir(folder)); isLink(folder) && parent != "/" && within(Realpath(folder), parent) {
		return refuse(folder)
	}
	return nil
}

// dirOf = os.path.dirname: không rút gọn đường dẫn.
func dirOf(p string) string {
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return "."
	}
	return p[:i+1]
}

// roots: thư mục gốc của các app (đường dẫn cấu hình, đường dẫn thật).
func roots() (out [][2]string) {
	for _, d := range [][2]string{{"APPDATA_DIR", "/DATA/AppData"}, {"CASAOS_APPS_DIR", "/var/lib/casaos/apps"}} {
		root := os.Getenv(d[0])
		if root == "" {
			root = d[1]
		}
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
		out = append(out, [2]string{root, Realpath(root)})
	}
	return out
}

// appOf: tên app (thư mục cấp một) của folder trong các gốc này; "" = chính thư mục gốc, "/" = nằm ngoài.
func appOf(folder string, bases ...string) string {
	for _, b := range bases {
		if within(folder, b) {
			app, _, _ := strings.Cut(strings.Trim(folder[len(strings.TrimRight(b, "/")):], "/"), "/")
			return app
		}
	}
	return "/"
}

// sameApp: đường dẫn thật nằm trong AppData / CasaOS thì đường dẫn đang ghi cũng phải là của đúng app đó.
func sameApp(folder, real string) bool {
	rs := roots()
	for _, r := range rs {
		app := appOf(real, r[1])
		if app == "/" {
			continue
		}
		for _, x := range rs {
			if appOf(folder, x[0], x[1]) == app {
				return true
			}
		}
		return false
	}
	return true
}

// within: path chính là dir hoặc nằm trong dir (so chuỗi).
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimRight(dir, "/")+"/")
}

func isLink(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.Mode()&fs.ModeSymlink != 0
}

func writeFile(path, text string, replaceLink bool) error {
	if err := checkFolder(path); err != nil {
		return err
	}
	perm := fs.FileMode(0o666) // file mới: umask quyết định, như Path.write_text
	uid, gid := -1, -1
	st, err := os.Lstat(path)
	switch {
	case err == nil && st.Mode()&fs.ModeSymlink != 0:
		if !replaceLink {
			return fmt.Errorf("%s is a symbolic link; AppManager does not write through links. Replace it with a regular file first", path)
		}
		st = nil
	case err == nil && !st.Mode().IsRegular():
		return fmt.Errorf("%s is not a regular file", path)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	case err != nil:
		st = nil
	}
	if st != nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(sys.Uid), int(sys.Gid)
		}
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmp := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".amp-"+hex.EncodeToString(rnd[:]))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		return fail(err)
	}
	if st != nil {
		_ = f.Chown(uid, gid) // không phải root thì chủ cũ có thể không đặt lại được
		if err := f.Chmod(st.Mode().Perm()); err != nil {
			return fail(err)
		}
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return fail(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		if st != nil && errors.Is(err, syscall.EBUSY) { // chính file này được mount riêng: không đổi tên đè được
			return writeInPlace(path, text)
		}
		return err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

func writeInPlace(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
