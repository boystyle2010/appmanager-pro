package registry

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
)

// Checker gom các phụ thuộc (bản Python dùng biến toàn cục của module).
type Checker struct {
	DB   *db.DB
	Net  *netx.Net
	Apps *apps.Service

	checking chan struct{} // _check_lock: có phần tử = đang kiểm tra
	// OnChecked chạy sau mỗi lần kiểm tra tất cả (thông báo bản mới — đợt 3.2).
	OnChecked func()

	verMu    sync.Mutex
	verCache map[string]versionCache
}

// New tạo Checker.
func New(d *db.DB, n *netx.Net, a *apps.Service) *Checker {
	return &Checker{DB: d, Net: n, Apps: a, checking: make(chan struct{}, 1)}
}

// IsCheckRunning = is_check_running().
func (k *Checker) IsCheckRunning() bool { return len(k.checking) > 0 }

// session = token_cache + scope_key của một lần kiểm tra.
type session struct {
	c      *netx.Client
	tokens map[string]string
	scope  string
}

func newSession(c *netx.Client, registry, repo string) *session {
	return &session{c: c, tokens: map[string]string{}, scope: registry + "/" + repo}
}

var yes = true

// fetchBearerToken = _fetch_bearer_token().
func (s *session) fetchBearerToken(ctx context.Context, www, trustedHost string) (string, error) {
	p := netx.ParseWWWAuthenticate(www)
	realm := p["realm"]
	if realm == "" {
		return "", nil
	}
	if err := netx.CheckRealm(realm, trustedHost); err != nil {
		return "", err
	}
	var q [][2]string
	if p["service"] != "" {
		q = append(q, [2]string{"service", p["service"]})
	}
	if p["scope"] != "" {
		q = append(q, [2]string{"scope", p["scope"]})
	}
	r, err := s.c.Do(ctx, &netx.Request{Method: "GET", URL: netx.WithParams(realm, q), TrustHost: trustedHost})
	if err != nil {
		return "", err
	}
	if r.Status != 200 {
		return "", nil
	}
	v, err := r.JSON()
	if err != nil {
		return "", err
	}
	m, err := asMap(v)
	if err != nil {
		return "", err
	}
	if t := m["token"]; truthy(t) {
		return pyStrRaw(t), nil
	}
	if t := m["access_token"]; t != nil {
		return pyStrRaw(t), nil
	}
	return "", nil
}

// request = _registry_request(): tự xin token Bearer / dùng tài khoản Basic khi registry đòi.
func (s *session) request(ctx context.Context, u, accept, method string) (*netx.Response, error) {
	h := http.Header{"Accept": {accept}}
	if t, ok := s.tokens[s.scope]; ok {
		h.Set("Authorization", "Bearer "+t)
	}
	do := func() (*netx.Response, error) {
		return s.c.Do(ctx, &netx.Request{Method: method, URL: u, Header: h.Clone(), Follow: &yes})
	}
	r, err := do()
	if err != nil {
		return nil, err
	}
	www := r.Header.Get("Www-Authenticate")
	if r.Status == 401 && strings.HasPrefix(strings.ToLower(www), "basic") {
		// Registry riêng dùng đăng nhập Basic (vd registry:2 + htpasswd): dùng tài khoản đã lưu nếu có
		if lg := s.c.Net().LoginFor(netloc(u)); lg != nil {
			h.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(lg.Username+":"+lg.Token)))
			return do()
		}
		return r, nil
	}
	if r.Status == 401 && len(r.Header.Values("Www-Authenticate")) > 0 {
		tok, err := s.fetchBearerToken(ctx, www, netloc(u))
		if err != nil {
			return nil, err
		}
		if tok != "" {
			s.tokens[s.scope] = tok
			h.Set("Authorization", "Bearer "+tok)
			return do()
		}
	}
	return r, nil
}

func netloc(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return strings.ToLower(p.Host)
}

// remoteManifestInfo = _fetch_remote_manifest_info(): (config digest, nhãn OCI) của bản cho kiến trúc máy chủ.
func (s *session) remoteManifestInfo(ctx context.Context, registry, repo string, manifest map[string]any, archDigest string) (string, map[string]string) {
	single := manifest
	if _, ok := manifest["manifests"]; ok && archDigest != "" {
		r, err := s.request(ctx, fmt.Sprintf("https://%s/v2/%s/manifests/%s", registry, repo, archDigest), singleManifestAccept, "GET")
		if err != nil || r.Status != 200 {
			return "", map[string]string{}
		}
		v, err := r.JSON()
		if err != nil {
			return "", map[string]string{}
		}
		if single, err = asMap(v); err != nil {
			return "", map[string]string{}
		}
	}
	cfg := strings.TrimSpace(pyStr(get(single["config"], "digest")))
	if cfg == "" {
		return "", map[string]string{}
	}
	r, err := s.request(ctx, fmt.Sprintf("https://%s/v2/%s/blobs/%s", registry, repo, cfg), "*/*", "GET")
	if err != nil {
		return "", map[string]string{}
	}
	if r.Status != 200 {
		return cfg, map[string]string{}
	}
	v, err := r.JSON()
	if err != nil {
		return "", map[string]string{}
	}
	blob, err := asMap(v)
	if err != nil {
		return "", map[string]string{}
	}
	labels := map[string]string{}
	if lm, ok := get(blob["config"], "Labels").(map[string]any); ok {
		for k, x := range lm {
			labels[k] = pyStrRaw(x)
		}
	}
	return cfg, labels
}

// archDigestOf: digest của bản linux/<kiến trúc máy chủ> trong index.
func archDigestOf(manifest map[string]any) string {
	list, ok := manifest["manifests"].([]any)
	if !ok {
		return ""
	}
	arch := HostArch()
	for _, e := range list {
		p := get(e, "platform")
		if pyStrRaw(get(p, "os")) == "linux" && pyStrRaw(get(p, "architecture")) == arch {
			return pyStr(get(e, "digest"))
		}
	}
	return ""
}

var linkNextRe = regexp.MustCompile(`<([^>]+)>\s*;\s*rel="?next"?`)

// nextLink: trang kế của /tags/list (header Link).
func nextLink(registry string, r *netx.Response) string {
	m := linkNextRe.FindStringSubmatch(r.Header.Get("Link"))
	if m == nil {
		return ""
	}
	if strings.HasPrefix(m[1], "http") {
		return m[1]
	}
	return "https://" + registry + m[1]
}

// tagsOf: r.json().get("tags") or [].
func tagsOf(r *netx.Response) ([]string, error) {
	v, err := r.JSON()
	if err != nil {
		return nil, err
	}
	m, err := asMap(v)
	if err != nil {
		return nil, err
	}
	l, _ := m["tags"].([]any)
	out := make([]string, 0, len(l))
	for _, x := range l {
		out = append(out, pyStrRaw(x))
	}
	return out, nil
}

// hubPage: r.json() của API tag Docker Hub → (results, next).
func hubPage(r *netx.Response) ([]map[string]any, string, error) {
	v, err := r.JSON()
	if err != nil {
		return nil, "", err
	}
	m, err := asMap(v)
	if err != nil {
		return nil, "", err
	}
	var res []map[string]any
	if l, ok := m["results"].([]any); ok {
		for _, x := range l {
			xm, err := asMap(x)
			if err != nil {
				return nil, "", err
			}
			res = append(res, xm)
		}
	}
	return res, pyStr(m["next"]), nil
}
