package backup

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, p string, b []byte, mode os.FileMode) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(p), 0o755))
	must(t, os.WriteFile(p, b, mode))
}

// buildTree: thư mục app mẫu ~500 file đủ kiểu (cấu hình, database + -wal, log, media, symlink, file lớn, chữ lạ…).
func buildTree(t *testing.T, top string) {
	r := rand.New(rand.NewSource(7))
	big := make([]byte, 1100*1024)
	for i := range big {
		big[i] = 'a'
	}
	fixed := map[string][]byte{
		"config/a.json": []byte(`{"a": 1}`), "config/b.yaml": []byte("x: 1\n"), "config/C.YML": []byte("y: 2"),
		"config/d.conf": []byte("k=v"), "config/.env": []byte("A=1"), "config/notes.txt": []byte("hello"),
		"config/data.txt": []byte("  \n{\"j\": 1}"), "config/list.dat": []byte("[1,2]"), "config/settings": []byte("plain text"),
		"config/bin": []byte("ab\x00cd"), "config/.hidden": []byte("h"), "config/empty": {}, "config/name.": []byte("dot"),
		"config/x.db": []byte("SQLite format 3"), "config/x.db-wal": []byte("w"), "config/x.db-shm": []byte("s"),
		"config/x.db-journal": []byte("j"), "config/foo.sqlite3-wal": []byte("w"), "config/y.log": []byte("{}"),
		"config/z.log.1": []byte("{}"), "config/z.jsonl": []byte("{}"), "config/a.tar.gz": []byte("{}"), "config/b.bak": []byte("{}"),
		"config/logs/app.json": []byte("{}"), "config/LOG/x.conf": []byte("{}"), "config/câu hình.json": []byte("{}"),
		"config/UPPER.JSON": []byte("{}"), "config/bad-utf8": []byte("\xff\xfe abc"), "config/sub/deep/k.key": []byte("KEY"),
		"config/media/m.json": []byte("{}"), "config/cache/c.json": []byte("{}"), "config/Backups/b.json": []byte("{}"),
		"config/big-noext": big, "config/big.json": append([]byte("{"), big...), "config/ok.pem": []byte("PEM"),
		"config/u8long": append([]byte(strings.Repeat("é", 2047)), 'x', 'y'), "config/u8long.dat": append([]byte(strings.Repeat("é", 2047)+"{"), 'x', 'y'),
		"data/files/f.json": []byte("{}"), "data/app.ini": []byte("[s]"), "top.json": []byte("{}"), "media2/v.mkv": []byte("v"),
		"single.conf": []byte("s"), "other/x.toml": []byte("t=1"), "config/pics/a.png": []byte("png"),
		"config/pics/deeper/b.png": []byte("png"),
	}
	for k, v := range fixed {
		write(t, filepath.Join(top, k), v, 0o640)
	}
	exts := []string{".json", ".yml", ".txt", "", ".log", ".db", ".dat", ".xml", ".png", ".key"}
	for i := 0; i < 460; i++ {
		dir := []string{"config/gen", "config/gen/a", "config/gen/b/c", "data/gen", "config/logs"}[r.Intn(5)]
		name := fmt.Sprintf("f%03d%s", i, exts[r.Intn(len(exts))])
		body := []byte(fmt.Sprintf("{\"i\": %d}", i))
		if r.Intn(4) == 0 {
			body = []byte(fmt.Sprintf("text %d", i))
		}
		write(t, filepath.Join(top, dir, name), body, os.FileMode(0o600|r.Intn(0o77)))
	}
	must(t, os.Symlink("a.json", filepath.Join(top, "config/link.json")))
	must(t, os.Symlink("sub", filepath.Join(top, "config/linkdir")))
	must(t, os.Symlink("missing", filepath.Join(top, "config/broken")))
	must(t, os.Link(filepath.Join(top, "config/a.json"), filepath.Join(top, "config/hard.json")))
	must(t, os.Symlink(filepath.Join(top, "config"), filepath.Join(top, "cfglink")))
	old := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)
	must(t, filepath.Walk(top, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode()&os.ModeSymlink == 0 {
			_ = os.Chtimes(p, old, old)
		}
		return nil
	}))
}

