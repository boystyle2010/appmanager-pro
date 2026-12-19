package registry

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
)

// PyISO = datetime.isoformat() của Python cho giờ UTC (phần micro giây bỏ khi bằng 0).
func PyISO(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond()/1000 == 0 {
		return t.Format("2006-01-02T15:04:05") + "+00:00"
	}
	return t.Format("2006-01-02T15:04:05.000000") + "+00:00"
}

// Result = một dòng update_cache (bản Python: dict result).
type Result = jsonx.Ordered

func strList(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, s := range x {
			if str, ok := s.(string); ok {
				out = append(out, str)
			}
		}
	case []string:
		out = x
	}
	return out
}

// hubVersionForDigest = _hub_version_for_digest(): tag có phiên bản trỏ cùng digest trên Docker Hub.
func (s *session) hubVersionForDigest(ctx context.Context, repo string, digests []string) string {
	want := map[string]bool{}
	for _, d := range digests {
		if d != "" {
			want[d] = true
		}
	}
	if len(want) == 0 {
		return ""
	}
	u := fmt.Sprintf("https://hub.docker.com/v2/repositories/%s/tags?page_size=100&ordering=last_updated", repo)
	var best *digestVer
	for page := 0; page < 2; page++ {
		r, err := s.c.Get(ctx, u, nil)
		if err != nil {
			return ""
		}
		if r.Status != 200 {
			break
		}
		res, next, err := hubPage(r)
		if err != nil {
			return ""
		}
		for _, t := range res {
			d, ok := t["digest"].(string)
			if !ok || !want[d] {
				continue
			}
			if p := ParsePinnedTag(pyStr(t["name"])); p != nil && !p.IsPre {
				if best == nil || cmpInts(p.Nums, best.nums) > 0 {
					best = &digestVer{p.Nums, p.Prefix + p.VerStr}
				}
			}
		}
		u = next
		if best != nil || u == "" {
			break
		}
	}
	if best == nil {
		return ""
	}
	return best.label
}

// CheckSingleApp = check_single_app(): kiểm tra một app, lưu update_cache, trả kết quả.
func (k *Checker) CheckSingleApp(ctx context.Context, app *apps.App, c *netx.Client, always bool) Result {
	name := app.Name
	pref := k.pref(name)
	prev, _ := k.DB.QueryRow1("SELECT * FROM update_cache WHERE container_name = ?", name)
	nowISO := PyISO(time.Now())
	tctx, track := netx.BeginTrack(ctx)
	result := k.checkInner(tctx, app, c, always, pref, prev, nowISO)
	track.Mu().Lock()
	hits := append([]netx.RateLimited{}, track.Hits...)
	track.Mu().Unlock()
	if len(hits) > 0 {
		// Bị giới hạn lượt gọi: KHÔNG ghi đè trạng thái đã biết bằng kết quả dở dang
		last := hits[len(hits)-1]
		msg := last.Error()
		if len(prev) > 0 {
			keep := jsonx.Ordered{}
			for _, col := range cacheColumns(prev) {
				keep = append(keep, jsonx.KV{Key: col, Val: prev[col]})
			}
			keep = keep.Set("error", msg)
			k.SaveUpdateCache(keep)
			return keep
		}
		result = result.Set("error", msg)
	}
	k.SaveUpdateCache(result)
	return result
}

func (k *Checker) pref(name string) db.Row {
	r, _ := k.DB.QueryRow1("SELECT * FROM app_prefs WHERE container_name = ?", name)
	if r == nil {
		r = db.Row{"container_name": name, "auto_update": int64(0), "custom_repo": "", "skipped_digest": "", "policy": "", "last_auto": ""}
	}
	return r
}

// cacheColumns: thứ tự cột của update_cache (như dict(sqlite3.Row)).
func cacheColumns(r db.Row) []string {
	order := []string{"container_name", "image", "local_digest", "remote_digest", "current_version", "remote_version",
		"target_tag", "has_update", "source_url", "changelog", "release_tag", "release_url", "published_at", "checked_at",
		"error", "channels", "first_seen", "first_seen_key"}
	var out []string
	for _, c := range order {
		if _, ok := r[c]; ok {
			out = append(out, c)
		}
	}
	return out
}

