package registry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
)

// guard = pinned_guard: tag phiên bản thực chất đang ở kênh thử nghiệm + trần của kênh ổn định.
type guard struct {
	preTags map[string]bool
	cap     []int
	capSet  bool
}

func (g *guard) addPre(t string) {
	if g.preTags == nil {
		g.preTags = map[string]bool{}
	}
	g.preTags[t] = true
}

type cand struct {
	nums, build []int
	tag         string
}

func sortCandsDesc(c []cand) {
	sort.SliceStable(c, func(i, j int) bool { return cmpKey(c[i].nums, c[i].build, c[j].nums, c[j].build) > 0 })
}

var trailingDigitsRe = regexp.MustCompile(`\d.*$`)

// getRetry: lỗi mạng thì thử lại 1 lần (except httpx.TransportError).
func getRetry(f func() (*netx.Response, error)) (*netx.Response, error) {
	r, err := f()
	if err != nil && netx.IsTransport(err) {
		return f()
	}
	return r, err
}

// discoverNewerPinnedTag = _discover_newer_pinned_tag(): (tag, digest) mới nhất cùng dòng, ok=false nếu không có.
func (s *session) discoverNewerPinnedTag(ctx context.Context, registry, repo string, cur *Pinned, ghTag string, g *guard) (string, string, bool, error) {
	var cands []cand
	if ghTag != "" && len(cur.Build) == 0 {
		if gp := ParsePinnedTag(ghTag); gp != nil && (!gp.IsPre || cur.IsPre) {
			for _, pre := range dedupe(cur.Prefix, gp.Prefix) {
				t := pre + gp.VerStr + cur.Suffix
				if guess := ParsePinnedTag(t); guess != nil && sameLine(cur, guess) {
					cands = append(cands, cand{guess.Nums, guess.Build, t})
				}
			}
		}
	}
	var names []string
	err := func() error {
		if registry == dockerHub {
			base := fmt.Sprintf("https://hub.docker.com/v2/repositories/%s/tags?page_size=100&ordering=last_updated", repo)
			filter := fmt.Sprintf("%s%d.", cur.Prefix, cur.Nums[0])
			if cur.Suffix != "" {
				filter = trailingDigitsRe.ReplaceAllString(cur.Suffix, "")
			}
			urls := []string{base}
			if len([]rune(filter)) > 1 {
				urls = append(urls, base+"&name="+filter)
			}
			for _, u := range urls {
				for page := 0; page < 3; page++ {
					uu := u
					r, err := getRetry(func() (*netx.Response, error) { return s.c.Get(ctx, uu, nil) })
					if err != nil {
						return err
					}
					if r.Status != 200 {
						break
					}
					res, next, err := hubPage(r)
					if err != nil {
						return err
					}
					for _, t := range res {
						n := ""
						if v, ok := t["name"]; ok {
							n = pyStrRaw(v)
						}
						names = append(names, n)
					}
					if u = next; u == "" {
						break
					}
				}
			}
			return nil
		}
		u := fmt.Sprintf("https://%s/v2/%s/tags/list?n=1000", registry, repo)
		for page := 0; page < 10; page++ {
			uu := u
			r, err := getRetry(func() (*netx.Response, error) { return s.request(ctx, uu, "application/json", "GET") })
			if err != nil {
				return err
			}
			if r.Status != 200 {
				break
			}
			tags, err := tagsOf(r)
			if err != nil {
				return err
			}
			names = append(names, tags...)
			if u = nextLink(registry, r); u == "" {
				break
			}
		}
		return nil
	}()
	if err != nil { // giữ các tag đã đọc được
		slog.Warn("tag listing stopped early", "registry", registry, "repo", repo, "err", err)
	}
	for _, t := range dedupe(names...) {
		tp := ParsePinnedTag(t)
		if tp != nil && sameLine(cur, tp) {
			if !cur.IsPre && (g.preTags[t] || (g.capSet && cmpInts(tp.Nums, g.cap) > 0)) {
				continue
			}
			cands = append(cands, cand{tp.Nums, tp.Build, t})
		}
	}
	if !cur.IsPre && (len(g.preTags) > 0 || g.capSet) {
		kept := cands[:0:0]
		for _, c := range cands {
			if !g.preTags[c.tag] && (!g.capSet || cmpInts(c.nums, g.cap) <= 0) {
				kept = append(kept, c)
			}
		}
		cands = kept
	}
	if len(cands) == 0 {
		return "", "", false, nil
	}
	sortCandsDesc(cands)
	seen := map[string]bool{}
	for _, c := range cands {
		if seen[c.tag] {
			continue
		}
		seen[c.tag] = true
		r, err := s.request(ctx, fmt.Sprintf("https://%s/v2/%s/manifests/%s", registry, repo, c.tag), manifestAccept, "HEAD")
		if err != nil {
			return "", "", false, err
		}
		if r.Status == 200 {
			return c.tag, strings.TrimSpace(r.Header.Get("Docker-Content-Digest")), true, nil
		}
	}
	return "", "", false, nil
}

