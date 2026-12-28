package compose

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUninstallRefusesSelfAndConfirm(t *testing.T) {
	u := &Uninstaller{Lookup: func(string) (AppInfo, bool) {
		return AppInfo{Name: "appmanager-pro", IsSelf: true}, true
	}}
	if u.Uninstall("appmanager-pro", true, false, false, "", nil)["error"] != "Cannot uninstall AppManager Pro from inside itself." {
		t.Fatal("self")
	}
	u.Lookup = func(string) (AppInfo, bool) { return AppInfo{Name: "Web", AppData: "/data/Web"}, true }
	err, _ := u.Uninstall("Web", false, false, true, "nope", nil)["error"].(string)
	if !strings.Contains(err, "Please type 'Web'") {
		t.Fatal(err)
	}
}

func TestUninstallSharedStackKeepsFolders(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "docker-compose.yml")
	_ = os.WriteFile(path, []byte("x"), 0o644)
	var cmd string
	u := &Uninstaller{
		CasaDir: dir, AppDataDir: filepath.Join(dir, "ad"),
		Lookup: func(string) (AppInfo, bool) {
			return AppInfo{Name: "immich", Project: "immich", Service: "immich", ComposePath: path, AppData: filepath.Join(dir, "ad", "immich")}, true
		},
		StackNames: func(string, string) []string { return []string{"redis"} },
		Run: func(c []string, _ string) (int, string) {
			cmd = strings.Join(c, " ")
			return 0, "rm-out"
		},
	}
	_ = os.MkdirAll(filepath.Join(dir, "ad", "immich"), 0o755)
	res := u.Uninstall("immich", true, true, true, "immich", nil)
	if res["ok"] != true {
		t.Fatal(res)
	}
	logs, _ := res["logs"].(string)
	if !strings.Contains(cmd, "rm -s -f immich") || !strings.Contains(logs, "Kept the compose folder") || !strings.Contains(logs, "Kept the AppData") {
		t.Fatal(cmd, logs)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("compose removed")
	}
}

func TestUninstallKeepsSharedImage(t *testing.T) {
	u := &Uninstaller{
		Lookup: func(n string) (AppInfo, bool) {
			if n == "a" {
				return AppInfo{Name: "a", ImageID: "sha"}, true
			}
			return AppInfo{}, false
		},
		ImageUsers: func(string, string) []ImageUserInfo {
			return []ImageUserInfo{{Name: "b", Status: "running"}}
		},
		StopRemove: func(string, bool, string) error { return nil },
	}
	res := u.Uninstall("a", false, true, false, "", nil)
	logs, _ := res["logs"].(string)
	if !strings.Contains(logs, "Image kept: it is still used by b (running).") {
		t.Fatal(logs)
	}
	res = u.Uninstall("a", false, true, false, "", []string{"b"})
	logs, _ = res["logs"].(string)
	if !strings.Contains(logs, "Also uninstalled b") {
		t.Fatal(logs)
	}
}

func TestSafeSubpath(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "app")
	_ = os.MkdirAll(child, 0o755)
	if !safeSub(child, root) || safeSub(root, root) {
		t.Fatal("safe")
	}
}

func TestUninstallStopsWhenAComposeFileIsMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "docker-compose.yml")
	_ = os.WriteFile(path, []byte("services: {}\n"), 0o644)
	ran := 0
	u := &Uninstaller{
		Lookup:     func(string) (AppInfo, bool) { return AppInfo{Name: "web", ComposePath: path}, true },
		ComposeCmd: func(string, string) ([]string, error) { return nil, errors.New("b.yml cannot be read") },
		Run:        func([]string, string) (int, string) { ran++; return 0, "" },
	}
	res := u.Uninstall("web", true, false, false, "", nil)
	if msg, _ := res["error"].(string); res["ok"] != false || ran != 0 || !strings.Contains(msg, "Nothing was removed") {
		t.Fatal(res, ran)
	}
}