func mounts(top, outside string) []Mount {
	return []Mount{
		{"bind", top + "/config", "/config"}, {"bind", top + "/data", "/data"}, {"bind", top + "/media2", "/media"},
		{"bind", top + "/config/sub", "/sub"}, {"volume", top + "/other", "/other"}, {"bind", outside, "/ext"},
		{"bind", top + "/single.conf", "/etc/single.conf"}, {"bind", top + "/cfglink", "/cfglink"}, {"bind", "", "/x"},
		{"bind", top + "/nope", "/nope"},
	}
}

func mountJSON(ms []Mount) []map[string]string {
	var out []map[string]string
	for _, m := range ms {
		out = append(out, map[string]string{"Type": m.Type, "Source": m.Source, "Destination": m.Destination})
	}
	return out
}

const pySetup = `
from pathlib import Path
import app.core.app_backup as ab
inp = json.load(sys.stdin)
ab.APPDATA_DIR = Path(inp["appdata"]); ab.DATA_DIR = Path(inp["data"]); ab.BACKUP_ROOT = ab.DATA_DIR / "app-backups"
`

func TestScanMatchesPython(t *testing.T) {
	base := t.TempDir()
	top := filepath.Join(base, "AppData", "myapp")
	buildTree(t, top)
	ms := mounts(top, base)
	var py struct {
		Roots, SkippedMounts, Skipped []string
		Walk                          [][]any
		Logs                          []bool
	}
	rels := []string{"a.log", "x/logs/y.json", "Logs/z", "a.LOG.3.gz", "a.ndjson", "log", "x/log", "app.log.gz.1", "c/LOG/d"}
	pyref.Run(t, pySetup+`
roots, sm = ab.plan_backup_roots(Path(inp["top"]), inp["mounts"])
sk = []
walk = [[rel, d] for _p, rel, d in ab._walk_wanted(Path(inp["top"]), roots, 1024 * 1024, sk)]
print(json.dumps({"Roots": roots, "SkippedMounts": sm, "Skipped": sk, "Walk": walk, "Logs": [ab._is_log(r) for r in inp["rels"]]}))
`, map[string]any{"appdata": base, "data": base, "top": top, "mounts": mountJSON(ms), "rels": rels}, &py)
	roots, sm := PlanRoots(top, ms)
	if !reflect.DeepEqual(roots, py.Roots) || !reflect.DeepEqual(nz(sm), nz(py.SkippedMounts)) {
		t.Fatalf("roots go %v %v\npy %v %v", roots, sm, py.Roots, py.SkippedMounts)
	}
	var sk []string
	walk := walkWanted(top, roots, 1024*1024, &sk)
	var gw [][]any
	for _, e := range walk {
		gw = append(gw, []any{e.Rel, e.Dir})
	}
	if fmt.Sprint(gw) != fmt.Sprint(py.Walk) {
		t.Errorf("walk differs:\ngo %v\npy %v", gw, py.Walk)
	}
	if !reflect.DeepEqual(nz(sk), nz(py.Skipped)) {
		t.Errorf("skipped go %v\npy %v", sk, py.Skipped)
	}
	if len(gw) < 300 {
		t.Errorf("tree too small: %d", len(gw))
	}
	for i, r := range rels {
		if IsLog(r) != py.Logs[i] {
			t.Errorf("is_log(%q) go %v py %v", r, IsLog(r), py.Logs[i])
		}
	}
}

func nz(x []string) []string {
	if x == nil {
		return []string{}
	}
	return x
}

