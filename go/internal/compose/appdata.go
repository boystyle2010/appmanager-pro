package compose

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// dataTargets: các thư mục thật sự thuộc app để xoá khi gỡ (FIX-45). Thư mục AppData suy từ mount đầu tiên có thể là
// thư mục chung (vd /DATA/AppData/media): chỉ xoá cả thư mục khi nó mang tên app / chứa file compose của app / được
// mount nguyên; còn lại chỉ xoá đúng các thư mục con mà app mount.
func dataTargets(info AppInfo) []string {
	dir := filepath.Clean(info.AppData)
	if info.AppData == "" {
		return nil
	}
	base := strings.ToLower(filepath.Base(dir))
	if base == strings.ToLower(info.Name) || (info.Project != "" && base == strings.ToLower(info.Project)) ||
		(info.ComposePath != "" && within(filepath.Dir(info.ComposePath), dir)) {
		return []string{dir}
	}
	var subs []string
	for _, b := range info.Binds {
		b = realPath(b)
		if b == realPath(dir) {
			return []string{dir}
		}
		if within(b, realPath(dir)) {
			subs = append(subs, b)
		}
	}
	sort.Strings(subs)
	var out []string
	for _, s := range subs { // bỏ thư mục nằm trong thư mục đã có
		if len(out) == 0 || !within(s, out[len(out)-1]) {
			out = append(out, s)
		}
	}
	return out
}

// within: path chính là dir hoặc nằm trong dir.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

func realPath(p string) string { return pyx.Realpath(p) }

// folderUsers: container khác đang dùng một trong các thư mục này. Không hỏi được Docker → lỗi (không được xoá).
func (u *Uninstaller) folderUsers(paths []string, except string) ([]string, error) {
	if u.FolderUsers == nil {
		return nil, nil
	}
	var out []string
	seen := map[string]bool{}
	for _, p := range paths {
		xs, err := u.FolderUsers(p, except)
		if err != nil {
			return nil, err
		}
		for _, x := range xs {
			if !seen[x] {
				seen[x] = true
				out = append(out, x)
			}
		}
	}
	return out, nil
}

// removeAppData xoá dữ liệu của app, trả các dòng nhật ký đúng với việc đã làm.
func (u *Uninstaller) removeAppData(info AppInfo) []string {
	targets := dataTargets(info)
	if len(targets) == 0 {
		return []string{fmt.Sprintf("Skipped AppData deletion: %s is not a folder of this app only", info.AppData)}
	}
	users, err := u.folderUsers(targets, info.Name)
	if err != nil {
		return []string{fmt.Sprintf("Kept the AppData folder: cannot check whether other apps use it (%s)", err)}
	}
	if len(users) > 0 {
		return []string{fmt.Sprintf("Kept the AppData folder because it is also used by %s: %s", strings.Join(users, ", "), strings.Join(targets, ", "))}
	}
	var logs []string
	for _, t := range targets {
		if !safeSub(t, u.AppDataDir) || !isRealDir(t) {
			logs = append(logs, fmt.Sprintf("Skipped AppData deletion (unsafe or missing path): %s", t))
			continue
		}
		logs = append(logs, u.deleteFolder(t, "Deleted AppData folder", "AppData folder"))
	}
	if top := filepath.Clean(info.AppData); len(targets) > 1 || targets[0] != top {
		for _, t := range targets { // thư mục cha còn trống thì dọn luôn (os.Remove không xoá thư mục có nội dung)
			for d := filepath.Dir(t); within(d, realPath(top)) && safeSub(d, u.AppDataDir); d = filepath.Dir(d) {
				if os.Remove(d) != nil {
					break
				}
			}
		}
	}
	return logs
}

// deleteFolder xoá một thư mục; không đi qua ổ đĩa / thư mục khác được mount bên trong, và chỉ báo đã xoá khi xoá được.
func (u *Uninstaller) deleteFolder(dir, done, what string) string {
	mounts, err := u.mountsUnder(dir)
	if err != nil {
		return fmt.Sprintf("Kept the %s: cannot check for mounted folders inside it (%s)", what, err)
	}
	if len(mounts) > 0 {
		return fmt.Sprintf("Kept the %s because another disk or folder is mounted there (%s): %s", what, strings.Join(mounts, ", "), dir)
	}
	if err := u.rmTree(dir); err != nil {
		return fmt.Sprintf("[ERROR] Could not delete the %s completely: %s", what, err)
	}
	if _, err := os.Lstat(dir); err == nil && u.RemoveTree == nil {
		return fmt.Sprintf("[ERROR] Could not delete the %s completely: %s still exists", what, dir)
	}
	return fmt.Sprintf("%s: %s", done, dir)
}

func (u *Uninstaller) mountsUnder(dir string) ([]string, error) {
	if u.MountPoints == nil {
		return mountsIn("/proc/self/mountinfo", dir)
	}
	all, err := u.MountPoints()
	return filterMounts(all, dir), err
}

func mountsIn(table, dir string) ([]string, error) {
	b, err := os.ReadFile(table)
	if errors.Is(err, fs.ErrNotExist) { // không phải Linux (chạy thử)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	var all []string
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) > 4 {
			all = append(all, unescape.Replace(f[4]))
		}
	}
	return filterMounts(all, dir), nil
}

func filterMounts(all []string, dir string) []string {
	real, clean := realPath(dir), filepath.Clean(dir)
	var out []string
	for _, m := range all {
		if within(m, real) || within(m, clean) {
			out = append(out, m)
		}
	}
	return out
}

// isRealDir: thư mục thật, không phải symlink tới thư mục khác.
func isRealDir(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.IsDir()
}
