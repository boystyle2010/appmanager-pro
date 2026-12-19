package registry

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
)

// ---- tiện ích kiểu Python cho dữ liệu JSON

// pyStr = str(v or "") của Python.
func pyStr(v any) string {
	if !truthy(v) {
		return ""
	}
	return pyStrRaw(v)
}

// pyStrRaw = str(v) của Python (None → "None").
func pyStrRaw(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case fmt.Stringer:
		return x.String()
	}
	return fmt.Sprint(v)
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case float64:
		return x != 0
	case interface{ String() string }: // json.Number
		s := x.String()
		return s != "0" && s != "0.0" && s != "-0" && s != "0e0"
	}
	return true
}

func asMap(v any) (map[string]any, error) {
	if m, ok := v.(map[string]any); ok {
		return m, nil
	}
	return nil, fmt.Errorf("'%s' object has no attribute 'get'", pyType(v))
}

func pyType(v any) string {
	switch v.(type) {
	case nil:
		return "NoneType"
	case []any:
		return "list"
	case string:
		return "str"
	case bool:
		return "bool"
	}
	return "int"
}

// get = (m or {}).get(k).
func get(v any, k string) any {
	if m, ok := v.(map[string]any); ok {
		return m[k]
	}
	return nil
}

func jsonOf(r *netx.Response) (any, error) { return r.JSON() }

// splitlines = str.splitlines() của Python.
func splitlines(s string) []string {
	var out []string
	start := 0
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch c {
		case '\n', '\r', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			out = append(out, string(rs[start:i]))
			if c == '\r' && i+1 < len(rs) && rs[i+1] == '\n' {
				i++
			}
			start = i + 1
		}
	}
	if start < len(rs) {
		out = append(out, string(rs[start:]))
	}
	return out
}

