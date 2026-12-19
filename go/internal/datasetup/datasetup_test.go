package datasetup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

const pyPaths = `
import posixpath
from pathlib import Path
from app.core import data_setup as d
inp = json.load(sys.stdin)
out = {"norm": [], "allowed": [], "covers": [], "pathlib": [], "parent": [], "dirname": [], "roots": []}
for p in inp["paths"]:
    out["norm"].append(d.normalize_host_path(p))
    out["allowed"].append(list(d.path_allowed(p)))
    out["pathlib"].append(str(Path(p)) if p else ".")
    out["parent"].append(str(Path(p).parent) if p else ".")
    out["dirname"].append(posixpath.dirname(p))
for a, b in inp["covers"]:
    out["covers"].append(d._covers(a, b))
for dirs, mounted in inp["roots"]:
    out["roots"].append(json.dumps(d._suggest_roots(dirs, mounted)))
print(json.dumps(out))
`

func TestPathsMatchPython(t *testing.T) {
	paths := []string{"", "/", "  /DATA/AppData  ", "/DATA", "/DATA/AppData/", "//srv/x", "///a//b/./c/", "relative/x", "/a/../b",
		"/a/b/..", "/etc", "/etc/x", "/var/lib/docker", "/var/lib/docker/volumes/portainer_data/_data/compose",
		"/var/lib/docker/volumes/portainer_data/_data/compose/12", "/var/lib/docker/volumes/_x/_data/compose", "/home", "/home/u/apps",
		"/mnt/disk1", "/mnt", "/run/x", "/x/docker.sock", "/media/usb", "/var/lib/casaos/apps", "/a\x00b", "/ü/ñ", "/x/\u00a0",
		"/" + string(make([]byte, 0)) + "y", "/tmp", "/tmp/a", "/opt/stacks", "/usr/local", "/srv/data", "a", ".", "/a/.", "/a/b/c.yml",
		"/var/run/docker.sock", "/root/x", "/proc", "/DATA/AppData/x/../../..", "\t/DATA/AppData\n"}
	long := "/" + string(make([]rune, 0))
	for i := 0; i < 401; i++ {
		long += "a"
	}
	paths = append(paths, long, long[:400])
	coversIn := [][2]string{{"/a", "/a"}, {"/a", "/a/b"}, {"/a", "/ab"}, {"/a/", "/a/b"}, {"/", "/x"}, {"/a/b", "/a"}, {"", "/x"}, {"/a", ""}}
	roots := [][2][]string{
		{{"/DATA/AppData/web", "/DATA/AppData/db", "/opt/stacks/x", "/srv/compose/a/b"}, {"/DATA/AppData"}},
		{{"/home/u/apps/a", "/home/u/apps/b", "/home/u/c", "/var/lib/docker/volumes/p/_data/compose/1", "/var/lib/docker/volumes/p/_data/compose/2"}, {}},
		{{"/a/x", "/a/y/z", "/a/y", "relative", "", "/etc/app", "/mnt/disk1/app", "/mnt/disk1/app2", "/mnt/disk1"}, {"/mnt"}},
		{{"/z/1", "/b/1", "/b/2", "/c/1", "/c/2", "/a/1", "/a/2"}, {"/c"}},
	}
	for i := 0; i < 15; i++ {
		roots[3][0] = append(roots[3][0], "/many/app"+string(rune('a'+i)))
	}
	var py struct {
		Norm, Pathlib, Parent, Dirname []string
		Allowed                        [][2]any
		Covers                         []bool
		Roots                          []string
	}
	pyref.Run(t, pyPaths, map[string]any{"paths": paths, "covers": coversIn, "roots": roots}, &py)
	for i, p := range paths {
		if g := NormalizeHostPath(p); g != py.Norm[i] {
			t.Errorf("normalize %q: go %q py %q", p, g, py.Norm[i])
		}
		ok, msg := PathAllowed(p)
		if ok != py.Allowed[i][0] || msg != py.Allowed[i][1] {
			t.Errorf("allowed %q: go %v %q py %v", p, ok, msg, py.Allowed[i])
		}
		if p != "" {
			if g := PathlibStr(p); g != py.Pathlib[i] {
				t.Errorf("pathlib %q: go %q py %q", p, g, py.Pathlib[i])
			}
			if g := pathlibParent(p); g != py.Parent[i] {
				t.Errorf("parent %q: go %q py %q", p, g, py.Parent[i])
			}
		}
		if g := dirname(p); g != py.Dirname[i] {
			t.Errorf("dirname %q: go %q py %q", p, g, py.Dirname[i])
		}
	}
	for i, c := range coversIn {
		if g := covers(c[0], c[1]); g != py.Covers[i] {
			t.Errorf("covers %v: go %v py %v", c, g, py.Covers[i])
		}
	}
	for i, r := range roots {
		g, _ := jsonx.Dumps(anyList(suggestRoots(r[0], r[1])), jsonx.Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "})
		want := py.Roots[i]
		if g != want {
			t.Errorf("roots %d:\ngo %s\npy %s", i, g, want)
		}
	}
}

const pyHost = `
import io, contextlib, subprocess
from app.core import data_setup as d
inp = json.load(sys.stdin)
out = {}
for k, script, args in (("scan", d._SCAN_SCRIPT, ["6"]), ("scan2", d._SCAN_SCRIPT, ["1"]), ("check", d._CHECK_SCRIPT, ["/srv"]),
                        ("check2", d._CHECK_SCRIPT, ["/nope"])):
    src = script.replace('"/host"', json.dumps(inp["root"]))
    r = subprocess.run([sys.executable, "-c", src, *args], capture_output=True, text=True)
    out[k] = r.stdout.strip().splitlines()[-1]
print(json.dumps(out))
`

func TestHostScriptsMatchPython(t *testing.T) {
	root := t.TempDir()
	mk := func(p, data string) {
		full := filepath.Join(root, p)
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		if data != "-" {
			_ = os.WriteFile(full, []byte(data), 0o644)
		}
	}
	for _, p := range []string{"srv/web/docker-compose.yml", "srv/db/compose.yaml", "srv/docker-compose.yml", "srv/x/readme",
		"srv/deep/a/b/c/d/e/f/compose.yml", "srv/deep/a/b/compose.yml", "proc/compose.yml", "etc/x/compose.yml", "home/u/node_modules/compose.yml",
		"var/lib/docker/v/compose.yml", "var/lib/other/compose.yml", "srv/Media/compose.yml", "srv/üñí/compose.yml", "compose.yml",
		"srv/zz/compose.yml", "srv/aa/compose.yml", "srv/compose.yml"} {
		mk(p, "services: {}\n")
	}
	_ = os.Mkdir(filepath.Join(root, "srv/dir-named"), 0o755)
	_ = os.Mkdir(filepath.Join(root, "srv/dir-named/docker-compose.yaml"), 0o755) // thư mục mang tên file compose
	_ = os.Symlink(filepath.Join(root, "srv/web"), filepath.Join(root, "srv/link"))
	_ = os.Symlink(filepath.Join(root, "srv/web/docker-compose.yml"), filepath.Join(root, "srv/compose.yaml"))
	var py map[string]string
	pyref.Run(t, pyHost, map[string]any{"root": root}, &py)
	dump := func(v any) string {
		s, _ := jsonx.Dumps(v, jsonx.Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "})
		return s
	}
	var pyScan, goScan []any
	_ = jsonUnmarshal(py["scan"], &pyScan)
	_ = jsonUnmarshal(dump(strAny(ScanHost(root, 6))), &goScan)
	if !sameSet(pyScan, goScan) {
		t.Errorf("scan:\ngo %v\npy %v", goScan, pyScan)
	}
	var pyScan2, goScan2 []any
	_ = jsonUnmarshal(py["scan2"], &pyScan2)
	_ = jsonUnmarshal(dump(strAny(ScanHost(root, 1))), &goScan2)
	if !sameSet(pyScan2, goScan2) {
		t.Errorf("scan depth 1:\ngo %v\npy %v", goScan2, pyScan2)
	}
	if g := dump(CheckHost(root, "/srv")); g != py["check"] {
		t.Errorf("check:\ngo %s\npy %s", g, py["check"])
	}
	if g := dump(CheckHost(root, "/nope")); g != py["check2"] {
		t.Errorf("check missing:\ngo %s\npy %s", g, py["check2"])
	}
}

func strAny(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

// thứ tự quét = thứ tự thư mục của hệ thống tệp (cùng là getdents ở cả 2 bản) — so như tập hợp cho chắc.
func sameSet(a, b []any) bool {
	m := map[any]int{}
	for _, x := range a {
		m[x]++
	}
	for _, x := range b {
		m[x]--
	}
	for _, v := range m {
		if v != 0 {
			return false
		}
	}
	return len(a) == len(b) && !reflect.DeepEqual(a, nil)
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }
