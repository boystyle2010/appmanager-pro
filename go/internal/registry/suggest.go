package registry

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
)

var (
	majorOnlyRe = regexp.MustCompile(`^((?:[a-z]+-)?v?)(\d+)(-[a-zA-Z0-9._-]+)?$`)
	branchTagRe = regexp.MustCompile(`^[A-Za-z]+(-[A-Za-z][A-Za-z0-9._-]*)$`)
	hashDotRe   = regexp.MustCompile(`[#.]+`)
)

// SuggestImageTags = suggest_image_tags(): tag kênh ổn định (latest…) + `limit` phiên bản ổn định mới nhất cùng biến thể.
func (k *Checker) SuggestImageTags(ctx context.Context, imageRef string, limit int) jsonx.Ordered {
	registry, repo, tag := ParseImageRef(imageRef)
	cur := ParsePinnedTag(tag)
	pattern, _, isFmt := ChannelFormat(tag)
	if cur == nil {
		if m := majorOnlyRe.FindStringSubmatch(tag); m != nil {
			cur = &Pinned{Prefix: m[1], VerStr: m[2], Nums: []int{atoi(m[2])}, Suffix: m[3],
				Variant: digitsRe.ReplaceAllString(strings.ToLower(m[3]), "#"), MajorOnly: true}
		}
	}
	var prefixes map[string]bool
	variant := ""
	nParts := 0 // 0 = None
	switch {
	case cur != nil && !cur.IsPre:
		prefixes, variant = map[string]bool{cur.Prefix: true}, cur.Variant
		if !cur.MajorOnly {
			nParts = len(cur.Nums)
		}
		pattern = "{}"
	case isFmt:
		prefixes = map[string]bool{"": true, "v": true}
		variant = digitsRe.ReplaceAllString(strings.ToLower(strings.Replace(pattern, "{}", "", 1)), "#")
		if !strings.HasPrefix(pattern, "{}") {
			variant = ""
		}
	default:
		prefixes, pattern = map[string]bool{"": true, "v": true}, "{}"
		if m := branchTagRe.FindStringSubmatch(tag); m != nil {
			variant = digitsRe.ReplaceAllString(strings.ToLower(m[1]), "#")
		}
	}
	word := ""
	if variant != "" {
		word = hashDotRe.ReplaceAllString(strings.Trim(variant, "-"), "")
	}
	c := k.Net.Client(netx.Options{Timeout: 20 * time.Second, FollowRedirect: true})
	defer c.Close()
	s := newSession(c, registry, repo)
	tags := s.listRepoTags(ctx, registry, repo, []string{"", word, "latest"})
	names := map[string]bool{}
	digestOf := map[string]string{}
	for _, t := range tags {
		names[t.name] = true
		digestOf[t.name] = t.digest
	}
	if isFmt && !(cur != nil && !cur.IsPre) {
		var same []*Pinned
		if want, ok := digestOf[tag]; ok {
			for _, t := range tags {
				if t.digest != "" && t.digest == want && t.name != tag {
					if p := ParsePinnedTag(t.name); p != nil && !p.IsPre {
						same = append(same, p)
					}
				}
			}
		}
		if len(same) > 0 {
			best := same[0]
			less := func(a, b *Pinned) bool { // key = (len(variant), -len(nums), [-n for n in nums])
				if la, lb := len([]rune(a.Variant)), len([]rune(b.Variant)); la != lb {
					return la < lb
				}
				if len(a.Nums) != len(b.Nums) {
					return len(a.Nums) > len(b.Nums)
				}
				neg := func(x []int) []int {
					o := make([]int, len(x))
					for i, v := range x {
						o[i] = -v
					}
					return o
				}
				return cmpInts(neg(a.Nums), neg(b.Nums)) < 0
			}
			for _, p := range same[1:] {
				if less(p, best) {
					best = p
				}
			}
			prefixes, variant, nParts = map[string]bool{best.Prefix: true}, best.Variant, len(best.Nums)
		}
	}
	preDg := preChannelDigests(tags)
	stDg := stableDigests(tags)
	type parsedTag struct {
		p    *Pinned
		n, d string
	}
	caps := map[int][]int{}
	var parsed []parsedTag
	for _, t := range tags {
		p := ParsePinnedTag(t.name)
		if p == nil || p.IsPre || !prefixes[p.Prefix] || p.Variant != variant {
			continue
		}
		if nParts != 0 && len(p.Nums) != nParts {
			continue
		}
		parsed = append(parsed, parsedTag{p, t.name, t.digest})
		if t.digest != "" && stDg[t.digest] {
			mj := p.Nums[0]
			if old, ok := caps[mj]; !ok || cmpInts(p.Nums, old) > 0 {
				caps[mj] = p.Nums
			}
		}
	}
	if nParts == 0 && len(parsed) > 0 {
		// Tag chỉ có phiên bản lớn (node:20): giữ dạng phiên bản đầy đủ phổ biến nhất
		count := map[int]int{}
		var orderLens []int
		for _, x := range parsed {
			if count[len(x.p.Nums)] == 0 {
				orderLens = append(orderLens, len(x.p.Nums))
			}
			count[len(x.p.Nums)]++
		}
		nFull := orderLens[0]
		for _, l := range orderLens {
			if count[l] > count[nFull] {
				nFull = l
			}
		}
		kept := parsed[:0:0]
		for _, x := range parsed {
			if len(x.p.Nums) == nFull {
				kept = append(kept, x)
			}
		}
		parsed = kept
	}
	majorSet := map[int]bool{}
	for _, x := range parsed {
		majorSet[x.p.Nums[0]] = true
	}
	var majors []int
	for m := range majorSet {
		majors = append(majors, m)
	}
	sort.Ints(majors)
	baseSet, base := false, 0
	if cur != nil && !cur.IsPre {
		baseSet, base = true, cur.Nums[0]
	} else if len(caps) > 0 {
		baseSet = true
		first := true
		for m := range caps {
			if first || m > base {
				base, first = m, false
			}
		}
	}
	allowed := map[int]bool{}
	for _, m := range majors {
		allowed[m] = true
	}
	if baseSet && base < 1900 {
		allowed = map[int]bool{}
		for _, m := range majors {
			if m <= base {
				allowed[m] = true
			}
		}
		last := base
		for _, m := range majors {
			if m <= base {
				continue
			}
			if m-last > 3 {
				break
			}
			allowed[m] = true
			last = m
		}
	}
	type ver struct {
		nums, build []int
		n           string
	}
	var versions []ver
	for _, x := range parsed {
		mj := x.p.Nums[0]
		if !allowed[mj] {
			continue
		}
		if cp, ok := caps[mj]; ok && (cmpInts(x.p.Nums, cp) > 0 || (x.d != "" && preDg[x.d] && !stDg[x.d])) {
			continue
		}
		versions = append(versions, ver{x.p.Nums, x.p.Build, x.n})
	}
	sort.SliceStable(versions, func(i, j int) bool {
		if c := cmpKey(versions[i].nums, versions[i].build, versions[j].nums, versions[j].build); c != 0 {
			return c > 0
		}
		return versions[i].n > versions[j].n
	})
	var picked []string
	var seenVer [][]int
	for _, v := range versions {
		dup := false
		for _, s := range seenVer {
			if cmpInts(s, v.nums) == 0 {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		seenVer = append(seenVer, v.nums)
		picked = append(picked, v.n)
		if len(picked) >= limit {
			break
		}
	}
	var chans []string
	for _, w := range StableChannels {
		chans = append(chans, strings.Replace(pattern, "{}", w, 1))
	}
	if variant != "" && pattern == "{}" {
		chans = nil
		if !strings.Contains(variant, "#") {
			for _, w := range StableChannels {
				chans = append(chans, w+variant)
			}
			chans = append(chans, strings.Trim(variant, "-"))
		}
	}
	varDg := map[string]bool{}
	for _, x := range parsed {
		if x.d != "" {
			varDg[x.d] = true
		}
	}
	inList := func(l []string, s string) bool {
		for _, x := range l {
			if x == s {
				return true
			}
		}
		return false
	}
	base0 := append([]string{}, chans...)
	for _, t := range tags {
		if varDg[t.digest] && stableChannelTag(t.name) && !inList(base0, t.name) {
			chans = append(chans, t.name)
		}
	}
	type item struct{ tag, kind string }
	var out []item
	for _, ch := range chans {
		if names[ch] {
			out = append(out, item{ch, "channel"})
			break
		}
	}
	for _, n := range picked {
		out = append(out, item{n, "version"})
	}
	has := false
	for _, o := range out {
		if o.tag == tag {
			has = true
		}
	}
	if !has {
		out = append(out, item{tag, "current"})
	}
	rows := []any{}
	for _, o := range out {
		rows = append(rows, jsonx.Ordered{{Key: "tag", Val: o.tag}, {Key: "kind", Val: o.kind}, {Key: "current", Val: o.tag == tag}})
	}
	repoOut := strings.SplitN(imageRef, "@", 2)[0]
	if seg := imageRef[strings.LastIndex(imageRef, "/")+1:]; strings.Contains(seg, ":") {
		if i := strings.LastIndex(repoOut, ":"); i >= 0 {
			repoOut = repoOut[:i]
		}
	}
	return jsonx.Ordered{{Key: "repo", Val: repoOut}, {Key: "current", Val: tag}, {Key: "tags", Val: rows}}
}

type versionCache struct {
	at    time.Time
	image string
	tags  map[string]bool
}

// ListAppVersions = _list_app_versions(): gợi ý 15 tag + nhớ danh sách (1 giờ) để kiểm tra tag người dùng chọn.
func (k *Checker) ListAppVersions(ctx context.Context, name, image string) jsonx.Ordered {
	data := k.SuggestImageTags(ctx, image, 15)
	set := map[string]bool{}
	if v, ok := data.Get("tags"); ok {
		for _, t := range v.([]any) {
			tv, _ := t.(jsonx.Ordered).Get("tag")
			set[tv.(string)] = true
		}
	}
	k.verMu.Lock()
	if k.verCache == nil {
		k.verCache = map[string]versionCache{}
	}
	k.verCache[name] = versionCache{time.Now(), image, set}
	k.verMu.Unlock()
	return data
}

// VersionTagAllowed = _version_tag_allowed(): tag phải nằm trong danh sách phiên bản máy chủ tự lấy từ registry.
func (k *Checker) VersionTagAllowed(ctx context.Context, name, image, tag string) bool {
	if tag == "" || len([]rune(tag)) > 128 {
		return false
	}
	k.verMu.Lock()
	c, ok := k.verCache[name]
	k.verMu.Unlock()
	if !ok || time.Since(c.at) > time.Hour || c.image != image {
		if !ImageTagChangeable(image) {
			return false
		}
		k.ListAppVersions(ctx, name, image)
		k.verMu.Lock()
		c, ok = k.verCache[name]
		k.verMu.Unlock()
	}
	return ok && c.tags[tag]
}

// ImageTagChangeable: image có tag đổi được (không biến, không ghim digest).
func ImageTagChangeable(image string) bool {
	image = strings.TrimSpace(image)
	last := image[strings.LastIndex(image, "/")+1:]
	return image != "" && !strings.Contains(image, "$") && !strings.Contains(last, "@")
}
