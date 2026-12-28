package compose

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// AppInfo là phần uninstall / apply cần từ get_app_by_name.
type AppInfo struct {
	Name, Title, Image, ImageID, Project, Service, ComposePath, AppData, Manage string
	IsSelf                                                                      bool
	Binds                                                                       []string // nguồn của các bind mount
}

// ImageUserInfo = một phần tử image_users.
type ImageUserInfo struct {
	Name, Status string
	IsSelf       bool
}

// Uninstaller = uninstall_app / uninstall_check. Hàm nil = bước đó bỏ qua.
type Uninstaller struct {
	CasaDir, AppDataDir string
	Lookup              func(name string) (AppInfo, bool)
	ImageUsers          func(imageID, except string) []ImageUserInfo
	// FolderUsers: container khác đang mount thư mục này, thư mục con, hoặc thư mục cha (dưới AppData).
	FolderUsers func(path, except string) ([]string, error)
	MountPoints func() ([]string, error) // nil = /proc/self/mountinfo
	StackNames  func(project, except string) []string
	ComposeCmd  func(path, name string) ([]string, error)
	// Released: app đã gỡ mà AppManager còn giữ container cũ của nó → đổi sang tên thường, trả câu nhật ký.
	Released    func(name string) string
	Run         func(cmd []string, cwd string) (int, string)
	StopRemove  func(name string, removeImage bool, imageID string) error
	RemoveImage func(id string) (string, error)
	RemoveTree  func(path string) error
}

// Check = uninstall_check().
func (u *Uninstaller) Check(name string) map[string]any {
	info, ok := u.Lookup(name)
	if !ok {
		return map[string]any{"ok": false, "error": "Container not found"}
	}
	var users []ImageUserInfo
	if u.ImageUsers != nil {
		users = u.ImageUsers(info.ImageID, name)
	}
	var mounts []string
	targets := dataTargets(info)
	mounts, _ = u.folderUsers(targets, name)
	if targets == nil {
		targets = []string{}
	}
	var others []string
	if info.Project != "" && info.Service != "" && u.StackNames != nil {
		others = u.StackNames(info.Project, name)
	}
	iu := make([]any, len(users))
	for i, x := range users {
		iu[i] = map[string]any{"name": x.Name, "status": x.Status, "is_self": x.IsSelf}
	}
	if mounts == nil {
		mounts = []string{}
	}
	if others == nil {
		others = []string{}
	}
	return map[string]any{
		"ok": true, "image": info.Image, "image_users": iu, "appdata_path": info.AppData, "appdata_delete": targets,
		"appdata_users": mounts, "project": info.Project, "stack_others": others, "manage": info.Manage,
	}
}