// errChannelLookupFailed = ChannelLookupFailed: không đọc được danh sách tag → giữ kênh đã biết.
var errChannelLookupFailed = errors.New("channel lookup failed")

type foundTag struct {
	digest, updated string
	archs           map[string]bool
}

type orderedFound struct {
	keys []string
	m    map[string]*foundTag
}

func (o *orderedFound) set(k string, v *foundTag) {
	if o.m == nil {
		o.m = map[string]*foundTag{}
	}
	if _, ok := o.m[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.m[k] = v
}

type digestVer struct {
	nums  []int
	label string
}

type channel struct {
	tag, word, kind, version, digest, updated string
	variant                                   bool
	nums                                      []int
	hasNums                                   bool
}

func hubTagInfo(t map[string]any) *foundTag {
	f := &foundTag{digest: pyStr(t["digest"]), updated: netx.PyCut(pyStr(t["last_updated"]), 19), archs: map[string]bool{}}
	if l, ok := t["images"].([]any); ok {
		for _, i := range l {
			if a := get(i, "architecture"); truthy(a) {
				f.archs[pyStrRaw(a)] = true
			}
		}
	}
	return f
}

// detectChannels = _detect_channels(): các kênh cùng biến thể với tag đang dùng.
func (s *session) detectChannels(ctx context.Context, registry, repo, tag string) ([]jsonx.Ordered, error) {
	pattern, _, ok := ChannelFormat(tag)
	if !ok {
		return []jsonx.Ordered{}, nil
	}
	fill := func(w string) string { return strings.Replace(pattern, "{}", w, 1) }
	wanted := map[string]string{}
	for _, w := range channelWords {
		wanted[fill(w)] = w
	}
	prefix := strings.SplitN(pattern, "{}", 2)[0]
	sibRe := regexp.MustCompile(`(?i)^` + regexp.QuoteMeta(prefix) + `latest(-[a-z0-9][a-z0-9._]*)?$`)
	isSibling := func(name string) bool {
		m := sibRe.FindStringSubmatch(name)
		if m == nil {
			return false
		}
		if _, w := wanted[name]; w || ParsePinnedTag(name) != nil {
			return false
		}
		for _, p := range strings.Split(strings.Trim(strings.ToLower(m[1]), "-"), "-") {
			if isChannelWord(p) {
				return false
			}
		}
		return true
	}
	found := &orderedFound{}
	digestVersions := map[string]digestVer{}
	failed := false
	if registry == dockerHub {
		base := fmt.Sprintf("https://hub.docker.com/v2/repositories/%s/tags", repo)
		err := func() error {
			u := base + "?page_size=100&ordering=last_updated"
			for page := 0; page < 2; page++ {
				r, err := s.c.Get(ctx, u, nil)
				if err != nil {
					return err
				}
				if r.Status != 200 {
					failed = failed || page == 0
					break
				}
				res, next, err := hubPage(r)
				if err != nil {
					return err
				}
				for _, t := range res {
					name, dg := pyStr(t["name"]), pyStr(t["digest"])
					if _, w := wanted[name]; w || isSibling(name) {
						found.set(name, hubTagInfo(t))
					}
					if p := ParsePinnedTag(name); dg != "" && p != nil {
						if old, ok := digestVersions[dg]; !ok || cmpInts(p.Nums, old.nums) > 0 {
							digestVersions[dg] = digestVer{p.Nums, p.Prefix + p.VerStr}
						}
					}
				}
				if u = next; u == "" {
					break
				}
			}
			// Tag đang dùng / tag ổn định có thể không nằm trong các tag mới cập nhật → hỏi trực tiếp
			for _, name := range dedupe(tag, fill("latest"), prefix+"latest") {
				_, w := wanted[name]
				if _, have := found.m[name]; (w || isSibling(name)) && !have {
					r, err := s.c.Get(ctx, base+"/"+name, nil)
					if err != nil {
						return err
					}
					if r.Status == 200 {
						v, err := r.JSON()
						if err != nil {
							return err
						}
						t, err := asMap(v)
						if err != nil {
							return err
						}
						found.set(name, hubTagInfo(t))
					}
				}
			}
			return nil
		}()
		if err != nil {
			failed = true
			slog.Warn("channel detection failed", "repo", repo, "err", err)
		}
	} else {
		err := func() error {
			u := fmt.Sprintf("https://%s/v2/%s/tags/list?n=1000", registry, repo)
			for page := 0; page < 10; page++ {
				r, err := s.request(ctx, u, "application/json", "GET")
				if err != nil {
					return err
				}
				if r.Status != 200 {
					failed = failed || page == 0
					break
				}
				tags, err := tagsOf(r)
				if err != nil {
					return err
				}
				for _, name := range tags {
					if _, w := wanted[name]; w || isSibling(name) {
						found.set(name, &foundTag{})
					}
				}
				if u = nextLink(registry, r); u == "" {
					break
				}
			}
			// Registry chuẩn không trả digest trong danh sách tag → hỏi digest + nhãn phiên bản của từng kênh
			keys := found.keys
			if len(keys) > 8 {
				keys = keys[:8]
			}
			for _, name := range append([]string{}, keys...) {
				r, err := s.request(ctx, fmt.Sprintf("https://%s/v2/%s/manifests/%s", registry, repo, name), manifestAccept, "GET")
				if err != nil {
					return err
				}
				if r.Status != 200 {
					continue
				}
				dg := strings.TrimSpace(r.Header.Get("Docker-Content-Digest"))
				manifest := map[string]any{}
				if len(r.Body) > 0 {
					v, err := r.JSON()
					if err != nil {
						return err
					}
					if manifest, err = asMap(v); err != nil {
						return err
					}
				}
				_, labels := s.remoteManifestInfo(ctx, registry, repo, manifest, archDigestOf(manifest))
				found.m[name].digest = dg
				ver := apps.VersionFromLabels(labels)
				if dg != "" && ver != "" {
					dv := digestVer{label: ver}
					if p := ParsePinnedTag(strings.SplitN(ver, "-", 2)[0]); p != nil {
						dv.nums = p.Nums
					}
					digestVersions[dg] = dv
				}
			}
			return nil
		}()
		if err != nil {
			failed = true
			slog.Warn("channel detection failed", "registry", registry, "repo", repo, "err", err)
		}
	}
	if failed {
		return nil, errChannelLookupFailed
	}
	if _, ok := found.m[tag]; !ok {
		found.set(tag, &foundTag{})
	}
	var channels []*channel
	for _, name := range found.keys {
		info := found.m[name]
		w, isWanted := wanted[name]
		word := w
		if !isWanted {
			word = "latest"
		}
		c := &channel{tag: name, word: word, kind: channelKind(word), variant: !isWanted, digest: info.digest, updated: info.updated}
		if info.digest != "" {
			if dv, ok := digestVersions[info.digest]; ok {
				c.version, c.nums, c.hasNums = dv.label, dv.nums, true
			}
		}
		channels = append(channels, c)
	}
	var stable, cur *channel
	for _, c := range channels {
		if c.word == "latest" && !c.variant {
			stable = c
			break
		}
	}
	if stable == nil {
		for _, c := range channels {
			if c.kind == "stable" && !c.variant {
				stable = c
				break
			}
		}
	}
	for _, c := range channels {
		if c.tag == tag {
			cur = c
			break
		}
	}
	host := HostArch()
	var kept []*channel
	for _, c := range channels {
		if archs := found.m[c.tag].archs; c.tag != tag && len(archs) > 0 && !archs[host] {
			continue // kênh không có bản cho kiến trúc CPU của máy chủ
		}
		if c.variant {
			kept = append(kept, c)
			continue
		}
		if c.kind == "stable" && c.tag != tag && cur != nil && c.digest != "" {
			if c.digest == cur.digest || (stable != nil && c != stable && c.digest == stable.digest) {
				continue
			}
		}
		if c.kind == "pre" && stable != nil && c.tag != tag {
			if c.digest != "" && c.digest == stable.digest {
				continue
			}
			if len(c.nums) > 0 && len(stable.nums) > 0 && cmpInts(c.nums, stable.nums) <= 0 {
				continue
			}
			if len(c.nums) == 0 && c.updated != "" && stable.updated != "" && c.updated < stable.updated {
				continue
			}
		}
		kept = append(kept, c)
	}
	order := map[string]int{}
	for i, w := range channelWords {
		order[w] = i
	}
	rank := func(c *channel) int {
		if r, ok := order[c.word]; ok {
			return r
		}
		return 99
	}
	sort.SliceStable(kept, func(i, j int) bool {
		a, b := kept[i], kept[j]
		if (a.kind != "stable") != (b.kind != "stable") {
			return a.kind == "stable"
		}
		if a.variant != b.variant {
			return !a.variant
		}
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		return len([]rune(a.tag)) < len([]rune(b.tag))
	})
	var pre, variants, stables []*channel
	for _, c := range kept {
		if c.kind == "pre" && len(pre) < 3 {
			pre = append(pre, c)
		}
		if c.variant && len(variants) < 2 {
			variants = append(variants, c)
		}
	}
	for _, c := range kept {
		if c.kind == "stable" && !c.variant {
			stables = append(stables, c)
		}
	}
	stables = append(stables, variants...)
	if len(pre) == 0 && len(stables) <= 1 {
		return []jsonx.Ordered{}, nil
	}
	label := len(variants) > 0
	out := []jsonx.Ordered{}
	for _, c := range append(stables, pre...) {
		lb := c.word
		if label {
			lb = c.tag[len(prefix):]
		}
		out = append(out, jsonx.Ordered{{Key: "tag", Val: c.tag}, {Key: "channel", Val: c.word}, {Key: "kind", Val: c.kind},
			{Key: "version", Val: c.version}, {Key: "updated", Val: c.updated}, {Key: "variant", Val: c.variant},
			{Key: "current", Val: c.tag == tag}, {Key: "label", Val: lb}})
	}
	return out, nil
}
