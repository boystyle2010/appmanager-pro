package pyx

import (
	"os"
	"path/filepath"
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