func (k *Checker) checkInner(ctx context.Context, app *apps.App, c *netx.Client, always bool, pref, prev db.Row, nowISO string) Result {
	name := app.Name
	imageRef := app.Str("image")
	iconURL := app.Str("icon")
	digestsAny, _ := app.Get("local_digests")
	localDigests := strList(digestsAny)
	localImageID := strings.TrimSpace(app.Str("image_id"))
	currentVersion := app.Str("version")
	if currentVersion == "" {
		currentVersion = "latest"
	}
	customRepo := strings.TrimSpace(pref.Str("custom_repo"))
	sourceURL := customRepo
	if sourceURL == "" {
		sourceURL = app.Str("source_url")
	}
	prevStr := func(k string) string {
		if always {
			return ""
		}
		return prev.Str(k)
	}
	localDigest := ""
	if len(localDigests) > 0 {
		localDigest = localDigests[0]
	}
	res := map[string]any{"container_name": name, "image": imageRef, "local_digest": localDigest, "remote_digest": "",
		"current_version": currentVersion, "remote_version": currentVersion, "target_tag": "", "has_update": 0,
		"source_url": sourceURL, "changelog": prevStr("changelog"), "release_tag": prevStr("release_tag"),
		"release_url": prevStr("release_url"), "published_at": prevStr("published_at"), "checked_at": nowISO, "error": ""}
	keys := []string{"container_name", "image", "local_digest", "remote_digest", "current_version", "remote_version",
		"target_tag", "has_update", "source_url", "changelog", "release_tag", "release_url", "published_at", "checked_at", "error", "channels"}
	str := func(k string) string { s, _ := res[k].(string); return s }

	registry, repo, tag := ParseImageRef(imageRef)
	pinned := ParsePinnedTag(tag)
	s := newSession(c, registry, repo)
	hasDigestUpdate := false
	remoteDigest := ""
	remoteLabels := map[string]string{}

	// Bước 1: digest registry (HEAD trước: Docker Hub không tính HEAD vào hạn mức) + đối chiếu config digest
	if len(localDigests) > 0 {
		err := func() error {
			mURL := fmt.Sprintf("https://%s/v2/%s/manifests/%s", registry, repo, tag)
			headDigest := ""
			if h, err := s.request(ctx, mURL, manifestAccept, "HEAD"); err == nil && h.Status == 200 {
				headDigest = strings.TrimSpace(h.Header.Get("Docker-Content-Digest"))
			}
			if headDigest != "" && contains(localDigests, headDigest) {
				res["remote_digest"], remoteDigest = headDigest, headDigest
				return nil
			}
			r, err := s.request(ctx, mURL, manifestAccept, "GET")
			if err != nil {
				return err
			}
			if r.Status != 200 {
				res["error"] = fmt.Sprintf("Registry HTTP %d", r.Status)
				return nil
			}
			top := strings.TrimSpace(r.Header.Get("Docker-Content-Digest"))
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
			arch := archDigestOf(manifest)
			remoteDigest = top
			if remoteDigest == "" {
				remoteDigest = arch
			}
			res["remote_digest"] = remoteDigest
			cands := map[string]bool{}
			for _, d := range []string{top, arch} {
				if d != "" {
					cands[d] = true
				}
			}
			differs := len(cands) > 0
			for _, d := range localDigests {
				if cands[d] {
					differs = false
				}
			}
			if differs {
				var cfg string
				cfg, remoteLabels = s.remoteManifestInfo(ctx, registry, repo, manifest, arch)
				hasDigestUpdate = !(localImageID != "" && cfg != "" && localImageID == cfg)
			}
			return nil
		}()
		if err != nil {
			res["error"] = netx.PyCut(err.Error(), 180)
		}
	} else {
		res["error"] = "Local build (no registry digest)"
	}

	// Phiên bản thật khi tag là chữ chung (latest…) / nhãn chỉ là của hệ điều hành gốc
	hubOK := registry == dockerHub
	if hubOK && (apps.GenericVersions[strings.ToLower(currentVersion)] || apps.UbuntuReleaseRe.MatchString(currentVersion)) && len(localDigests) > 0 {
		if v := s.hubVersionForDigest(ctx, repo, localDigests); v != "" {
			currentVersion = v
			res["current_version"], res["remote_version"] = v, v
		}
	}

	// Kênh phát hành
	channels := []jsonx.Ordered{}
	g := &guard{}
	var chErr error
	if _, _, ok := ChannelFormat(tag); ok {
		channels, chErr = s.detectChannels(ctx, registry, repo, tag)
	} else if pinned != nil || ParsePreTag(tag) != nil {
		channels = s.detectPinnedChannels(ctx, registry, repo, tag, g)
	}
	if chErr != nil {
		// Lỗi tạm thời → giữ danh sách kênh lần trước
		slog.Warn("channel detection failed, keeping the previous channels", "app", name, "err", chErr)
		channels = []jsonx.Ordered{}
		cur, _ := k.DB.QueryRow1("SELECT * FROM update_cache WHERE container_name = ?", name)
		raw := "[]"
		if cur != nil && cur.Str("channels") != "" {
			raw = cur.Str("channels")
		}
		if v, err := jsonx.Loads([]byte(raw)); err == nil {
			if l, ok := v.([]any); ok {
				anyCur := false
				for _, x := range l {
					if o, ok := x.(jsonx.Ordered); ok {
						t, _ := o.Get("tag")
						isCur := t == tag
						anyCur = anyCur || isCur
						channels = append(channels, append(jsonx.Ordered{}, o...).Set("current", isCur))
					}
				}
				if !anyCur {
					channels = []jsonx.Ordered{}
				}
			}
		}
	}
	chJSON, _ := jsonx.Dumps(toAny(channels), jsonx.PyDefault)
	res["channels"] = chJSON
	var curCh jsonx.Ordered
	for _, ch := range channels {
		if v, _ := ch.Get("current"); truthy(v) {
			curCh = ch
			break
		}
	}
	kindOf := func(o jsonx.Ordered) string { v, _ := o.Get("kind"); return pyStr(v) }
	onPre := (curCh != nil && kindOf(curCh) == "pre") || ParsePreTag(tag) != nil

	// Bước 2: changelog GitHub
	if slug := ExtractGitHubSlug(sourceURL, imageRef, iconURL); slug != "" {
		res["source_url"] = "https://github.com/" + slug
		prevImage := prev.Str("image")
		if prevImage == "" {
			prevImage = imageRef
		}
		if always || hasDigestUpdate || pinned != nil || onPre || str("changelog") == "" || customRepo != "" || prevImage != imageRef {
			want := ""
			if onPre {
				if curCh != nil {
					v, _ := curCh.Get("version")
					want = pyStr(v)
				}
				if want == "" {
					if p := ParsePreTag(tag); p != nil {
						want = p.Label
					}
				}
			}
			gh := k.FetchGitHubRelease(ctx, c, slug, want, onPre)
			if gh.Changelog != "" {
				res["release_tag"], res["release_url"], res["published_at"], res["changelog"] = gh.ReleaseTag, gh.ReleaseURL, gh.PublishedAt, gh.Changelog
			} else if gh.Error != "" && always {
				res["error"] = gh.Error
			}
		}
	} else if customRepo != "" && always {
		res["error"] = "Invalid GitHub URL format. Use https://github.com/owner/repo or owner/repo."
	}

	// Bước 3: phiên bản mới cho tag ghim hoặc tag chạy theo kênh
	if len(localDigests) > 0 {
		err := func() error {
			newTag, newDigest, found := "", "", false
			if pinned != nil {
				var err error
				if newTag, newDigest, found, err = s.discoverNewerPinnedTag(ctx, registry, repo, pinned, str("release_tag"), g); err != nil {
					return err
				}
			}
			if _, _, isCh := ChannelFormat(tag); !found && onPre && !isCh {
				for _, ch := range channels {
					t, _ := ch.Get("tag")
					if kindOf(ch) == "pre" && t != tag {
						newTag, newDigest, found = pyStr(t), "", true
						break
					}
				}
			}
			switch {
			case found:
				res["has_update"], res["target_tag"], res["remote_version"] = 1, newTag, newTag
				if newDigest != "" {
					res["remote_digest"] = newDigest
				}
			case hasDigestUpdate:
				res["has_update"] = 1
				realVer := apps.VersionFromLabels(remoteLabels)
				if realVer == "" && hubOK && remoteDigest != "" {
					realVer = s.hubVersionForDigest(ctx, repo, []string{remoteDigest})
				}
				if str("source_url") == "" {
					src := remoteLabels["org.opencontainers.image.source"]
					if src == "" {
						src = remoteLabels["org.opencontainers.image.url"]
					}
					if src != "" {
						res["source_url"] = src
					}
				}
				rt := str("release_tag")
				switch {
				case realVer != "" && strings.TrimLeft(realVer, "v") != strings.TrimLeft(currentVersion, "v") && !older(realVer, currentVersion):
					res["remote_version"] = realVer
				case rt != "" && !NonTagChangelogSources[rt] && strings.TrimLeft(rt, "v") != strings.TrimLeft(currentVersion, "v") && !older(rt, currentVersion):
					res["remote_version"] = rt
				case remoteDigest != "":
					res["remote_version"] = "build-" + pySlice(remoteDigest, 7, 14)
				default:
					res["remote_version"] = "New build"
				}
			}
			return nil
		}()
		if err != nil && str("error") == "" {
			res["error"] = netx.PyCut(err.Error(), 180)
		}
	}
	out := jsonx.Ordered{}
	for _, key := range keys {
		out = append(out, jsonx.KV{Key: key, Val: res[key]})
	}
	return out
}

