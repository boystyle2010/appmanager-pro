package compose

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type box struct {
	u    *Uninstaller
	info AppInfo
	data string
}

func newBox(t *testing.T, name string, binds ...string) *box {
	t.Helper()
	b := &box{data: filepath.Join(t.TempDir(), "AppData")}
	for i, x := range binds {
		binds[i] = filepath.Join(b.data, x)
		_ = os.MkdirAll(binds[i], 0o755)
		_ = os.WriteFile(filepath.Join(binds[i], "f"), []byte("x"), 0o644)
	}
	top := strings.SplitN(strings.TrimPrefix(binds[0], b.data+"/"), "/", 2)[0]
	b.info = AppInfo{Name: name, AppData: filepath.Join(b.data, top), Binds: binds}
	b.u = &Uninstaller{AppDataDir: b.data, CasaDir: filepath.Join(b.data, "none"),
		Lookup:      func(string) (AppInfo, bool) { return b.info, true },
		MountPoints: func() ([]string, error) { return nil, nil }}
	return b
}

func (b *box) run(t *testing.T) string {
	t.Helper()
	r := b.u.Uninstall(b.info.Name, false, false, true, b.info.Name, nil)
	if r["ok"] != true {
		t.Fatal(r)
	}
	return r["logs"].(string)
}

func (b *box) has(p string) bool { _, err := os.Lstat(filepath.Join(b.data, p)); return err == nil }

// FIX-45
func TestUninstallAppData(t *testing.T) {
	t.Run("own folder", func(t *testing.T) {
		b := newBox(t, "web", "web/config")
		if log := b.run(t); b.has("web") || !strings.Contains(log, "Deleted AppData folder") {
			t.Fatal(log)
		}
	})
	t.Run("folder shared by name only", func(t *testing.T) {
		b := newBox(t, "web", "media/web")
		_ = os.MkdirAll(filepath.Join(b.data, "media/films"), 0o755)
		if log := b.run(t); b.has("media/web") || !b.has("media/films") {
			t.Fatal(log)
		}
	})
	t.Run("used by another container", func(t *testing.T) {
		b := newBox(t, "web", "web")
		b.u.FolderUsers = func(string, string) ([]string, error) { return []string{"db"}, nil }
		if log := b.run(t); !b.has("web/f") || !strings.Contains(log, "also used by db") || strings.Contains(log, "Deleted") {
			t.Fatal(log)
		}
	})
	t.Run("docker does not answer", func(t *testing.T) {
		b := newBox(t, "web", "web")
		b.u.FolderUsers = func(string, string) ([]string, error) { return nil, errors.New("down") }
		if log := b.run(t); !b.has("web/f") || strings.Contains(log, "Deleted") {
			t.Fatal(log)
		}
	})
	t.Run("disk mounted inside", func(t *testing.T) {
		b := newBox(t, "web", "web")
		b.u.MountPoints = func() ([]string, error) { return []string{"/", b.data, filepath.Join(b.data, "web/usb")}, nil }
		if log := b.run(t); !b.has("web/f") || !strings.Contains(log, "is mounted there") {
			t.Fatal(log)
		}
	})
	t.Run("delete fails", func(t *testing.T) {
		b := newBox(t, "web", "web")
		b.u.RemoveTree = func(string) error { return errors.New("read-only file system") }
		if log := b.run(t); strings.Contains(log, "Deleted") || !strings.Contains(log, "read-only file system") {
			t.Fatal(log)
		}
	})
	t.Run("symlink to another app", func(t *testing.T) {
		b := newBox(t, "web", "other")
		_ = os.Symlink(filepath.Join(b.data, "other"), filepath.Join(b.data, "web"))
		b.info.AppData, b.info.Binds = filepath.Join(b.data, "web"), nil
		if log := b.run(t); !b.has("other/f") || strings.Contains(log, "Deleted") {
			t.Fatal(log)
		}
	})
}

func TestMountTable(t *testing.T) {
	f := filepath.Join(t.TempDir(), "mountinfo")
	_ = os.WriteFile(f, []byte("1 0 8:1 / / rw - ext4 a rw\n2 1 8:2 /x /nowhere/app/my\\040disk rw - ext4 b rw\n3 1 8:2 /x /nowhere/apple rw - ext4 b rw\n"), 0o644)
	got, err := mountsIn(f, "/nowhere/app")
	if err != nil || len(got) != 1 || got[0] != "/nowhere/app/my disk" {
		t.Fatal(got, err)
	}
}

// FIX-46: symlink, sao lưu lỗi, không ghi lại được.
func TestApplyNeverWritesThroughLinkOrWithoutBackup(t *testing.T) {
	a, path, _ := newApply(t)
	raw, _ := os.ReadFile(path)
	victim := filepath.Join(t.TempDir(), "victim.yml")
	_ = os.WriteFile(victim, raw, 0o644)
	_ = os.Remove(path)
	_ = os.Symlink(victim, path)
	res := a.Apply("web", "Web", "1", "web", path, "services:\n  web:\n    image: x\n", false)
	if b, _ := os.ReadFile(victim); res.Str("error") == "" || string(b) != string(raw) {
		t.Fatal(res, string(b))
	}
	_ = os.Remove(path)
	_ = os.WriteFile(path, raw, 0o640)
	a.DataDir = filepath.Join(path, "not-a-dir")
	res = a.Apply("web", "Web", "1", "web", path, "services:\n  web:\n    image: x\n", false)
	if b, _ := os.ReadFile(path); !strings.Contains(res.Str("error"), "nothing was changed") || string(b) != string(raw) {
		t.Fatal(res, string(b))
	}
}