func TestSplitRefRealpathSuffix(t *testing.T) {
	base := t.TempDir()
	must(t, os.MkdirAll(base+"/a/b", 0o755))
	must(t, os.Symlink(base+"/a/b", base+"/l1"))
	must(t, os.Symlink("../x/../a", base+"/a/b/up"))
	must(t, os.Symlink("loop2", base+"/loop1"))
	must(t, os.Symlink("loop1", base+"/loop2"))
	must(t, os.Symlink("/", base+"/root"))
	refs := []string{"", "nginx", "nginx:1.2", "reg:5000/a/b", "reg:5000/a/b:t", "a@sha256:x", "a/b:c:d"}
	paths := []string{base + "/l1/up/b", base + "/l1/../b", base + "/loop1/x", base + "/root/tmp", base + "/a/./b//c/..",
		base + "/nope/../a", "/", "//x"}
	names := []string{"a.json", ".env", "a.", "a.b.c", "noext", ".", "..", ".a.b", "a..", "x.Y"}
	var py struct {
		Refs  [][]string
		Paths []string
		Suf   []string
	}
	pyref.Run(t, pySetup+`
import os
print(json.dumps({"Refs": [list(ab._split_ref(r)) for r in inp["refs"]], "Paths": [os.path.realpath(p) for p in inp["paths"]],
                  "Suf": [Path("x/" + n).suffix for n in inp["names"]]}))
`, map[string]any{"appdata": base, "data": base, "refs": refs, "paths": paths, "names": names}, &py)
	for i, r := range refs {
		a, b := splitRef(r)
		if a != py.Refs[i][0] || b != py.Refs[i][1] {
			t.Errorf("split_ref(%q) go %q %q py %v", r, a, b, py.Refs[i])
		}
	}
	for i, p := range paths {
		if g := pyx.Realpath(p); g != py.Paths[i] {
			t.Errorf("realpath(%q) go %q py %q", p, g, py.Paths[i])
		}
	}
	for i, n := range names {
		if g := pyx.Suffix(n); g != py.Suf[i] && !(n == "." || n == "..") {
			t.Errorf("suffix(%q) go %q py %q", n, g, py.Suf[i])
		}
	}
}

// tarListing: (tên, kiểu, quyền, cỡ, link) của mọi mục, đã sắp xếp.
func tarListing(t *testing.T, path string) []string {
	ms, err := readMembers(path)
	must(t, err)
	var out []string
	for _, m := range ms {
		out = append(out, fmt.Sprintf("%s|%c|%o|%d|%s|%d", m.name, m.h.Typeflag, m.h.Mode&0o7777, m.h.Size, m.h.Linkname, m.h.ModTime.Unix()))
	}
	sort.Strings(out)
	return out
}

func copyTree(t *testing.T, src, dst string) {
	out, err := exec.Command("cp", "-a", src, dst).CombinedOutput()
	if err != nil {
		t.Fatalf("cp: %v %s", err, out)
	}
}

