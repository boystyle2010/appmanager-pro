package pyx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteTextIsAtomicAndRefusesLinks(t *testing.T) {
	d := t.TempDir()
	p, victim := filepath.Join(d, "docker-compose.yml"), filepath.Join(d, "victim")
	_ = os.WriteFile(p, []byte("old"), 0o600)
	before, _ := os.Stat(p)
	if err := WriteText(p, "new"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(p)
	if os.SameFile(before, after) || after.Mode().Perm() != 0o600 {
		t.Fatal("not replaced, or mode changed", after.Mode())
	}
	_ = os.WriteFile(victim, []byte("victim"), 0o644)
	_ = os.Remove(p)
	_ = os.Symlink(victim, p)
	if WriteText(p, "x") == nil {
		t.Fatal("wrote through a link")
	}
	if err := WriteOver(p, "bak"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "victim" {
		t.Fatal("victim changed")
	}
	_ = os.Remove(p)
	_ = os.Symlink(filepath.Join(d, "dangling"), p)
	if WriteText(p, "x") == nil {
		t.Fatal("created a file through a dangling link")
	}
	left, _ := filepath.Glob(filepath.Join(d, ".*"))
	if len(left) != 0 {
		t.Fatal("temp files left", left)
	}
}

// FIX-55: thư mục trên đường dẫn là symlink.
func TestWriteRefusesLinkedFolder(t *testing.T) {
	d := t.TempDir()
	data, disk := filepath.Join(d, "AppData"), filepath.Join(d, "disk")
	for _, x := range []string{data + "/victim", data + "/app/stack", disk + "/big", d + "/stacks/other"} {
		_ = os.MkdirAll(x, 0o755)
	}
	t.Setenv("APPDATA_DIR", data)
	t.Setenv("CASAOS_APPS_DIR", filepath.Join(d, "casa"))
	for _, c := range []struct {
		link, target string
		ok           bool
	}{
		{data + "/link", data + "/victim", false},
		{data + "/app/stack/in", disk + "/big", false},
		{d + "/stacks/link", d + "/stacks/other", false},
		{data + "/big", disk + "/big", true},
		{data + "/gone", data + "/not-there-yet", false},
	} {
		if err := os.Symlink(c.target, c.link); err != nil {
			t.Fatal(err)
		}
		for _, write := range []func(string, string) error{WriteText, WriteOver} {
			err := write(c.link+"/docker-compose.yml", "x")
			_, serr := os.Stat(c.target + "/docker-compose.yml")
			if (err == nil) != c.ok || (serr == nil) != c.ok || err != nil && !strings.Contains(err.Error(), c.link) {
				t.Fatal(c.link, err, serr)
			}
		}
	}
	moved := filepath.Join(d, "moved") // cả AppData nằm ở ổ khác
	_ = os.Symlink(data, moved)
	t.Setenv("APPDATA_DIR", moved)
	if err := WriteText(moved+"/app/docker-compose.yml", "x"); err != nil {
		t.Fatal(err)
	}
	if err := WriteText(data+"/link/docker-compose.yml", "x"); err == nil {
		t.Fatal("link reached through the real path")
	}
}

// Từ ngoài AppData / CasaOS dẫn vào thư mục của một app khác.
func TestWriteRefusesLinkIntoAnotherApp(t *testing.T) {
	d := t.TempDir()
	data, casa := filepath.Join(d, "AppData"), filepath.Join(d, "casa")
	t.Setenv("APPDATA_DIR", data)
	t.Setenv("CASAOS_APPS_DIR", casa)
	for _, x := range []string{data + "/victim", data + "/same", casa, d + "/srv/own"} {
		_ = os.MkdirAll(x, 0o755)
	}
	for _, c := range []struct {
		link, target, sub string
		ok                bool
	}{
		{d + "/srv/link", data + "/victim", "", false},
		{d + "/srv/own/link", data, "/victim", false},
		{casa + "/evil", data + "/victim", "", false},
		{casa + "/same", data + "/same", "", true},
	} {
		if err := os.Symlink(c.target, c.link); err != nil {
			t.Fatal(err)
		}
		err := WriteText(c.link+c.sub+"/docker-compose.yml", "x")
		_, serr := os.Stat(c.target + c.sub + "/docker-compose.yml")
		if (err == nil) != c.ok || (serr == nil) != c.ok {
			t.Error(c.link, err, serr)
		}
	}
	// ".." sau symlink: nhân hệ điều hành đi theo symlink trước
	if err := WriteText(d+"/srv/link/../victim/docker-compose.yml", "x"); err == nil {
		t.Error("written through link/..")
	}
}