func dedupe(xs ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// ---- slug GitHub

var (
	slugPats = []*regexp.Regexp{regexp.MustCompile(`github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)`),
		regexp.MustCompile(`raw\.githubusercontent\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)`)}
	slugFull = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

func slugFromText(text string) string {
	s := strings.TrimSpace(text)
	if s == "" {
		return ""
	}
	for _, p := range slugPats {
		if m := p.FindStringSubmatch(s); m != nil {
			return strings.TrimRight(strings.TrimSuffix(m[1], ".git"), "/")
		}
	}
	if slugFull.MatchString(s) {
		return strings.TrimSuffix(s, ".git")
	}
	return ""
}

// ExtractGitHubSlug = extract_github_slug().
func ExtractGitHubSlug(sourceURL, imageRef, iconURL string) string {
	for _, c := range []string{sourceURL, iconURL} {
		if s := slugFromText(c); s != "" {
			return s
		}
	}
	if strings.HasPrefix(imageRef, "ghcr.io/") {
		path := strings.SplitN(strings.SplitN(imageRef[len("ghcr.io/"):], ":", 2)[0], "@", 2)[0]
		if parts := strings.Split(path, "/"); len(parts) >= 2 {
			return parts[0] + "/" + parts[1]
		}
	}
	reg, repo, _ := ParseImageRef(imageRef)
	if reg == dockerHub {
		if m := KnownImageRepos[strings.ToLower(repo)]; m != "" {
			return m
		}
	}
	return ""
}

// ---- lọc checksum / tóm tắt ghi chú phát hành

const (
	ws = `[\t\n\v\f\r \x{1c}-\x{1f}\x{85}\p{Z}]`
	wc = `\p{L}\p{N}_`
)

var (
	hashRe          = regexp.MustCompile(`(?i)[a-f0-9]{40,}`)
	checksumHeadRe  = regexp.MustCompile(`(?i)^[#>*_` + ws[1:len(ws)-1] + `-]*(sha-?\p{Nd}*` + ws + `*)?(sha-?256|sha-?512|md5)?` + ws + `*(checksums?|hashes|digests?)[` + ws[1:len(ws)-1] + `:*_]*$`)
	checksumHead2Re = regexp.MustCompile(`(?i)^[#>*_` + ws[1:len(ws)-1] + `-]*sha-?(256|512)(` + ws + `*(sums?|checksums?|hashes))?[` + ws[1:len(ws)-1] + `:*_]*$`)
	onlyHashRe      = regexp.MustCompile("(?i)^[" + ws[1:len(ws)-1] + "`*>|-]*(?:[" + wc + "./+@-]+" + ws + "*[:=]?" + ws + "*)?`?(?:sha(?:256|512):)?[a-f0-9]{40,}`?(?:" + ws + "+\\*?[" + wc + "./+@-]+)?[" + ws[1:len(ws)-1] + "`|]*$")
	blankRunsRe     = regexp.MustCompile(`\n{3,}`)
	releaseOnlyRe   = regexp.MustCompile(`(?i)^[#` + ws[1:len(ws)-1] + `]*release` + ws + `+v?[\p{Nd}.]+` + ws + `*$`)
	versionLineRe   = regexp.MustCompile(`^v?\p{Nd}+(?:\.\p{Nd}+){1,3}[A-Za-z0-9.+-]*$`)
)

// StripChecksums = strip_checksums(): bỏ phần "SHA256 Checksums"; trả "" nếu không còn nội dung thật.
func StripChecksums(md string) string {
	var out []string
	skipping := false
	for _, line := range splitlines(md) {
		t := strings.TrimSpace(line)
		if checksumHeadRe.MatchString(t) || checksumHead2Re.MatchString(t) {
			skipping = true
			continue
		}
		if skipping {
			if t == "" || strings.HasPrefix(t, "```") || strings.HasPrefix(t, "|") || hashRe.MatchString(t) {
				continue
			}
			skipping = false
		}
		if onlyHashRe.MatchString(t) {
			continue
		}
		out = append(out, line)
	}
	text := strings.TrimSpace(blankRunsRe.ReplaceAllString(strings.Join(out, "\n"), "\n\n"))
	for _, l := range splitlines(text) {
		if strings.TrimSpace(l) != "" && !releaseOnlyRe.MatchString(strings.TrimSpace(l)) {
			return text
		}
	}
	return ""
}

// SummarizeReleaseNotes = summarize_release_notes().
func SummarizeReleaseNotes(text string, maxBlocks int) string {
	lines := splitlines(text)
	first := ""
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			first = strings.TrimSpace(l)
			break
		}
	}
	if !versionLineRe.MatchString(first) {
		return text
	}
	var blocks [][]string
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if versionLineRe.MatchString(t) {
			if len(blocks) >= maxBlocks {
				break
			}
			blocks = append(blocks, []string{"### " + t, ""})
		} else if t != "" && len(blocks) > 0 {
			if !strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "*") {
				t = "- " + t
			}
			blocks[len(blocks)-1] = append(blocks[len(blocks)-1], t)
		}
	}
	parts := make([]string, len(blocks))
	for i, b := range blocks {
		parts[i] = strings.TrimSpace(strings.Join(b, "\n"))
	}
	return strings.Join(parts, "\n\n")
}

// ---- changelog GitHub

// Release = kết quả fetch_github_release().
type Release struct {
	ReleaseTag, ReleaseURL, PublishedAt, Changelog, Error string
}

// FetchGitHubRelease = fetch_github_release(): Releases → CHANGELOG.md… → Commits.
func (k *Checker) FetchGitHubRelease(ctx context.Context, c *netx.Client, slug, preferVersion string, prerelease bool) Release {
	out := Release{ReleaseURL: "https://github.com/" + slug}
	if err := k.fetchGitHub(ctx, c, slug, preferVersion, prerelease, &out); err != nil {
		out.Error = "GitHub fetch error: " + netx.PyCut(err.Error(), 120)
	}
	return out
}

