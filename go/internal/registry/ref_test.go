package registry

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

// So các hàm thuần (đọc tag / kênh / slug / lọc checksum / tóm tắt ghi chú) với registry_checker.py thật.
func TestPureMatchesPython(t *testing.T) {
	tags := []string{"latest", "1.2.3", "v1.2.3", "1.2.3-alpine", "8.5.12-apache", "version-1.2.3", "1.2.3-ls45", "2.1.7-ls238",
		"1.2.3-alpine3.20", "3.0.0-beta.3", "v1.2.0-rc1", "8.6.0RC7-apache", "2.0.0-beta.1-alpine", "1.2", "16", "7-alpine",
		"latest-full", "ubuntu-latest", "beta", "dev", "latest-dev", "stable-alpine", "nightly", "2026.11.2", "1.2.3-dev",
		"v0.148.6-noble-full", "1.2.3.4", "1.2.3-preview2", "1.2.3next", " 1.2.3 ", "Beta", "1.0.0-RC.2", "edge-x", "1.2.3-",
		"master-omnibus", "99999999999999999999.1"}
	refs := []string{"nginx", "nginx:1.27", "library/nginx:1.27-alpine", "docker.io/nginx", "index.docker.io/user/app:1",
		"ghcr.io/owner/app:latest", "localhost:5000/x/y:2", "reg.test/team/app@sha256:abc", "my.reg:443/a/b/c:tag",
		"user/app", "user/app@sha256:" + strings.Repeat("a", 64)}
	slugs := [][3]string{{"https://github.com/a/b.git", "", ""}, {"", "ghcr.io/o/r/sub:1", ""}, {"", "nginx", ""},
		{"", "x/y", "https://raw.githubusercontent.com/c/d/main/icon.png"}, {"a/b", "", ""}, {"not a slug", "portainer/portainer-ce:2", ""},
		{"https://gitlab.com/a/b", "louislam/uptime-kuma:1", ""}}
	notes := []string{
		"## What's new\n- A\n\n## SHA256 Checksums\n" + strings.Repeat("a", 64) + "  file.tar.gz\n" + strings.Repeat("b", 64) + " *f2\n\nThanks",
		"Release 2026.5.0\n\n### Checksums\n```\n" + strings.Repeat("c", 64) + "  x\n```",
		"- fix (" + strings.Repeat("d", 40) + ")\n" + strings.Repeat("e", 40) + "\nsha256:" + strings.Repeat("f", 64) + "\n\n\n\nend",
		"**sha512 hashes**:\n| file | hash |\n|---|---|\n| a | " + strings.Repeat("1", 128) + " |\nreal note",
		"line1\r\nline2\r\n\r\n\r\n\r\nline3", "# Release v1.2.3", "", "MD5 digests\n" + strings.Repeat("9", 40) + "\ncontent",
	}
	summ := []string{"5.0.1\nFix crash\n- Faster\n* star\n\n5.0.0\nA\n4.9\nB\n4.8.0\nC", "Not versions\n1.0.0\nx", "v1.2.3-rc1\n x \n",
		"\n\n2026.11.1\n  a  \n"}
	type in struct {
		Tags  []string    `json:"tags"`
		Refs  []string    `json:"refs"`
		Slugs [][3]string `json:"slugs"`
		Notes []string    `json:"notes"`
		Summ  []string    `json:"summ"`
	}
	var want map[string][]any
	pyref.Run(t, `from app.core import registry_checker as rc
d = json.load(sys.stdin)
def pin(t):
    p = rc._parse_pinned_tag(t)
    return None if not p else [p["prefix"], p["ver_str"], list(p["nums"]), p["suffix"], p["variant"], list(p["build"]), p["is_pre"]]
def pre(t):
    p = rc._parse_pre_tag(t)
    return None if not p else [p["prefix"], p["ver_str"], list(p["nums"]), p["word"], p["rank"], p["n"], p["variant"], p["label"]]
same = []
for a in d["tags"]:
    for b in d["tags"]:
        pa, pb = rc._parse_pinned_tag(a), rc._parse_pinned_tag(b)
        same.append(bool(pa and pb and rc._same_line(pa, pb)))
print(json.dumps({
  "pin": [pin(t) for t in d["tags"]], "pre": [pre(t) for t in d["tags"]],
  "chan": [list(rc.channel_format(t) or []) for t in d["tags"]], "label": [rc.pinned_version_label(t) for t in d["tags"]],
  "same": same, "ref": [list(rc.parse_image_ref(r)) for r in d["refs"]],
  "slug": [rc.extract_github_slug(*s) or "" for s in d["slugs"]],
  "strip": [rc.strip_checksums(n) for n in d["notes"]], "summ": [rc.summarize_release_notes(s) for s in d["summ"]],
  "older": [rc._older(a, b) for a in d["tags"][:12] for b in d["tags"][:12]],
}))`, in{tags, refs, slugs, notes, summ}, &want)

	eq := func(name string, i int, got, exp any) {
		t.Helper()
		g, _ := json.Marshal(got)
		e, _ := json.Marshal(exp)
		if string(g) != string(e) {
			t.Errorf("%s[%d]: go=%s python=%s", name, i, g, e)
		}
	}
	for i, tg := range tags {
		var p any
		if x := ParsePinnedTag(tg); x != nil && !strings.HasPrefix(tg, "9999") {
			p = []any{x.Prefix, x.VerStr, x.Nums, x.Suffix, x.Variant, x.Build, x.IsPre}
		} else if x != nil {
			p = want["pin"][i] // số quá lớn: Go giữ ở MaxInt (đã ghi trong ALLOWED_DIFF), chỉ so có / không
		}
		eq("pin", i, p, want["pin"][i])
		var q any
		if x := ParsePreTag(tg); x != nil {
			q = []any{x.Prefix, x.VerStr, x.Nums, x.Word, x.Rank, x.N, x.Variant, x.Label}
		}
		eq("pre", i, q, want["pre"][i])
		c := []any{}
		if pat, w, ok := ChannelFormat(tg); ok {
			c = []any{pat, w}
		}
		eq("chan", i, c, want["chan"][i])
		eq("label", i, PinnedVersionLabel(tg), want["label"][i])
	}
	k := 0
	for _, a := range tags {
		for _, b := range tags {
			pa, pb := ParsePinnedTag(a), ParsePinnedTag(b)
			eq("same "+a+" "+b, k, pa != nil && pb != nil && sameLine(pa, pb), want["same"][k])
			k++
		}
	}
	for i, r := range refs {
		a, b, c := ParseImageRef(r)
		eq("ref", i, []string{a, b, c}, want["ref"][i])
	}
	for i, s := range slugs {
		eq("slug", i, ExtractGitHubSlug(s[0], s[1], s[2]), want["slug"][i])
	}
	for i, n := range notes {
		eq("strip", i, StripChecksums(n), want["strip"][i])
	}
	for i, s := range summ {
		eq("summ", i, SummarizeReleaseNotes(s, 3), want["summ"][i])
	}
	k = 0
	for _, a := range tags[:12] {
		for _, b := range tags[:12] {
			eq("older "+a+" "+b, k, older(a, b), want["older"][k])
			k++
		}
	}
}
