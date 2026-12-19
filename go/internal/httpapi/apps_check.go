package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
	"github.com/boystyle2010/appmanager-pro/go/internal/policy"
	"github.com/boystyle2010/appmanager-pro/go/internal/registry"
)

// prefOrdered = get_app_pref() (dict theo thứ tự cột của app_prefs).
func (s *Server) prefOrdered(name string) jsonx.Ordered {
	r, _ := s.db.QueryRow1("SELECT * FROM app_prefs WHERE container_name = ?", name)
	if r == nil {
		return jsonx.Ordered{{Key: "container_name", Val: name}, {Key: "auto_update", Val: 0}, {Key: "custom_repo", Val: ""},
			{Key: "skipped_digest", Val: ""}, {Key: "policy", Val: ""}, {Key: "last_auto", Val: ""}}
	}
	out := jsonx.Ordered{}
	for _, c := range []string{"container_name", "auto_update", "custom_repo", "skipped_digest", "policy", "last_auto"} {
		if v, ok := r[c]; ok {
			out = append(out, jsonx.KV{Key: c, Val: v})
		}
	}
	return out
}

// appByName = get_app_by_name(); lỗi Docker → 500.
func (s *Server) appByName(w http.ResponseWriter, r *http.Request, name string) (*apps.App, bool) {
	a, err := s.apps.ByName(r.Context(), name)
	if err != nil {
		errorJSON(w, 500, "Internal Server Error")
		return nil, false
	}
	return a, true
}

// queryBool = tham số bool trên query của FastAPI (sai → 422).
func queryBool(w http.ResponseWriter, r *http.Request, name string) (bool, bool) {
	vals, ok := r.URL.Query()[name]
	if !ok {
		return false, true
	}
	v := vals[len(vals)-1]
	b, ok := laxBool(v)
	if !ok {
		validationError(w, []any{verr("bool_parsing", []any{"query", name}, "Input should be a valid boolean, unable to interpret input", v)})
		return false, false
	}
	return b, true
}

// queryStr = tham số chuỗi bắt buộc trên query.
func queryStr(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	vals, ok := r.URL.Query()[name]
	if !ok {
		validationError(w, []any{verr("missing", []any{"query", name}, "Field required", nil)})
		return "", false
	}
	return vals[len(vals)-1], true
}

// POST /api/updates/check
func (s *Server) apiCheckUpdates(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, 200, s.checker.CheckAll(r.Context()))
}

// POST /api/apps/{container_name}/check
func (s *Server) apiCheckOne(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	name := r.PathValue("container_name")
	before, ok := s.appByName(w, r, name)
	if !ok {
		return
	}
	if before == nil {
		errorJSON(w, 404, "App not found")
		return
	}
	cache := s.checker.CheckOne(r.Context(), name)
	info, ok := s.appByName(w, r, name)
	if !ok {
		return
	}
	if info == nil {
		info = before
	}
	detail := "up to date"
	if info.HasUpdate {
		detail = "has update"
	}
	s.audit(r, user.Str("username"), "check_update", name, detail, true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "app", Val: info.Ordered}, {Key: "has_update", Val: info.HasUpdate},
		{Key: "error", Val: cache.Str("error")}, {Key: "checked_at", Val: cache.Str("checked_at")}})
}

// GET /api/apps/{container_name}/details
func (s *Server) apiAppDetails(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	refresh, ok := queryBool(w, r, "refresh")
	if !ok {
		return
	}
	name := r.PathValue("container_name")
	if refresh {
		s.checker.CheckOne(r.Context(), name)
	}
	info, ok := s.appByName(w, r, name)
	if !ok {
		return
	}
	if info == nil {
		errorJSON(w, 404, "App not found")
		return
	}
	row, _ := s.db.QueryRow1("SELECT * FROM update_cache WHERE container_name = ?", name)
	get := func(k string) string { return row.Str(k) }
	if row == nil || row.Str("checked_at") == "" {
		res := s.checker.CheckOne(r.Context(), name)
		get = func(k string) string { return res.Str(k) }
		if a, _ := s.apps.ByName(r.Context(), name); a != nil {
			info = a
		}
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "app", Val: info.Ordered}, {Key: "changelog", Val: get("changelog")},
		{Key: "changelog_error", Val: get("error")}, {Key: "release_tag", Val: get("release_tag")},
		{Key: "release_url", Val: get("release_url")}, {Key: "published_at", Val: get("published_at")},
		{Key: "pref", Val: s.prefOrdered(name)}})
}

