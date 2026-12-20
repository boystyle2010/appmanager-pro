package snapshot

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

const pySetup = `
from pathlib import Path
import app.core.compose_snapshot as cs
inp = json.load(sys.stdin)
cs.SNAP_DIR = Path(inp["dir"])
`

func TestParseAndChangedMatchPython(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "docker-compose.yml")
	if err := os.WriteFile(p, []byte("a: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mt := time.Date(2026, 11, 22, 23, 20, 10, 500_000_000, time.UTC)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
	vals := []string{"2026-11-22T23:20:01.123456789Z", "2026-11-22T23:20:01Z", "2026-11-22T23:20:08Z", "2026-11-22T23:20:09Z",
		"0001-01-01T00:00:00Z", "", "garbage", "2026-11-22", "2026-11-22 23:20:01", "2026-11-22T23:20:01+07:00"}
	var py struct {
		Parsed  []float64
		Changed []bool
	}
	pyref.Run(t, pySetup+`
print(json.dumps({"Parsed": [cs._parse_docker_time(v) for v in inp["vals"]],
                  "Changed": [cs.compose_changed_since_created(inp["p"], {"Created": v}) for v in inp["vals"]]}))
`, map[string]any{"dir": dir, "vals": vals, "p": p}, &py)
	for i, v := range vals {
		if g := ParseDockerTime(v); g != py.Parsed[i] {
			t.Errorf("parse(%q) go %v py %v", v, g, py.Parsed[i])
		}
		if g := ChangedSinceCreated(p, docker.Obj{"Created": v}); g != py.Changed[i] {
			t.Errorf("changed(%q) go %v py %v", v, g, py.Changed[i])
		}
	}
}

// TestSaveGetRollbackCross: Python ghi → Go đọc và ngược lại; rollback_compose_text giống nhau.
func TestSaveGetRollbackCross(t *testing.T) {
	dir := t.TempDir()
	comp := filepath.Join(dir, "docker-compose.yml")
	if err := os.WriteFile(comp, []byte("services:\r\n  web:\r\n    image: a\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(dir, "good")
	s := &Store{Dir: snap, Now: time.Now}
	var py struct {
		Good  *string
		Other *string
	}
	// Python lưu (đọc file → CRLF thành LF), Go đọc
	pyref.Run(t, pySetup+`
cs.save_good("web", inp["p"])
print(json.dumps({"Good": cs.get_good("web", inp["p"]), "Other": cs.get_good("web", "/other.yml")}))
`, map[string]any{"dir": snap, "p": comp}, &py)
	g, ok := s.GetGood("web", comp)
	if !ok || py.Good == nil || g != *py.Good || py.Other != nil {
		t.Fatalf("go %q %v py %v", g, ok, py.Good)
	}
	if _, ok := s.GetGood("web", "/other.yml"); ok {
		t.Error("other compose path must not match")
	}
	if _, ok := s.GetGood("../x", comp); ok {
		t.Error("invalid name")
	}
	// Go lưu bản mới → Python đọc
	txt := "services:\n  web:\n    image: b\n"
	s.SaveGood("web", comp, &txt)
	pyref.Run(t, pySetup+`
print(json.dumps({"Good": cs.get_good("web", inp["p"]), "Other": None}))
`, map[string]any{"dir": snap, "p": comp}, &py)
	if py.Good == nil || *py.Good != txt {
		t.Fatalf("python read %v", py.Good)
	}
	// rollback: file sửa sau lúc tạo container → bản chạy tốt; không sửa → file hiện tại
	var pr struct{ A, B []string }
	pyref.Run(t, pySetup+`
a = cs.rollback_compose_text("web", inp["p"], "CUR", {"Created": "2000-01-01T00:00:00Z"})
b = cs.rollback_compose_text("web", inp["p"], "CUR", {"Created": "2999-01-01T00:00:00Z"})
print(json.dumps({"A": list(a), "B": list(b)}))
`, map[string]any{"dir": snap, "p": comp}, &pr)
	a1, a2 := s.RollbackText("web", comp, "CUR", docker.Obj{"Created": "2000-01-01T00:00:00Z"})
	b1, b2 := s.RollbackText("web", comp, "CUR", docker.Obj{"Created": "2999-01-01T00:00:00Z"})
	if a1 != pr.A[0] || a2 != pr.A[1] || b1 != pr.B[0] || b2 != pr.B[1] || a1 != txt {
		t.Errorf("rollback go %q %q / %q %q py %v %v", a1, a2, b1, b2, pr.A, pr.B)
	}
	meta, _ := os.ReadFile(filepath.Join(snap, "web.json"))
	if string(meta[:17]) != `{"compose_path": ` {
		t.Errorf("meta format %s", meta)
	}
}
