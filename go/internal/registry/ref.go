// Package registry = app/core/registry_checker.py: so digest registry (HEAD trước để không tốn hạn mức Docker Hub),
// tag ghim / kênh phát hành / biến thể, gợi ý tag, changelog GitHub (lọc checksum), kiểm tra bản mới từng app.
package registry

import (
	"math"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/policy"
)

const (
	manifestAccept = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, " +
		"application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"
	singleManifestAccept = "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"
	dockerHub            = "registry-1.docker.io"
)

var (
	pinnedTagRe  = regexp.MustCompile(`^((?:[a-z]+-)?v?)(\d+(?:\.\d+)+)(-[a-zA-Z0-9._-]+)?$`)
	prereleaseRe = regexp.MustCompile(`(?i)(alpha|beta|rc\d*|dev|nightly|canary|pre|test|snapshot)`)
	digitsRe     = regexp.MustCompile(`\d+`)
	preTagRe     = regexp.MustCompile(`(?i)^((?:[a-z]+-)?v?)(\d+(?:\.\d+)+)[-.]?((alpha|beta|rc|pre|preview|next)[.-]?(\d*))(-[a-z0-9._-]+)?$`)
)

// NonTagChangelogSources = NON_TAG_CHANGELOG_SOURCES.
var NonTagChangelogSources = map[string]bool{"CHANGELOG.md": true, "changelog.md": true, "HISTORY.md": true, "RELEASES.md": true,
	"RELEASE_NOTES": true, "RELEASE_NOTES.md": true, "CHANGES.md": true, "NEWS": true, "Commits": true}

// KnownImageRepos = KNOWN_IMAGE_REPOS.
var KnownImageRepos = map[string]string{
	"library/php": "php/php-src", "library/nginx": "nginx/nginx", "library/redis": "redis/redis",
	"library/postgres": "postgres/postgres", "library/mariadb": "MariaDB/server", "library/mysql": "mysql/mysql-server",
	"library/mongo": "mongodb/mongo", "library/caddy": "caddyserver/caddy", "library/traefik": "traefik/traefik",
	"portainer/portainer-ce": "portainer/portainer", "cloudflare/cloudflared": "cloudflare/cloudflared",
	"filebrowser/filebrowser": "filebrowser/filebrowser", "nicolargo/glances": "nicolargo/glances",
	"henrygd/beszel": "henrygd/beszel", "koush/scrypted": "koush/scrypted", "zwavejs/zwave-js-ui": "zwave-js/zwave-js-ui",
	"louislam/uptime-kuma": "louislam/uptime-kuma", "syncthing/syncthing": "syncthing/syncthing",
	"linuxserver/syncthing": "syncthing/syncthing",
}

// HostArch = _host_arch().
func HostArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "amd64"
	case "arm64":
		return "arm64"
	case "arm":
		return "arm"
	}
	return "amd64"
}

// ParseImageRef = parse_image_ref(): (registry, repo, tag).
func ParseImageRef(imageRef string) (string, string, string) {
	ref := strings.TrimSpace(imageRef)
	if i := strings.Index(ref, "@sha256:"); i >= 0 {
		ref = ref[:i]
	}
	lastSlash := strings.LastIndex(ref, "/")
	lastColon := strings.LastIndex(ref, ":")
	namePart, tag := ref, "latest"
	if lastColon > lastSlash {
		namePart, tag = ref[:lastColon], ref[lastColon+1:]
	}
	parts := strings.Split(namePart, "/")
	if len(parts) == 1 {
		return dockerHub, "library/" + parts[0], tag
	}
	first := parts[0]
	if strings.Contains(first, ".") || strings.Contains(first, ":") || first == "localhost" {
		reg := first
		if first == "docker.io" || first == "index.docker.io" {
			reg = dockerHub
		}
		repo := strings.Join(parts[1:], "/")
		if reg == dockerHub && !strings.Contains(repo, "/") {
			repo = "library/" + repo
		}
		return reg, repo, tag
	}
	return dockerHub, namePart, tag
}

// atoi = int() của Python cho chuỗi số (số quá dài → rất lớn).
func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return math.MaxInt
	}
	return n
}

func ints(s []string) []int {
	out := make([]int, len(s))
	for i, x := range s {
		out[i] = atoi(x)
	}
	return out
}

// cmpInts so 2 tuple số như Python.
func cmpInts(a, b []int) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	}
	return 0
}

// cmpKey so (nums, build) — khoá sắp xếp 2 tầng.
func cmpKey(a1, a2, b1, b2 []int) int {
	if c := cmpInts(a1, b1); c != 0 {
		return c
	}
	return cmpInts(a2, b2)
}