func TestCreateMatchesPython(t *testing.T) {
	for _, tc := range []struct {
		name         string
		maxMB, fmax  int
		src          string // "" = thư mục app, "none" = không có, "out" = ngoài AppData, "data" = dữ liệu AppManager
		run, compose bool
	}{{"normal", 100, 1, "", false, true}, {"toolarge", 1, 50, "", false, true}, {"none", 100, 50, "none", true, false},
		{"outside", 100, 50, "out", false, true}, {"own", 100, 50, "data", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			appdata := filepath.Join(base, "AppData")
			top := filepath.Join(appdata, "myapp")
			buildTree(t, top)
			src := top
			switch tc.src {
			case "none":
				src = ""
			case "out":
				src = base
			case "data":
				src = filepath.Join(appdata, "amp")
				must(t, os.MkdirAll(src+"/data", 0o755))
			}
			dataDir := filepath.Join(base, "py-data")
			if tc.src == "data" {
				dataDir = filepath.Join(src, "data")
			}
			compose := "services:\n  web:\n    image: x\n"
			var ct any
			if tc.compose {
				ct = compose
			}
			var rs any
			if tc.run {
				rs = map[string]any{"attrs": map[string]any{"Name": "/myapp"}}
			}
			in := map[string]any{"appdata": appdata, "data": dataDir, "src": src, "mounts": mountJSON(mounts(top, base)),
				"max": tc.maxMB, "fmax": tc.fmax, "ct": ct, "rs": rs}
			var py struct {
				Res  map[string]any
				Meta map[string]any
			}
			pyref.Run(t, pySetup+`
res = ab.create_backup("myapp", inp["src"], "1.2.3", inp["max"], 3, mounts=inp["mounts"], file_max_mb=inp["fmax"],
    image_id="sha256:abc", image_ref="nginx:1", image_digest="sha256:d", compose_path="/x/docker-compose.yml",
    service="web", compose_text=inp["ct"], run_snapshot=inp["rs"])
meta = json.loads((ab.BACKUP_ROOT / "myapp" / (res["file"] + ".json")).read_text())
print(json.dumps({"Res": res, "Meta": meta}))
`, in, &py)
			goData := filepath.Join(base, "go-data")
			if tc.src == "data" {
				goData = dataDir
				must(t, os.RemoveAll(filepath.Join(goData, "app-backups")))
			}
			s := New(goData, appdata, nil)
			var ctp *string
			if tc.compose {
				ctp = &compose
			}
			var rsg any
			if tc.run {
				rsg = jsonx.Ordered{{Key: "attrs", Val: jsonx.Ordered{{Key: "Name", Val: "/myapp"}}}}
			}
			res := s.Create(CreateOptions{Container: "myapp", SourceDir: src, Version: "1.2.3", MaxMB: tc.maxMB, Keep: 3,
				Mounts: mounts(top, base), FileMaxMB: tc.fmax, ImageID: "sha256:abc", ImageRef: "nginx:1",
				ImageDigest: "sha256:d", ComposePath: "/x/docker-compose.yml", Service: "web", ComposeText: ctp, RunSnapshot: rsg})
			gres := toMap(t, res)
			file, _ := gres["file"].(string)
			gmeta := map[string]any{}
			b, err := os.ReadFile(filepath.Join(goData, "app-backups/myapp", file+".json"))
			must(t, err)
			v, err := jsonx.Loads(b)
			must(t, err)
			gmeta = toMap(t, v)
			for _, m := range []map[string]any{gmeta, py.Meta} {
				delete(m, "created")
			}
			for _, m := range []map[string]any{gres, py.Res} {
				delete(m, "size")
				m["message"] = strings.Replace(fmt.Sprint(m["message"]), fmt.Sprint(m["file"]), "F", 1)
				delete(m, "file")
			}
			if fmt.Sprint(gmeta) != fmt.Sprint(py.Meta) {
				t.Errorf("meta\ngo %v\npy %v", gmeta, py.Meta)
			}
			if fmt.Sprint(gres) != fmt.Sprint(py.Res) {
				t.Errorf("result\ngo %v\npy %v", gres, py.Res)
			}
			pyFile := filepath.Join(dataDir, "app-backups/myapp", file)
			if matches, _ := filepath.Glob(filepath.Join(dataDir, "app-backups/myapp/*.tar.gz")); len(matches) == 1 {
				pyFile = matches[0]
			}
			gl, pl := tarListing(t, filepath.Join(goData, "app-backups/myapp", file)), tarListing(t, pyFile)
			if !reflect.DeepEqual(gl, pl) {
				t.Errorf("archive members differ\ngo %v\npy %v", gl, pl)
			}
		})
	}
}

func toMap(t *testing.T, v any) map[string]any {
	js, err := jsonx.Dumps(v, jsonx.Options{ItemSep: ", ", KeySep: ": "})
	must(t, err)
	var out map[string]any
	must(t, jsonUnmarshal([]byte(js), &out))
	return out
}