// GET /api/apps/{container_name}/channel-preview?tag=
func (s *Server) apiChannelPreview(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	tag, ok := queryStr(w, r, "tag")
	if !ok {
		return
	}
	name := r.PathValue("container_name")
	info, ok := s.appByName(w, r, name)
	if !ok {
		return
	}
	if info == nil {
		errorJSON(w, 404, "App not found")
		return
	}
	var ch jsonx.Ordered
	if l, ok := info.Get("channels"); ok {
		if list, ok := l.([]any); ok {
			for _, c := range list {
				if o, ok := c.(jsonx.Ordered); ok && o.Str("tag") == tag {
					ch = o
					break
				}
			}
		}
	}
	if ch == nil && s.checker.VersionTagAllowed(r.Context(), name, info.Str("image"), tag) {
		ch = jsonx.Ordered{{Key: "tag", Val: tag}, {Key: "channel", Val: "version"}, {Key: "kind", Val: "version"},
			{Key: "version", Val: registry.PinnedVersionLabel(tag)}}
	}
	if ch == nil {
		errorJSON(w, 400, "This tag is not an available version for this app.")
		return
	}
	pref := s.prefOrdered(name)
	src := strings.TrimSpace(pref.Str("custom_repo"))
	if src == "" {
		src = info.Str("source_url")
	}
	slug := registry.ExtractGitHubSlug(src, info.Str("image"), info.Str("icon"))
	out := jsonx.Ordered{{Key: "channel", Val: ch}, {Key: "changelog", Val: ""}, {Key: "release_tag", Val: ""},
		{Key: "release_url", Val: ""}, {Key: "error", Val: ""}}
	if slug == "" {
		writeJSON(w, 200, out.Set("error", "No GitHub repository known for this app."))
		return
	}
	c := s.net.Client(netx.Options{Timeout: 20 * time.Second, FollowRedirect: true})
	defer c.Close()
	ver, _ := ch.Get("version")
	kind, _ := ch.Get("kind")
	verStr := ""
	if v, ok := ver.(string); ok {
		verStr = v
	}
	gh := s.checker.FetchGitHubRelease(r.Context(), c, slug, verStr, kind == "pre")
	out = out.Set("changelog", gh.Changelog).Set("release_tag", gh.ReleaseTag).Set("release_url", gh.ReleaseURL).Set("error", gh.Error)
	writeJSON(w, 200, out)
}

// GET /api/apps/{container_name}/versions
func (s *Server) apiAppVersions(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	name := r.PathValue("container_name")
	info, ok := s.appByName(w, r, name)
	if !ok {
		return
	}
	if info == nil {
		errorJSON(w, 404, "App not found")
		return
	}
	image := strings.TrimSpace(info.Str("image"))
	if !registry.ImageTagChangeable(image) {
		errorJSON(w, 400, "The image of this app has no tag that can be changed.")
		return
	}
	data := s.checker.ListAppVersions(r.Context(), name, info.Str("image"))
	if v, ok := data.Get("tags"); ok {
		list := v.([]any)
		for i, t := range list {
			o := t.(jsonx.Ordered)
			ver := ""
			if o.Str("kind") != "channel" {
				ver = registry.PinnedVersionLabel(o.Str("tag"))
			}
			list[i] = o.Set("version", ver)
		}
	}
	writeJSON(w, 200, data.Set("app_version", info.Str("version")))
}

// GET /api/image-tags?image=
func (s *Server) apiImageTags(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	image, ok := queryStr(w, r, "image")
	if !ok {
		return
	}
	image = strings.TrimSpace(image)
	if image == "" || len([]rune(image)) > 300 || strings.IndexFunc(image, unicode.IsSpace) >= 0 {
		errorJSON(w, 400, "Invalid image reference")
		return
	}
	if strings.Contains(image, "$") {
		errorJSON(w, 400, "The image uses a variable (${...}); tags cannot be suggested.")
		return
	}
	writeJSON(w, 200, s.checker.SuggestImageTags(r.Context(), image, 3))
}

var prefSpec = []fieldSpec{{name: "auto_update", kind: kBool, nullable: true}, {name: "custom_repo", kind: kStr, nullable: true},
	{name: "skipped_digest", kind: kStr, nullable: true}, {name: "policy", kind: kDict, nullable: true}}

// jsonNumbersToFloat: số trong body (json.Number) → float64 cho policy.Normalize.
func jsonNumbersToFloat(v any) any {
	switch x := v.(type) {
	case json.Number:
		f, _ := x.Float64()
		return f
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = jsonNumbersToFloat(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = jsonNumbersToFloat(e)
		}
		return out
	}
	return v
}

// POST /api/apps/{container_name}/prefs
func (s *Server) apiSaveAppPrefs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	b, ok := readBody(w, r, prefSpec)
	if !ok {
		return
	}
	name := r.PathValue("container_name")
	var policyJSON *string
	if m, ok := b["policy"].(map[string]any); ok {
		p, err := policy.Normalize(jsonNumbersToFloat(m).(map[string]any))
		if err != nil {
			errorJSON(w, 400, err.Error())
			return
		}
		js := ""
		if !p.IsDefault() {
			js, _ = jsonx.Dumps(p.JSON(), jsonx.PyDefault)
		}
		policyJSON = &js
	}
	cur := s.prefOrdered(name)
	auto := cur.Float("auto_update")
	if v, ok := b["auto_update"].(bool); ok {
		auto = 0
		if v {
			auto = 1
		}
	}
	repo := cur.Str("custom_repo")
	if v, ok := b["custom_repo"].(string); ok {
		repo = strings.TrimSpace(v)
	}
	skip := cur.Str("skipped_digest")
	if v, ok := b["skipped_digest"].(string); ok {
		skip = strings.TrimSpace(v)
	}
	pol := cur.Str("policy")
	if policyJSON != nil {
		pol = *policyJSON
	}
	if _, err := s.db.Exec(`INSERT INTO app_prefs (container_name, auto_update, custom_repo, skipped_digest, policy, last_auto)
            VALUES (?, ?, ?, ?, ?, ?)
            ON CONFLICT(container_name) DO UPDATE SET
                auto_update = excluded.auto_update, custom_repo = excluded.custom_repo,
                skipped_digest = excluded.skipped_digest, policy = excluded.policy, last_auto = excluded.last_auto`,
		name, int64(auto), repo, skip, pol, cur.Str("last_auto")); err != nil {
		errorJSON(w, 500, "Internal Server Error")
		return
	}
	pref := s.prefOrdered(name)
	if _, ok := b["custom_repo"].(string); ok {
		s.checker.CheckOne(r.Context(), name)
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "pref", Val: pref}})
}
