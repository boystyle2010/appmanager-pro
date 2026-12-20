package pyx

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
)

// Realpath = os.path.realpath(p) / Path(p).resolve() (strict=False) của Python 3.13 trên POSIX: theo symlink từng
// phần còn tồn tại, phần không tồn tại giữ nguyên, ".." áp dụng SAU khi đã giải symlink phía trước, vòng lặp symlink
// thì dừng ở đường dẫn link. Path("") = thư mục hiện tại.
func Realpath(p string) string {
	path := "/"
	if !strings.HasPrefix(p, "/") {
		if wd, err := os.Getwd(); err == nil {
			path = wd
		}
	}
	type item struct {
		name    string
		resolve string // != "": đánh dấu symlink newpath đã giải xong (seen[newpath] = path)
	}
	var rest []item
	push := func(s string) {
		parts := strings.Split(s, "/")
		for i := len(parts) - 1; i >= 0; i-- {
			rest = append(rest, item{name: parts[i]})
		}
	}
	push(p)
	seen := map[string]*string{}
	for len(rest) > 0 {
		it := rest[len(rest)-1]
		rest = rest[:len(rest)-1]
		if it.resolve != "" {
			v := path
			seen[it.resolve] = &v
			continue
		}
		name := it.name
		if name == "" || name == "." {
			continue
		}
		if name == ".." {
			if i := strings.LastIndex(path, "/"); i > 0 {
				path = path[:i]
			} else {
				path = "/"
			}
			continue
		}
		newpath := path + "/" + name
		if path == "/" {
			newpath = "/" + name
		}
		st, err := os.Lstat(newpath)
		if err != nil || st.Mode()&os.ModeSymlink == 0 {
			path = newpath
			continue
		}
		if v, ok := seen[newpath]; ok {
			if v != nil {
				path = *v
			} else {
				path = newpath // vòng lặp symlink
			}
			continue
		}
		target, err := os.Readlink(newpath)
		if err != nil {
			path = newpath
			continue
		}
		seen[newpath] = nil
		if strings.HasPrefix(target, "/") {
			path = "/"
		}
		rest = append(rest, item{resolve: newpath})
		push(target)
	}
	return path
}

// Inside = _inside(child, parent) của app_backup: sau khi resolve, child nằm TRONG parent (khác parent).
func Inside(child, parent string) bool {
	c, p := Realpath(child), Realpath(parent)
	if c == p {
		return false
	}
	if p == "/" {
		return true
	}
	return strings.HasPrefix(c, p+"/")
}

// ErrDecode = UnicodeDecodeError khi đọc file văn bản UTF-8.
var ErrDecode = errors.New("'utf-8' codec can't decode the file")

// ReadText = Path.read_text(encoding="utf-8"): UTF-8 chặt, xuống dòng "universal" (\r\n và \r → \n).
func ReadText(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(b) {
		i := 0
		for i < len(b) {
			r, n := utf8.DecodeRune(b[i:])
			if r == utf8.RuneError && n <= 1 {
				break
			}
			i += n
		}
		return "", fmt.Errorf("'utf-8' codec can't decode byte 0x%02x in position %d: invalid start byte", b[i], i)
	}
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	b = bytes.ReplaceAll(b, []byte("\r"), []byte("\n"))
	return string(b), nil
}

// WriteText = Path.write_text(text, encoding="utf-8") trên Linux (không đổi xuống dòng).
func WriteText(path, text string) error {
	return os.WriteFile(path, []byte(text), 0o666)
}

// Suffix = PurePath.suffix (Python 3.13): "" nếu tên bắt đầu bằng "." và không có "." khác, hoặc kết thúc bằng ".".
func Suffix(name string) string {
	i := strings.LastIndex(name, ".")
	if i <= 0 || i == len(name)-1 {
		return ""
	}
	return name[i:]
}