// Uninstall = uninstall_app().
func (u *Uninstaller) Uninstall(name string, removeCompose, removeImages, removeAppData bool, confirm string, removeImageUsers []string) map[string]any {
	info, ok := u.Lookup(name)
	if !ok {
		return map[string]any{"ok": false, "error": "Container not found"}
	}
	if info.IsSelf {
		return map[string]any{"ok": false, "error": "Cannot uninstall AppManager Pro from inside itself."}
	}
	if removeAppData && !strings.EqualFold(strings.TrimSpace(confirm), info.Name) {
		return map[string]any{"ok": false, "error": fmt.Sprintf("Please type '%s' to confirm AppData deletion.", info.Name)}
	}
	var logs []string
	also := []string{}
	if removeImages && info.ImageID != "" && u.ImageUsers != nil {
		users := u.ImageUsers(info.ImageID, name)
		if len(users) > 0 {
			names := map[string]bool{}
			self := false
			for _, x := range users {
				names[x.Name] = true
				if x.IsSelf {
					self = true
				}
			}
			if !self && sameSet(removeImageUsers, names) {
				for n := range names {
					also = append(also, n)
				}
				sort.Strings(also)
			} else {
				removeImages = false
				parts := make([]string, len(users))
				for i, x := range users {
					parts[i] = fmt.Sprintf("%s (%s)", x.Name, x.Status)
				}
				logs = append(logs, "Image kept: it is still used by "+strings.Join(parts, ", ")+".")
			}
		}
	}
	if len(also) > 0 {
		removeImages = false
	}
	others := 0
	if info.Project != "" && u.StackNames != nil {
		others = len(u.StackNames(info.Project, name))
	}
	shared := info.ComposePath != "" && info.Service != "" && others > 0
	composeExists := info.ComposePath != "" && isFile(info.ComposePath)
	var base []string
	if composeExists {
		var err error
		if base, err = u.cmd(info.ComposePath, name); err != nil {
			return map[string]any{"ok": false, "error": err.Error() + ". Nothing was removed", "logs": joinLogs(logs)}
		}
	}
	if shared && composeExists {
		cmd := append(base, "rm", "-s", "-f", info.Service)
		rc, out := u.run(cmd, filepath.Dir(info.ComposePath))
		logs = append(logs, strings.TrimSpace(out))
		if rc != 0 {
			return map[string]any{"ok": false, "error": "docker compose rm failed", "logs": joinLogs(logs)}
		}
		logs = append(logs, fmt.Sprintf("Removed service '%s' only — other services of '%s' keep running.", info.Service, info.Project))
		if removeImages && info.ImageID != "" {
			logs = append(logs, u.rmImage(info.ImageID))
		}
		removeCompose = false
		logs = append(logs, "Kept the compose folder because other services still use it.")
		if removeAppData {
			removeAppData = false
			logs = append(logs, "Kept the AppData folder because it may be shared by the other services.")
		}
	} else if composeExists {
		cmd := append(base, "down", "--remove-orphans")
		if removeImages {
			cmd = append(cmd, "--rmi", "all")
		}
		rc, out := u.run(cmd, filepath.Dir(info.ComposePath))
		logs = append(logs, strings.TrimSpace(out))
		if rc != 0 {
			return map[string]any{"ok": false, "error": "docker compose down failed", "logs": joinLogs(logs)}
		}
	} else {
		if u.StopRemove != nil {
			if err := u.StopRemove(name, removeImages, info.ImageID); err != nil {
				return map[string]any{"ok": false, "error": err.Error(), "logs": joinLogs(logs)}
			}
		}
		logs = append(logs, fmt.Sprintf("Stopped & removed container %s.", name))
	}
	if removeCompose && info.ComposePath != "" {
		cdir := filepath.Dir(info.ComposePath)
		if safeSub(cdir, u.CasaDir) {
			logs = append(logs, u.deleteFolder(cdir, "Removed CasaOS app folder", "CasaOS app folder"))
		} else {
			logs = append(logs, fmt.Sprintf("Skipped compose folder removal (outside CasaOS apps dir): %s", cdir))
		}
	}
	if removeAppData && info.AppData != "" {
		logs = append(logs, u.removeAppData(info)...)
	}
	if u.Released != nil {
		logs = append(logs, u.Released(name))
	}
	if len(also) > 0 {
		for _, other := range also {
			r := u.Uninstall(other, false, false, false, "", nil)
			word := "done"
			if r["ok"] != true {
				word, _ = r["error"].(string)
				if word == "" {
					word = "failed"
				}
			}
			logs = append(logs, fmt.Sprintf("Also uninstalled %s (it used the same image): %s", other, word))
		}
		logs = append(logs, u.rmImage(info.ImageID))
	}
	return map[string]any{"ok": true, "logs": joinLogs(logs)}
}

func (u *Uninstaller) cmd(path, name string) ([]string, error) {
	if u.ComposeCmd != nil {
		return u.ComposeCmd(path, name)
	}
	return []string{"docker", "compose", "-f", path}, nil
}

func (u *Uninstaller) run(cmd []string, cwd string) (int, string) {
	if u.Run == nil {
		return 0, ""
	}
	return u.Run(cmd, cwd)
}

func (u *Uninstaller) rmImage(id string) string {
	if u.RemoveImage == nil {
		return "Removed image."
	}
	msg, err := u.RemoveImage(id)
	if err != nil {
		return fmt.Sprintf("Image kept (still in use or error: %s)", err.Error())
	}
	if msg != "" {
		return msg
	}
	return "Removed image."
}

func (u *Uninstaller) rmTree(path string) error {
	if u.RemoveTree != nil {
		return u.RemoveTree(path)
	}
	return os.RemoveAll(path)
}

func sameSet(list []string, names map[string]bool) bool {
	if len(list) != len(names) {
		return false
	}
	seen := map[string]bool{}
	for _, n := range list {
		if !names[n] || seen[n] {
			return false
		}
		seen[n] = true
	}
	return true
}

func safeSub(target, parent string) bool {
	if target == "" || parent == "" {
		return false
	}
	t, p := realPath(target), realPath(parent)
	if t == p {
		return false
	}
	rel, err := filepath.Rel(p, t)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func joinLogs(lines []string) string {
	var keep []string
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}
