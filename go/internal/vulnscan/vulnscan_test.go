package vulnscan

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

const pyVuln = `
import time
from app.core import database, vulnscan as V
database.init_db()
inp = json.load(sys.stdin)
out = {}
c, f, items = V.parse_report(inp["report"], limit=0)
out["parse"] = json.dumps([c, f, items, V.all_keys(items)])
out["parse3"] = json.dumps(V.parse_report(inp["report"], limit=3))
V._save("web", "nginx:1", "sha256:aaa", 1.26, c, f, items[:3], allkeys=V.all_keys(items))
V._save("old", "img:2", "sha256:bbb", 0.04, {"HIGH": 1}, {"HIGH": 0}, inp["legacy"])
V._save("bad", "img:3", "sha256:ccc", 2.25, {}, {}, [], "boom")
def res(w):
    r = V.results(w)
    for v in r.values():
        v.pop("scanned_at"); v.pop("ack_at")
    return json.dumps(r)
out["r0"] = res(True)
V.accept("web", "boss")
V.accept("old", "minh")
out["r1"] = res(True)
out["keys"] = json.dumps([V._keys("web", ["CRITICAL", "HIGH"], True), V._keys("web", ["LOW", "UNKNOWN", "MEDIUM"], False), V._keys("bad", ["HIGH"], False)])
V.unaccept("old")
out["r2"] = res(False)
out["ack"] = database.get_setting("vuln_ack", "")
sets = []
for raw in inp["settings_raw"]:
    database.set_setting("vuln_settings", raw)
    sets.append(V.settings())
out["settings"] = json.dumps(sets)
saves = []
database.set_setting("vuln_settings", "")
for p in inp["patches"]:
    try:
        saves.append([V.save_settings(p), database.get_setting("vuln_settings", "")])
    except ValueError as e:
        saves.append(str(e))
out["saves"] = json.dumps(saves)
print(json.dumps(out))
`

var tsRe = regexp.MustCompile(`"at": [0-9]+`)

func strip(t *testing.T, o jsonx.Ordered) string {
	for _, kv := range o {
		d := kv.Val.(jsonx.Ordered)
		d2 := jsonx.Ordered{}
		for _, x := range d {
			if x.Key != "scanned_at" && x.Key != "ack_at" {
				d2 = append(d2, x)
			}
		}
		o = o.Set(kv.Key, d2)
	}
	return dumps(o)
}