// snapshotTree: (đường dẫn, kiểu, quyền, cỡ, sha, link, mtime) mọi mục dưới root.
func snapshotTree(t *testing.T, root string) []string {
	var out []string
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		line := fmt.Sprintf("%s|%v", rel, fi.Mode())
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			l, _ := os.Readlink(p)
			line += "|" + l
		case fi.Mode().IsRegular():
			b, _ := os.ReadFile(p)
			h := sha256.Sum256(b)
			line += fmt.Sprintf("|%d|%s|%d", len(b), hex.EncodeToString(h[:8]), fi.ModTime().Unix())
		}
		out = append(out, line)
		return nil
	})
	return out
}

// TestRestoreSelectedCross: bản sao lưu do Python tạo → Go khôi phục, và Go tạo → Python khôi phục: cây thư mục sau
// khôi phục (cả <dir>.pre-restore) giống hệt khi chính Python khôi phục bản đó.
func TestRestoreSelectedCross(t *testing.T) {
	base := t.TempDir()
	appdata := filepath.Join(base, "AppData")
	top := filepath.Join(appdata, "myapp")
	buildTree(t, top)
	ms := mountJSON(mounts(top, base))
	in := map[string]any{"appdata": appdata, "data": filepath.Join(base, "py-data"), "src": top, "mounts": ms}
	var py struct{ File string }
	pyref.Run(t, pySetup+`
res = ab.create_backup("myapp", inp["src"], "1", 100, 3, mounts=inp["mounts"], file_max_mb=1)
print(json.dumps({"File": res["file"]}))
`, in, &py)
	pyArchive := filepath.Join(base, "py-data/app-backups/myapp", py.File)
	s := New(filepath.Join(base, "go-data"), appdata, nil)
	gres := s.Create(CreateOptions{Container: "myapp", SourceDir: top, Version: "1", MaxMB: 100, Keep: 3, Mounts: mounts(top, base), FileMaxMB: 1})
	gf, _ := gres.Get("file")
	goArchive := filepath.Join(base, "go-data/app-backups/myapp", gf.(string))
	// Sau khi sao lưu: app sửa / thêm / xoá file, log mới hơn
	mutate := func(root string) {
		write(t, root+"/config/a.json", []byte(`{"a": 2, "changed": true}`), 0o644)
		write(t, root+"/config/new.json", []byte(`{}`), 0o644)
		write(t, root+"/config/logs/app.json", []byte(`{"newer": 1}`), 0o644)
		write(t, root+"/config/y.log", []byte("new log"), 0o644)
		must(t, os.Remove(root+"/config/b.yaml"))
		must(t, os.Remove(root+"/config/link.json"))
		must(t, os.Symlink("d.conf", root+"/config/link.json"))
		write(t, root+"/config/media/new.json", []byte(`{}`), 0o644)
	}
	for ai, archive := range []string{pyArchive, goArchive} {
		meta := filepath.Join(filepath.Dir(archive), filepath.Base(archive)+".json")
		var trees [2][]string
		for i, impl := range []string{"python", "go"} {
			work := filepath.Join(base, fmt.Sprintf("w-%s-%d", impl, ai))
			must(t, os.MkdirAll(work, 0o755))
			copyTree(t, top, work+"/myapp")
			dest := work + "/myapp"
			mutate(dest)
			if impl == "python" {
				var out struct{ OK bool }
				pyref.Run(t, pySetup+`
f = Path(inp["f"]); meta = json.loads(Path(inp["meta"]).read_text())
ab._restore_selected(f, Path(inp["dest"]), Path(inp["dest"] + ".pre-restore"), meta)
print(json.dumps({"OK": True}))
`, map[string]any{"appdata": appdata, "data": base, "f": archive, "meta": meta, "dest": dest}, &out)
			} else {
				b, err := os.ReadFile(meta)
				must(t, err)
				v, err := jsonx.Loads(b)
				must(t, err)
				must(t, restoreSelected(archive, dest, dest+".pre-restore", v.(jsonx.Ordered)))
			}
			trees[i] = append(snapshotTree(t, dest), snapshotTree(t, dest+".pre-restore")...)
		}
		if !reflect.DeepEqual(trees[0], trees[1]) {
			diff(t, filepath.Base(archive), trees[0], trees[1])
		}
	}
}