func (k *Checker) fetchGitHub(ctx context.Context, c *netx.Client, slug, pv string, prerelease bool, out *Release) error {
	headers := func(accept string) http.Header {
		h := http.Header{"Accept": {accept}, "User-Agent": {"AppManager-Pro/0.4.0"}}
		if t := strings.TrimSpace(k.DB.GetSetting("github_token", "")); t != "" {
			h.Set("Authorization", "Bearer "+t)
		}
		return h
	}
	api := "https://api.github.com/repos/" + slug
	gh := func(u string) (*netx.Response, error) { return c.Get(ctx, u, headers("application/vnd.github+json")) }
	fill := func(rel map[string]any, body string) {
		out.ReleaseTag = pyStr(rel["tag_name"])
		if u := pyStr(rel["html_url"]); u != "" {
			out.ReleaseURL = u
		}
		out.PublishedAt = pyStr(rel["published_at"])
		out.Changelog = body
	}
	if pv != "" || prerelease {
		var picked any
		if pv != "" {
			base := strings.TrimLeft(pv, "v")
			for _, cand := range dedupe(pv, "v"+base, base) {
				r, err := gh(api + "/releases/tags/" + cand)
				if err != nil {
					return err
				}
				if r.Status == 200 {
					if picked, err = jsonOf(r); err != nil {
						return err
					}
					break
				}
				if r.Status == 403 {
					break
				}
			}
		}
		var rels []any
		if picked == nil && prerelease {
			r, err := gh(api + "/releases?per_page=20")
			if err != nil {
				return err
			}
			if r.Status == 200 {
				v, err := jsonOf(r)
				if err != nil {
					return err
				}
				if l, ok := v.([]any); ok {
					rels = l
					for _, x := range rels {
						if truthy(get(x, "prerelease")) {
							picked = x
							break
						}
					}
				}
			}
		}
		if picked == nil {
			// Bản beta không có GitHub Release → các commit từ bản ổn định gần nhất đến tag beta
			var baseRel any
			for _, x := range rels {
				if !truthy(get(x, "prerelease")) && !truthy(get(x, "draft")) {
					baseRel = x
					break
				}
			}
			if baseRel == nil {
				r, err := gh(api + "/releases/latest")
				if err != nil {
					return err
				}
				if r.Status == 200 {
					if baseRel, err = jsonOf(r); err != nil {
						return err
					}
				}
			}
			baseTag := ""
			if truthy(baseRel) {
				m, err := asMap(baseRel)
				if err != nil {
					return err
				}
				baseTag = pyStr(m["tag_name"])
			}
			var heads []string
			if pv != "" {
				heads = dedupe(pv, "v"+strings.TrimLeft(pv, "v"), strings.TrimLeft(pv, "v"))
			}
			nVersionHeads := len(heads)
			if prerelease && baseTag != "" {
				r, err := gh(api)
				if err != nil {
					return err
				}
				if r.Status == 200 {
					v, err := jsonOf(r)
					if err != nil {
						return err
					}
					m, err := asMap(v)
					if err != nil {
						return err
					}
					b := pyStr(m["default_branch"])
					if b == "" {
						b = "main"
					}
					heads = append(heads, b)
				}
			}
			for _, head := range heads {
				if baseTag == "" || head == baseTag {
					break
				}
				r, err := gh(api + "/compare/" + baseTag + "..." + head)
				if err != nil {
					return err
				}
				if r.Status != 200 {
					continue
				}
				v, err := jsonOf(r)
				if err != nil {
					return err
				}
				var commits []any
				if truthy(v) {
					m, err := asMap(v)
					if err != nil {
						return err
					}
					commits, _ = m["commits"].([]any)
				}
				if len(commits) == 0 {
					break
				}
				idx := 0
				for i, h := range heads {
					if h == head {
						idx = i
						break
					}
				}
				onBranch := idx >= nVersionHeads
				label := pv
				if label == "" {
					label = "Pre-release"
				}
				var lines []string
				if onBranch {
					lines = []string{fmt.Sprintf("### %s — commits on `%s` since %s", label, head, baseTag)}
				} else {
					lines = []string{fmt.Sprintf("### %s — commits since %s", head, baseTag)}
				}
				tail := commits
				if len(tail) > 40 {
					tail = tail[len(tail)-40:]
				}
				for i := len(tail) - 1; i >= 0; i-- {
					cm, err := asMap(tail[i])
					if err != nil {
						return err
					}
					msgLines := splitlines(pyStr(get(cm["commit"], "message")))
					if len(msgLines) == 0 {
						return fmt.Errorf("list index out of range")
					}
					lines = append(lines, fmt.Sprintf("- `%s` %s", netx.PyCut(pyStr(cm["sha"]), 7), strings.TrimSpace(msgLines[0])))
				}
				if onBranch {
					out.ReleaseTag = label
					if pv == "" {
						out.ReleaseTag = head
					}
				} else {
					out.ReleaseTag = head
				}
				out.ReleaseURL = fmt.Sprintf("https://github.com/%s/compare/%s...%s", slug, baseTag, head)
				out.Changelog = strings.Join(lines, "\n")
				return nil
			}
		}
		if picked == nil && len(rels) > 0 && !prerelease {
			picked = rels[0]
		}
		if truthy(picked) {
			m, err := asMap(picked)
			if err != nil {
				return err
			}
			if body := StripChecksums(strings.TrimSpace(pyStr(m["body"]))); body != "" {
				fill(m, body)
				return nil
			}
		}
	}

	resp, err := gh(api + "/releases/latest")
	if err != nil {
		return err
	}
	if resp.Status == 403 {
		out.Error = "GitHub API rate limit reached (60/hr). Add a GitHub Token in Settings."
		return nil
	}
	var data any
	if resp.Status == 200 {
		if data, err = jsonOf(resp); err != nil {
			return err
		}
	} else if resp.Status == 404 {
		r2, err := gh(api + "/releases?per_page=1")
		if err != nil {
			return err
		}
		if r2.Status == 403 {
			out.Error = "GitHub API rate limit reached. Add a GitHub Token in Settings."
			return nil
		}
		if r2.Status == 200 {
			v, err := jsonOf(r2)
			if err != nil {
				return err
			}
			if truthy(v) {
				l, ok := v.([]any)
				if !ok {
					return fmt.Errorf("KeyError: 0")
				}
				data = l[0]
			}
		}
	}
	if truthy(data) {
		m, err := asMap(data)
		if err != nil {
			return err
		}
		out.ReleaseTag = pyStr(m["tag_name"])
		if u := pyStr(m["html_url"]); u != "" {
			out.ReleaseURL = u
		}
		out.PublishedAt = pyStr(m["published_at"])
		if body := StripChecksums(strings.TrimSpace(pyStr(m["body"]))); body != "" {
			out.Changelog = body
			return nil
		}
	}

	rr, err := gh(api)
	if err != nil {
		return err
	}
	if rr.Status == 404 {
		out.Error = fmt.Sprintf("GitHub repo '%s' not found or Private (add GitHub Token in Settings).", slug)
		return nil
	}
	if rr.Status == 403 {
		out.Error = "GitHub API rate limit reached. Add a GitHub Token in Settings."
		return nil
	}
	defaultBranch := "main"
	if rr.Status == 200 {
		v, err := jsonOf(rr)
		if err != nil {
			return err
		}
		m, err := asMap(v)
		if err != nil {
			return err
		}
		if b, ok := m["default_branch"]; ok {
			defaultBranch = pyStrRaw(b)
		}
	}
	for _, fname := range []string{"CHANGELOG.md", "changelog.md", "HISTORY.md", "RELEASES.md", "RELEASE_NOTES", "RELEASE_NOTES.md", "CHANGES.md", "NEWS"} {
		cr, err := c.Get(ctx, api+"/contents/"+fname, headers("application/vnd.github.raw+json"))
		if err != nil {
			return err
		}
		if cr.Status == 200 && strings.TrimSpace(string(cr.Body)) != "" {
			text := SummarizeReleaseNotes(strings.TrimSpace(string(cr.Body)), 3)
			if len([]rune(text)) > 7000 {
				text = netx.PyCut(text, 7000) + "\n\n---\n*Truncated — view full changelog on GitHub.*"
			}
			if out.ReleaseTag == "" {
				out.ReleaseTag = fname
			}
			out.ReleaseURL = fmt.Sprintf("https://github.com/%s/blob/%s/%s", slug, defaultBranch, fname)
			out.Changelog = text
			return nil
		}
	}
	cm, err := gh(api + "/commits?per_page=6")
	if err != nil {
		return err
	}
	if cm.Status == 200 {
		v, err := jsonOf(cm)
		if err != nil {
			return err
		}
		if l, ok := v.([]any); ok && len(l) > 0 {
			lines := []string{"### Recent Commits"}
			for _, x := range l {
				m, err := asMap(x)
				if err != nil {
					return err
				}
				co := get(m, "commit")
				if !truthy(co) {
					co = map[string]any{}
				}
				msgLines := splitlines(pyStr(get(co, "message")))
				if len(msgLines) == 0 {
					return fmt.Errorf("list index out of range")
				}
				date := netx.PyCut(pyStr(get(get(co, "author"), "date")), 10)
				lines = append(lines, fmt.Sprintf("- `%s` %s *(%s)*", netx.PyCut(pyStr(m["sha"]), 7), strings.TrimSpace(msgLines[0]), date))
			}
			if out.ReleaseTag == "" {
				out.ReleaseTag = "Commits"
			}
			out.ReleaseURL = fmt.Sprintf("https://github.com/%s/commits/%s", slug, defaultBranch)
			out.Changelog = strings.Join(lines, "\n")
		}
	}
	return nil
}