func TestVulnMatchesPython(t *testing.T) {
	report := map[string]any{"Results": []any{
		map[string]any{"Target": "nginx (debian 12)", "Vulnerabilities": []any{
			map[string]any{"VulnerabilityID": "CVE-2024-2", "PkgName": "libc", "InstalledVersion": "1", "FixedVersion": "2", "Severity": "HIGH", "Title": "t é", "PrimaryURL": "https://x"},
			map[string]any{"VulnerabilityID": "CVE-2024-1", "PkgName": "libc", "InstalledVersion": "1", "Severity": "HIGH"},
			map[string]any{"VulnerabilityID": "CVE-2024-2", "PkgName": "libc", "InstalledVersion": "1", "FixedVersion": "2", "Severity": "HIGH"},
			map[string]any{"VulnerabilityID": "CVE-2023-9", "PkgName": "zlib", "InstalledVersion": "3", "FixedVersion": "", "Severity": "CRITICAL"},
			map[string]any{"VulnerabilityID": "CVE-2022-7", "PkgName": "openssl", "InstalledVersion": "3", "FixedVersion": "3.1", "Severity": "weird"},
			map[string]any{"VulnerabilityID": "GHSA-1", "PkgName": "lodash", "InstalledVersion": "4", "FixedVersion": "4.1", "Severity": "LOW", "Title": string(make([]byte, 0)) + "x"},
		}},
		map[string]any{"Target": "app/package-lock.json", "Vulnerabilities": nil},
		map[string]any{"Target": "usr/bin/x", "Vulnerabilities": []any{
			map[string]any{"VulnerabilityID": "CVE-2021-5", "PkgName": "stdlib", "InstalledVersion": "1.20", "FixedVersion": "1.21", "Severity": "MEDIUM"},
			map[string]any{"VulnerabilityID": "CVE-2024-1", "PkgName": "libc", "InstalledVersion": "2", "Severity": "HIGH"},
		}},
	}}
	legacy := []any{map[string]any{"id": "CVE-1", "pkg": "a", "installed": "1", "fixed": "", "severity": "HIGH", "title": "", "url": "", "target": ""}}
	settingsRaw := []string{"", "{}", `{"enabled": true, "extra": 1, "severities": ["LOW", "BAD"]}`, `{"severities": []}`, `{"severities": "HIGH"}`,
		`[1]`, `{"time": "05:00", "weekday": 2, "schedule": "weekly"}`, `not json`}
	patches := []map[string]any{{"enabled": true}, {"schedule": "hourly", "time": "25:00"}, {"schedule": "weekly", "time": "23:59", "weekday": 9},
		{"weekday": -4, "after_update": false, "fixable_only": true, "card_badge": false}, {"severities": []any{"BAD"}},
		{"severities": []any{"MEDIUM", "LOW", "MEDIUM"}}, {"time": "7:00"}}
	var py map[string]string
	pyref.Run(t, pyVuln, map[string]any{"report": report, "legacy": legacy, "settings_raw": settingsRaw, "patches": patches}, &py)

	d, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	s := New(d, nil, t.TempDir())
	s.Now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	raw, _ := json.Marshal(report)
	rv, _ := jsonx.Loads(raw)
	c, f, items := ParseReport(rv.(jsonx.Ordered), 0)
	itemsAny := make([]any, len(items))
	for i, x := range items {
		itemsAny[i] = x
	}
	if g := dumps([]any{c, f, itemsAny, AllKeys(items)}); g != py["parse"] {
		t.Errorf("parse_report:\n go %s\n py %s", g, py["parse"])
	}
	c3, f3, i3 := ParseReport(rv.(jsonx.Ordered), 3)
	i3a := make([]any, len(i3))
	for i, x := range i3 {
		i3a[i] = x
	}
	if g := dumps([]any{c3, f3, i3a}); g != py["parse3"] {
		t.Errorf("parse_report limit 3:\n go %s\n py %s", g, py["parse3"])
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	lraw, _ := json.Marshal(legacy)
	lv, _ := jsonx.Loads(lraw)
	must(s.save("web", "nginx:1", "sha256:aaa", 1.26, c, f, itemsAny[:3], "", AllKeys(items)))
	must(s.save("old", "img:2", "sha256:bbb", 0.04, jsonx.Ordered{{Key: "HIGH", Val: 1}}, jsonx.Ordered{{Key: "HIGH", Val: 0}}, lv.([]any), "", nil))
	must(s.save("bad", "img:3", "sha256:ccc", 2.25, nil, nil, []any{}, "boom", nil))
	res := func(w bool) string {
		r, err := s.Results(w)
		must(err)
		return strip(t, r)
	}
	if g := res(true); g != py["r0"] {
		t.Errorf("results:\n go %s\n py %s", g, py["r0"])
	}
	_, err = s.Accept("web", "boss")
	must(err)
	_, err = s.Accept("old", "minh")
	must(err)
	if g := res(true); g != py["r1"] {
		t.Errorf("results after accept:\n go %s\n py %s", g, py["r1"])
	}
	var ks []any
	for _, a := range [][]any{{[]any{"CRITICAL", "HIGH"}, true, "web"}, {[]any{"LOW", "UNKNOWN", "MEDIUM"}, false, "web"}, {[]any{"HIGH"}, false, "bad"}} {
		k, err := s.keys(a[2].(string), a[0].([]any), a[1].(bool))
		must(err)
		o := jsonx.Ordered{}
		for kk, v := range k {
			o = append(o, jsonx.KV{Key: kk, Val: v})
		}
		ks = append(ks, sortedObj(o))
	}
	var pk []map[string]string
	_ = json.Unmarshal([]byte(py["keys"]), &pk)
	if g, _ := json.Marshal(ks); string(g) != mustJSON(pk) {
		t.Errorf("_keys:\n go %s\n py %s", g, mustJSON(pk))
	}
	_, err = s.Unaccept("old")
	must(err)
	if g := res(false); g != py["r2"] {
		t.Errorf("results after unaccept:\n go %s\n py %s", g, py["r2"])
	}
	if g := tsRe.ReplaceAllString(d.GetSetting(AckSetting, ""), ""); g != tsRe.ReplaceAllString(py["ack"], "") {
		t.Errorf("vuln_ack:\n go %s\n py %s", g, py["ack"])
	}
	var sets []any
	for _, raw := range settingsRaw {
		must(d.SetSetting(Setting, raw))
		sets = append(sets, s.Settings())
	}
	if g := dumps(sets); g != py["settings"] {
		t.Errorf("settings:\n go %s\n py %s", g, py["settings"])
	}
	must(d.SetSetting(Setting, ""))
	var saves []any
	for _, p := range patches {
		var pt Patch
		for k, v := range p {
			switch k {
			case "enabled", "after_update", "fixable_only", "card_badge":
				b := v.(bool)
				*map[string]**bool{"enabled": &pt.Enabled, "after_update": &pt.AfterUpdate, "fixable_only": &pt.FixableOnly, "card_badge": &pt.CardBadge}[k] = &b
			case "schedule", "time":
				x := v.(string)
				*map[string]**string{"schedule": &pt.Schedule, "time": &pt.Time}[k] = &x
			case "weekday":
				n := int64(v.(int))
				pt.Weekday = &n
			case "severities":
				pt.HasSeverities = true
				for _, x := range v.([]any) {
					pt.Severities = append(pt.Severities, x.(string))
				}
			}
		}
		cur, err := s.SaveSettings(pt)
		if err != nil {
			saves = append(saves, err.Error())
			continue
		}
		saves = append(saves, []any{cur, d.GetSetting(Setting, "")})
	}
	if g := dumps(saves); g != py["saves"] {
		t.Errorf("save_settings:\n go %s\n py %s", g, py["saves"])
	}
}

func sortedObj(o jsonx.Ordered) map[string]any {
	m := map[string]any{}
	for _, kv := range o {
		m[kv.Key] = kv.Val
	}
	return m
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// TestFakeTrivy: quét bằng Trivy giả (script) — bỏ qua image đã quét < 24 giờ, lỗi Trivy ghi vào error, lỗi mới mới báo.
func TestFakeTrivy(t *testing.T) {
	d, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s := New(d, nil, dir)
	now := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { return now }
	report := filepath.Join(dir, "report.json")
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nfor a in \"$@\"; do last=$a; done\nif [ \"$last\" = broken ]; then echo 'line1' >&2; echo 'FATAL scan failed' >&2; exit 1; fi\ncat " + report + "\n"
	if err := os.WriteFile(s.bin(), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	apps := []App{{Name: "web", Title: "Web", Image: "nginx", ImageID: "sha256:1"}, {Name: "b", Image: "x", ImageID: "broken"}}
	s.Apps = func(ctxT) ([]App, error) { return apps, nil }
	var notes []string
	s.Notify = func(ev, title, body string, _ jsonx.Ordered) { notes = append(notes, title+"|"+body) }
	s.Tr = func(k string) string {
		return map[string]string{"vuln_found": "New", "sev_HIGH": "high", "sev_CRITICAL": "critical"}[k]
	}
	write := func(v any) {
		b, _ := json.Marshal(v)
		_ = os.WriteFile(report, b, 0o644)
	}
	vul := func(id, sev string) map[string]any {
		return map[string]any{"VulnerabilityID": id, "PkgName": "p", "InstalledVersion": "1", "Severity": sev}
	}
	write(map[string]any{"Results": []any{map[string]any{"Target": "t", "Vulnerabilities": []any{vul("CVE-1", "HIGH")}}}})
	out, err := s.ScanApps(ctxBG, nil, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if dumps(out) != `{"scanned": 2, "new": [{"name": "web", "title": "Web", "new": 1, "by_severity": {"CRITICAL": 0, "HIGH": 1}}]}` {
		t.Fatalf("scan 1: %s", dumps(out))
	}
	if len(notes) != 1 || notes[0] != "New (1)|Web: 1 high" {
		t.Fatalf("notes %v", notes)
	}
	r, _ := s.Result("b")
	if e, _ := r.Get("error"); e != "FATAL scan failed" {
		t.Fatalf("error %v", e)
	}
	// cùng image, < 24 giờ: bỏ qua (không báo), lỗi mới thêm vào báo cáo không thấy
	write(map[string]any{"Results": []any{map[string]any{"Target": "t", "Vulnerabilities": []any{vul("CVE-1", "HIGH"), vul("CVE-2", "CRITICAL")}}}})
	out, _ = s.ScanApps(ctxBG, []string{"web"}, false, true)
	if dumps(out) != `{"scanned": 1, "new": []}` || len(notes) != 1 {
		t.Fatalf("skip: %s %v", dumps(out), notes)
	}
	// quét lại (force): CVE-2 mới
	out, _ = s.ScanApps(ctxBG, []string{"web"}, true, true)
	if len(notes) != 2 || notes[1] != "New (1)|Web: 1 critical" {
		t.Fatalf("force: %s %v", dumps(out), notes)
	}
	// chấp nhận → lần sau có thêm lỗi cũ không báo; app biến mất → kết quả bị xoá
	if _, err := s.Accept("web", "boss"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(25 * time.Hour)
	apps = apps[:1]
	out, _ = s.ScanApps(ctxBG, nil, false, true)
	res, _ := s.Results(false)
	if dumps(out) != `{"scanned": 1, "new": []}` || len(res) != 1 || len(notes) != 2 {
		t.Fatalf("after accept: %s %s", dumps(out), dumps(res))
	}
	if st := s.State(); dumps(st) != `{"running": false, "current": "", "done": 1, "total": 1, "started": 1800090000, "finished": 1800090000, "installing": false, "install_error": "", "install_step": ""}` {
		t.Fatalf("state %s", dumps(st))
	}
}

type ctxT = context.Context

var ctxBG = context.Background()