func diff(t *testing.T, label string, a, b []string) {
	t.Helper()
	am, bm := map[string]bool{}, map[string]bool{}
	for _, x := range a {
		am[x] = true
	}
	for _, x := range b {
		bm[x] = true
	}
	n := 0
	for _, x := range a {
		if !bm[x] && n < 20 {
			t.Errorf("%s: only python: %s", label, x)
			n++
		}
	}
	for _, x := range b {
		if !am[x] && n < 40 {
			t.Errorf("%s: only go: %s", label, x)
			n++
		}
	}
}

func TestSafeMembers(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string, hs ...*tar.Header) string {
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		must(t, err)
		gz := gzipWriter(f)
		tw := tar.NewWriter(gz)
		for _, h := range hs {
			must(t, tw.WriteHeader(h))
		}
		must(t, tw.Close())
		must(t, gz.Close())
		must(t, f.Close())
		return p
	}
	root := filepath.Join(dir, "root")
	must(t, os.MkdirAll(root, 0o755))
	cases := map[string]string{
		mk("rel", &tar.Header{Name: "a/b", Typeflag: tar.TypeSymlink, Linkname: "c"}):                           "",
		mk("absin", &tar.Header{Name: "s", Typeflag: tar.TypeSymlink, Linkname: filepath.Join(root, "inside")}): "",
		mk("ok", &tar.Header{Name: "a/b", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}):                  "Unsafe link in backup: a/b",
		mk("out", &tar.Header{Name: "a/b", Typeflag: tar.TypeSymlink, Linkname: "../../x"}):                     "Unsafe link in backup: a/b",
		mk("abs", &tar.Header{Name: "/etc/x", Typeflag: tar.TypeReg}):                                           "Unsafe path in backup: /etc/x",
		mk("up", &tar.Header{Name: "../x", Typeflag: tar.TypeReg}):                                              "Unsafe path in backup: ../x",
		mk("hli", &tar.Header{Name: "h", Typeflag: tar.TypeLink, Linkname: "a/b"}):                              "",
		mk("hl", &tar.Header{Name: "h", Typeflag: tar.TypeLink, Linkname: "/etc/passwd"}):                       "Unsafe link in backup: h",
		mk("hl2", &tar.Header{Name: "h", Typeflag: tar.TypeLink, Linkname: "../../etc/x"}):                      "Unsafe link in backup: h",
		mk("sym", &tar.Header{Name: "../s", Typeflag: tar.TypeSymlink, Linkname: "x"}):                          "Unsafe path in backup: ../s",
	}
	for p, want := range cases {
		_, err := safeMembers(p, root)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%s: got %q want %q", filepath.Base(p), got, want)
		}
	}
}

