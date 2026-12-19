package registry

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

type tagDigest struct{ name, digest string }

// listRepoTags = _list_repo_tags(): [(tên tag, digest)] — digest chỉ có với Docker Hub.
func (s *session) listRepoTags(ctx context.Context, registry, repo string, hubFilters []string) []tagDigest {
	var names []tagDigest
	err := func() error {
		if registry == dockerHub {
			base := fmt.Sprintf("https://hub.docker.com/v2/repositories/%s/tags?page_size=100&ordering=last_updated", repo)
			for _, f := range dedupe(hubFilters...) {
				u := base
				if f != "" {
					u = base + "&name=" + f
				}
				for page := 0; page < 2; page++ {
					r, err := s.c.Get(ctx, u, nil)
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
						names = append(names, tagDigest{pyStr(t["name"]), pyStr(t["digest"])})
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
			r, err := s.request(ctx, u, "application/json", "GET")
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
			for _, n := range tags {
				names = append(names, tagDigest{n, ""})
			}
			if u = nextLink(registry, r); u == "" {
				break
			}
		}
		return nil
	}()
	if err != nil {
		slog.Warn("tag listing failed", "registry", registry, "repo", repo, "err", err)
	}
	idx := map[string]int{}
	var out []tagDigest
	for _, t := range names {
		if t.name == "" {
			continue
		}
		i, ok := idx[t.name]
		if !ok {
			idx[t.name] = len(out)
			out = append(out, t)
		} else if t.digest != "" && out[i].digest == "" {
			out[i].digest = t.digest
		}
	}
	return out
}

func stableChannelTag(n string) bool {
	_, w, ok := ChannelFormat(n)
	return ok && isStable(w)
}

// preChannelDigests = _pre_channel_digests().
func preChannelDigests(tags []tagDigest) map[string]bool {
	pre, stable := map[string]bool{}, map[string]bool{}
	for _, t := range tags {
		if _, w, ok := ChannelFormat(t.name); t.digest != "" && ok {
			if isStable(w) {
				stable[t.digest] = true
			} else {
				pre[t.digest] = true
			}
		}
	}
	for d := range stable {
		delete(pre, d)
	}
	return pre
}

func stableDigests(tags []tagDigest) map[string]bool {
	out := map[string]bool{}
	for _, t := range tags {
		if t.digest != "" && stableChannelTag(t.name) {
			out[t.digest] = true
		}
	}
	return out
}

var trailingVerRe = regexp.MustCompile(`[\d.]+$`)

type preKey struct {
	nums    []int
	rank, n int
}

func cmpPre(a, b preKey) int {
	if c := cmpInts(a.nums, b.nums); c != 0 {
		return c
	}
	if a.rank != b.rank {
		if a.rank < b.rank {
			return -1
		}
		return 1
	}
	switch {
	case a.n < b.n:
		return -1
	case a.n > b.n:
		return 1
	}
	return 0
}

// detectPinnedChannels = _detect_pinned_channels(): app ghim phiên bản → kênh Stable + bản thử nghiệm mới nhất.
func (s *session) detectPinnedChannels(ctx context.Context, registry, repo, tag string, g *guard) []jsonx.Ordered {
	curPre := ParsePreTag(tag)
	var curSt *Pinned
	if curPre == nil {
		curSt = ParsePinnedTag(tag)
	}
	if curPre == nil && curSt == nil {
		return []jsonx.Ordered{}
	}
	var prefix, variant string
	var nums []int
	if curPre != nil {
		prefix, nums, variant = curPre.Prefix, curPre.Nums, curPre.Variant
	} else {
		prefix, nums, variant = curSt.Prefix, curSt.Nums, curSt.Variant
	}
	suffixWord := ""
	if variant != "" {
		suffixWord = trailingVerRe.ReplaceAllString(strings.ReplaceAll(variant, "#", ""), "")
	}
	first := suffixWord
	if first == "" {
		first = fmt.Sprintf("%s%d.", prefix, nums[0])
	}
	tags := s.listRepoTags(ctx, registry, repo, []string{first, "beta", "rc", "latest", fmt.Sprintf("%s%d.", prefix, nums[0]+1)})
	preDigests := preChannelDigests(tags)
	calendar := nums[0] >= 1900
	stableDg := stableDigests(tags)
	var capN []int
	capSet := false
	for _, t := range tags {
		sp := ParsePinnedTag(t.name)
		if stableDg[t.digest] && sp != nil && sp.Prefix == prefix && sp.Variant == variant && len(sp.Nums) == len(nums) {
			if !capSet || cmpInts(sp.Nums, capN) > 0 {
				capN, capSet = sp.Nums, true
			}
		}
	}
	var bestStable *cand
	var bestPre *struct {
		key preKey
		tag string
		p   *PreTag
	}
	for _, t := range tags {
		n, dg := t.name, t.digest
		p := ParsePreTag(n)
		if p == nil && dg != "" && preDigests[dg] {
			// Tag trông như bản ổn định nhưng chính là bản đang ở kênh beta
			if s_ := ParsePinnedTag(n); s_ != nil && !s_.IsPre {
				word := "beta"
				for _, x := range tags {
					if _, w, ok := ChannelFormat(x.name); x.digest == dg && ok {
						word = w
						break
					}
				}
				rank, ok := preRank[word]
				if !ok {
					rank = 2
				}
				p = &PreTag{Prefix: s_.Prefix, VerStr: s_.VerStr, Nums: s_.Nums, Word: word, Rank: rank, Variant: s_.Variant,
					Label: s_.Prefix + s_.VerStr}
			}
		}
		if p != nil {
			if p.Prefix != prefix || p.Variant != variant || len(p.Nums) != len(nums) {
				continue
			}
			if !calendar && p.Nums[0] != nums[0] && p.Nums[0] != nums[0]+1 {
				continue
			}
			if curPre != nil {
				if cmpPre(preKey{p.Nums, p.Rank, p.N}, preKey{curPre.Nums, curPre.Rank, curPre.N}) < 0 {
					continue
				}
			} else if cmpInts(p.Nums, nums) <= 0 {
				continue
			}
			k := preKey{p.Nums, p.Rank, p.N}
			if bestPre == nil || cmpPre(k, bestPre.key) > 0 {
				bestPre = &struct {
					key preKey
					tag string
					p   *PreTag
				}{k, n, p}
			}
			continue
		}
		st := ParsePinnedTag(n)
		if st == nil || st.IsPre || st.Prefix != prefix || st.Variant != variant {
			continue
		}
		if len(st.Nums) != len(nums) || (!calendar && st.Nums[0] != nums[0]) {
			continue
		}
		if capSet && cmpInts(st.Nums, capN) > 0 {
			if g != nil {
				g.addPre(n)
			}
			continue
		}
		if bestStable == nil || cmpKey(st.Nums, st.Build, bestStable.nums, bestStable.build) > 0 {
			bestStable = &cand{st.Nums, st.Build, n}
		}
	}
	row := func(tag, ch, kind, ver string, current bool) jsonx.Ordered {
		return jsonx.Ordered{{Key: "tag", Val: tag}, {Key: "channel", Val: ch}, {Key: "kind", Val: kind},
			{Key: "version", Val: ver}, {Key: "current", Val: current}}
	}
	if curPre != nil {
		if bestStable == nil {
			return []jsonx.Ordered{}
		}
		preTag, preInfo := tag, curPre
		if bestPre != nil {
			preTag, preInfo = bestPre.tag, bestPre.p
		}
		return []jsonx.Ordered{row(bestStable.tag, "stable", "stable", ParsePinnedTag(bestStable.tag).VerStr, false),
			row(preTag, preInfo.Word, "pre", preInfo.Label, preTag == tag)}
	}
	if g != nil {
		g.cap, g.capSet = capN, capSet
		if bestPre != nil {
			g.addPre(bestPre.tag)
		}
	}
	if bestPre != nil && bestStable != nil && cmpInts(bestPre.key.nums, bestStable.nums) <= 0 {
		bestPre = nil
	}
	if bestPre == nil {
		return []jsonx.Ordered{}
	}
	stableTag := tag
	if bestStable != nil && cmpKey(bestStable.nums, bestStable.build, curSt.Nums, curSt.Build) > 0 {
		stableTag = bestStable.tag
	}
	return []jsonx.Ordered{row(stableTag, "stable", "stable", ParsePinnedTag(stableTag).VerStr, true),
		row(bestPre.tag, bestPre.p.Word, "pre", bestPre.p.Label, false)}
}