func pySlice(s string, a, b int) string {
	r := []rune(s)
	if a > len(r) {
		return ""
	}
	if b > len(r) {
		b = len(r)
	}
	return string(r[a:b])
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func toAny(l []jsonx.Ordered) []any {
	out := make([]any, len(l))
	for i, x := range l {
		out[i] = x
	}
	return out
}

// SaveUpdateCache = save_update_cache(): giữ mốc first_seen khi vẫn là cùng bản mới.
func (k *Checker) SaveUpdateCache(item jsonx.Ordered) {
	g := func(key string) any { v, _ := item.Get(key); return v }
	s := func(key string) string { return pyStr(g(key)) }
	key := ""
	if truthy(g("has_update")) {
		key = s("remote_digest") + "|" + s("target_tag") + "|" + s("remote_version")
	}
	prev, _ := k.DB.QueryRow1("SELECT first_seen, first_seen_key FROM update_cache WHERE container_name = ?", s("container_name"))
	firstSeen := ""
	switch {
	case key == "":
	case prev != nil && prev.Str("first_seen_key") == key && prev.Str("first_seen") != "":
		firstSeen = prev.Str("first_seen")
	default:
		firstSeen = time.Now().UTC().Format("2006-01-02T15:04:05") + "+00:00"
	}
	val := func(key string) any {
		v, ok := item.Get(key)
		if !ok {
			return ""
		}
		return v
	}
	_, err := k.DB.Exec(`INSERT INTO update_cache (
                container_name, image, local_digest, remote_digest,
                current_version, remote_version, target_tag, has_update, source_url,
                changelog, release_tag, release_url, published_at, checked_at, error, channels,
                first_seen, first_seen_key
            ) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
            ON CONFLICT(container_name) DO UPDATE SET
                image = excluded.image, local_digest = excluded.local_digest, remote_digest = excluded.remote_digest,
                current_version = excluded.current_version, remote_version = excluded.remote_version,
                target_tag = excluded.target_tag, has_update = excluded.has_update, source_url = excluded.source_url,
                changelog = excluded.changelog, release_tag = excluded.release_tag, release_url = excluded.release_url,
                published_at = excluded.published_at, checked_at = excluded.checked_at, error = excluded.error,
                channels = excluded.channels, first_seen = excluded.first_seen, first_seen_key = excluded.first_seen_key`,
		val("container_name"), val("image"), val("local_digest"), val("remote_digest"), val("current_version"),
		val("remote_version"), val("target_tag"), val("has_update"), val("source_url"), val("changelog"), val("release_tag"),
		val("release_url"), val("published_at"), val("checked_at"), val("error"), val("channels"), firstSeen, key)
	if err != nil {
		slog.Error("save update cache", "err", err)
	}
}

// CheckAll = check_all_updates(). Thông báo bản mới (notify.on_updates_found) → đợt 3.2.
func (k *Checker) CheckAll(ctx context.Context) jsonx.Ordered {
	select {
	case k.checking <- struct{}{}:
	default:
		return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "already_running", Val: true}}
	}
	defer func() { <-k.checking }()
	list, err := k.Apps.ListAll(ctx, false)
	if err != nil {
		return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "error", Val: err.Error()}}
	}
	c := k.Net.Client(netx.Options{})
	defer c.Close()
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	var mu sync.Mutex
	found := 0
	for _, a := range list.Apps {
		wg.Add(1)
		go func(a *apps.App) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			defer func() { _ = recover() }()
			r := k.CheckSingleApp(ctx, a, c, false)
			if v, _ := r.Get("has_update"); fmt.Sprint(v) == "1" {
				mu.Lock()
				found++
				mu.Unlock()
			}
		}(a)
	}
	wg.Wait()
	if k.OnChecked != nil {
		k.OnChecked()
	}
	return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "checked", Val: len(list.Apps)}, {Key: "updates_found", Val: found},
		{Key: "checked_at", Val: PyISO(time.Now())}}
}

// CheckOne = check_one_app_by_name(): nil nếu không có app tên đó.
func (k *Checker) CheckOne(ctx context.Context, name string) Result {
	list, err := k.Apps.ListAll(ctx, true)
	if err != nil {
		return nil
	}
	for _, a := range list.Apps {
		if a.Name == name {
			c := k.Net.Client(netx.Options{})
			defer c.Close()
			return k.CheckSingleApp(ctx, a, c, true)
		}
	}
	return nil
}