// TestRunSnapshotUsesHook: bản sao lưu của container docker run (run_snapshot, không có compose) → _restore_run_version.
func TestRunSnapshotUsesHook(t *testing.T) {
	s := New(t.TempDir(), t.TempDir(), nil)
	meta := jsonx.Ordered{{Key: "run_snapshot", Val: jsonx.Ordered{{Key: "attrs", Val: jsonx.Ordered{}}}}, {Key: "compose_path", Val: ""}}
	var log []string
	if _, _, err := s.restoreVersion(t.Context(), meta, "app", "", &log); err == nil {
		t.Fatal("no hook: want error")
	}
	called := ""
	s.RunRestore = func(_ context.Context, m jsonx.Ordered, cur string, log *[]string) (bool, string, error) {
		called = cur
		return true, "Image 1 and container settings restored.", nil
	}
	ok, msg, err := s.restoreVersion(t.Context(), meta, "app", "sha256:cur", &log)
	if !ok || err != nil || called != "sha256:cur" || msg != "Image 1 and container settings restored." {
		t.Fatalf("hook not used: %v %q %v %q", ok, msg, err, called)
	}
	// có compose_path → không dùng nhánh docker run
	called = ""
	meta = append(meta[:1], jsonx.KV{Key: "compose_path", Val: "/nope/docker-compose.yml"})
	if _, _, err := s.restoreVersion(t.Context(), meta, "app", "x", &log); err != nil || called != "" {
		t.Fatalf("compose path set: hook must not run (%v %q)", err, called)
	}
}

// Khôi phục app nhiều file: đúng bộ file hiện tại hoặc từ chối, không bao giờ chạy một file (FIX-61).
func TestRestoreVersionUsesCurrentComposeFiles(t *testing.T) {
	d := t.TempDir()
	bin := filepath.Join(d, "bin")
	must(t, os.MkdirAll(bin, 0o755))
	must(t, os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\necho \"$@\" > "+d+"/ran\n"), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	base, over, old := filepath.Join(d, "a.yml"), filepath.Join(d, "b.yml"), filepath.Join(d, "old.yml")
	for _, c := range []struct {
		name, path string
		saved, now []string
		lookup     error
		want       string // trong thông báo / lỗi; "" = được khôi phục
	}{
		{"backup elsewhere, now several", old, nil, []string{base, over}, nil, "now runs from " + base},
		{"backup of one of the current files", base, nil, []string{base, over}, nil, ""},
		{"backup of several, now one elsewhere", old, []string{old, over}, []string{base}, nil, "now runs from " + base},
		{"a file is missing", base, []string{base, over}, nil, nil, "cannot all be used"},
		{"Docker does not answer", base, nil, nil, errors.New("daemon is restarting"), "daemon is restarting"},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, f := range []string{base, over, old} {
				must(t, os.WriteFile(f, []byte("now"), 0o644))
			}
			_ = os.Remove(d + "/ran")
			s := New(d, d, nil)
			s.Lookup = func(context.Context, string) (string, string, bool, error) {
				if len(c.now) == 0 {
					return "", "compose", true, c.lookup
				}
				return c.now[0], "compose", true, nil
			}
			s.ComposeFiles = func(string) []string {
				if len(c.now) < 2 {
					return nil
				}
				return c.now
			}
			s.ComposeCmd = func(string, string) ([]string, error) {
				cmd := []string{"docker", "compose"}
				for _, f := range c.now {
					cmd = append(cmd, "-f", f)
				}
				return cmd, nil
			}
			var saved []any
			for _, f := range c.saved {
				saved = append(saved, f)
			}
			var log []string
			done, msg, err := s.restoreVersion(t.Context(), jsonx.Ordered{{Key: "compose_path", Val: c.path}, {Key: "service", Val: "web"},
				{Key: "compose_text", Val: "backup"}, {Key: "compose_files", Val: saved}}, "web", "", &log)
			if err != nil {
				msg = err.Error()
			}
			ran, _ := os.ReadFile(d + "/ran")
			text, _ := os.ReadFile(c.path)
			if c.want == "" {
				if !done || string(text) != "backup" || !strings.Contains(string(ran), "-f "+base+" -f "+over+" up") || !strings.Contains(strings.Join(log, "\n"), "using the current ones") {
					t.Fatal(msg, string(ran), log)
				}
			} else if done || string(text) != "now" || len(ran) != 0 || !strings.Contains(msg, c.want) {
				t.Fatal(done, msg, string(text), string(ran))
			}
		})
	}
}