// Pinned = kết quả _parse_pinned_tag().
type Pinned struct {
	Prefix, VerStr, Suffix, Variant string
	Nums, Build                     []int
	IsPre, MajorOnly                bool
}

// ParsePinnedTag = _parse_pinned_tag().
func ParsePinnedTag(tag string) *Pinned {
	m := pinnedTagRe.FindStringSubmatch(strings.TrimSpace(tag))
	if m == nil {
		return nil
	}
	suffix := m[3]
	return &Pinned{
		Prefix: m[1], VerStr: m[2], Suffix: suffix, Nums: ints(strings.Split(m[2], ".")),
		Variant: digitsRe.ReplaceAllString(strings.ToLower(suffix), "#"),
		Build:   ints(digitsRe.FindAllString(suffix, -1)),
		IsPre:   prereleaseRe.MatchString(suffix),
	}
}

// sameLine = _same_line().
func sameLine(cur, cand *Pinned) bool {
	if cand.Prefix != cur.Prefix || cand.Variant != cur.Variant || len(cand.Nums) != len(cur.Nums) {
		return false
	}
	if cand.IsPre && !cur.IsPre {
		return false
	}
	if cur.Nums[0] < 1900 && cand.Nums[0] != cur.Nums[0] {
		return false
	}
	return cmpKey(cand.Nums, cand.Build, cur.Nums, cur.Build) > 0
}

// ---- kênh phát hành

// StableChannels / PreChannels = STABLE_CHANNELS / PRE_CHANNELS.
var (
	StableChannels = []string{"latest", "stable", "release", "lts"}
	PreChannels    = []string{"beta", "next", "rc", "preview", "testing", "edge", "unstable", "nightly", "dev", "develop", "canary"}
	channelWords   = append(append([]string{}, StableChannels...), PreChannels...)
)

func isStable(w string) bool {
	for _, x := range StableChannels {
		if x == w {
			return true
		}
	}
	return false
}

func isChannelWord(w string) bool {
	for _, x := range channelWords {
		if x == w {
			return true
		}
	}
	return false
}

// ChannelFormat = channel_format(): tag kênh → (mẫu, kênh); ok=false với tag phiên bản / tag khác.
func ChannelFormat(tag string) (string, string, bool) {
	t := strings.TrimSpace(tag)
	for _, w := range channelWords {
		switch {
		case t == w:
			return "{}", w, true
		case strings.HasPrefix(t, w+"-"):
			return "{}" + t[len(w):], w, true
		case strings.HasSuffix(t, "-"+w):
			return t[:len(t)-len(w)] + "{}", w, true
		}
	}
	return "", "", false
}

func channelKind(w string) string {
	if isStable(w) {
		return "stable"
	}
	return "pre"
}

var preRank = map[string]int{"alpha": 0, "pre": 1, "preview": 1, "next": 1, "beta": 2, "rc": 3}

// PreTag = kết quả _parse_pre_tag().
type PreTag struct {
	Prefix, VerStr, Word, Variant, Label string
	Nums                                 []int
	Rank, N                              int
}

// ParsePreTag = _parse_pre_tag().
func ParsePreTag(tag string) *PreTag {
	t := strings.TrimSpace(tag)
	m := preTagRe.FindStringSubmatch(t)
	if m == nil {
		return nil
	}
	word := strings.ToLower(m[4])
	n := 0
	if m[5] != "" {
		n = atoi(m[5])
	}
	// label = tag[len(g1):len(tag)-len(g6)] — theo tag GỐC (chưa strip) như Python
	end := len(tag) - len(m[6])
	start := len(m[1])
	label := ""
	if start <= end && end <= len(tag) {
		label = tag[start:end]
	}
	return &PreTag{Prefix: m[1], VerStr: m[2], Nums: ints(strings.Split(m[2], ".")), Word: word, Rank: preRank[word], N: n,
		Variant: digitsRe.ReplaceAllString(strings.ToLower(m[6]), "#"), Label: label}
}

// older = _older(): candidate rõ ràng cũ hơn current.
func older(candidate, current string) bool {
	a, ok1 := policy.VersionParts(candidate)
	b, ok2 := policy.VersionParts(current)
	return ok1 && ok2 && cmpInts(a[:], b[:]) < 0
}

// PinnedVersionLabel = pinned_version_label().
func PinnedVersionLabel(tag string) string {
	if p := ParsePinnedTag(tag); p != nil {
		return p.VerStr
	}
	return ""
}
