package httpapi

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"

	"github.com/boystyle2010/appmanager-pro/go/internal/auth"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/tokens"
)

// Tài liệu API: /openapi.json + /docs. Lược đồ OpenAPI là ảnh chụp sinh từ bản Python (scripts/gen_openapi.py; test
// t_h_docs.py so từng byte với bản Python nên ảnh chụp cũ sẽ bị phát hiện) — PLAN.md mục 3.6.

//go:embed apidocs/openapi.json
var openapiRaw string

//go:embed apidocs/guide.json
var guideRaw []byte

var (
	apiDocsOnce  sync.Once
	apiDocsPaths jsonx.Ordered // paths theo thứ tự trong lược đồ
	apiDocsComps jsonx.Ordered // components.schemas
	apiGuide     [][5]string   // (method, path, english, tiếng Việt, ví dụ body)
)

func loadAPIDocs() {
	apiDocsOnce.Do(func() {
		v, err := jsonx.Loads([]byte(openapiRaw))
		if err != nil {
			panic("apidocs/openapi.json: " + err.Error())
		}
		root := v.(jsonx.Ordered)
		apiDocsPaths, _ = getOrdered(root, "paths")
		comps, _ := getOrdered(root, "components")
		apiDocsComps, _ = getOrdered(comps, "schemas")
		if err := json.Unmarshal(guideRaw, &apiGuide); err != nil {
			panic("apidocs/guide.json: " + err.Error())
		}
	})
}

func getOrdered(o jsonx.Ordered, k string) (jsonx.Ordered, bool) {
	v, _ := o.Get(k)
	r, ok := v.(jsonx.Ordered)
	return r, ok
}

// openAPIJSON = nội dung /openapi.json với phiên bản của máy này.
func (s *Server) openAPIJSON() string {
	return strings.Replace(openapiRaw, `"version":"__AMP_VERSION__"`, `"version":`+mustJSON(s.cfg.Version), 1)
}

func mustJSON(v string) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// GET /openapi.json — đăng nhập web hoặc Token (lỗi Token như mọi API: 401 / 403 / 429).
func (s *Server) openapiHandler(w http.ResponseWriter, r *http.Request) {
	if s.auth.CurrentUser(r) == "" {
		rec, err := s.tokenUser(r)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		if rec == nil {
			errorJSON(w, 401, "Unauthorized")
			return
		}
	}
	b := s.openAPIJSON()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", itoa(len(b)))
	w.WriteHeader(200)
	w.Write([]byte(b))
}

// forwardedTrusted = danh sách FORWARDED_ALLOW_IPS của uvicorn (mặc định 127.0.0.1,::1; "*" = mọi nơi):
// chỉ kết nối từ đây mới được đổi scheme bằng X-Forwarded-Proto (dùng cho địa chỉ trong ví dụ curl).
type forwardedTrusted struct {
	all      bool
	literals map[string]bool
	prefixes []netip.Prefix
}

func newForwardedTrusted(raw string) *forwardedTrusted {
	f := &forwardedTrusted{literals: map[string]bool{}}
	if strings.TrimSpace(raw) == "*" {
		f.all = true
		return f
	}
	for _, h := range strings.Split(raw, ",") {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if strings.Contains(h, "/") {
			if p, err := netip.ParsePrefix(h); err == nil {
				f.prefixes = append(f.prefixes, p.Masked())
				continue
			}
		} else if a, err := netip.ParseAddr(h); err == nil {
			f.prefixes = append(f.prefixes, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
			continue
		}
		f.literals[h] = true
	}
	return f
}

func (f *forwardedTrusted) has(host string) bool {
	if f.all {
		return true
	}
	if a, err := netip.ParseAddr(host); err == nil {
		a = a.Unmap()
		for _, p := range f.prefixes {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	return f.literals[host]
}

// baseURL = str(request.base_url).rstrip("/") của Starlette sau ProxyHeadersMiddleware của uvicorn.
func (s *Server) baseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if s.fwd.has(auth.PeerIP(r)) {
		if vs := r.Header.Values("X-Forwarded-Proto"); len(vs) > 0 {
			switch p := strings.TrimSpace(vs[len(vs)-1]); p {
			case "http", "https", "ws", "wss":
				scheme = p
			}
		}
	}
	return scheme + "://" + r.Host
}

func strList(v any) []string {
	var out []string
	if a, ok := v.([]any); ok {
		for _, x := range a {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// apiDocEntry = entry() trong api_docs của main.py.
func apiDocEntry(base, method, path, text, example string) map[string]any {
	ops, _ := getOrdered(apiDocsPaths, path)
	op, _ := getOrdered(ops, strings.ToLower(method))
	need := tokens.MinScope(method, strings.NewReplacer("{", "x", "}", "x").Replace(path))
	params := []any{}
	if ps, ok := op.Get("parameters"); ok {
		if a, ok := ps.([]any); ok {
			for _, x := range a {
				if p, ok := x.(jsonx.Ordered); ok && p.Str("in") == "query" {
					n, _ := p.Get("name")
					params = append(params, n)
				}
			}
		}
	}
	// requestBody.content["application/json"].schema.$ref → tên trong components.schemas → tên các trường
	body := []any{}
	rb, _ := getOrdered(op, "requestBody")
	content, _ := getOrdered(rb, "content")
	js, _ := getOrdered(content, "application/json")
	schema, _ := getOrdered(js, "schema")
	ref := schema.Str("$ref")
	name := ref[strings.LastIndex(ref, "/")+1:]
	comp, _ := getOrdered(apiDocsComps, name)
	props, _ := getOrdered(comp, "properties")
	for _, kv := range props {
		body = append(body, kv.Key)
	}
	curl := "curl"
	if method != "GET" {
		curl += " -X " + method
	}
	curl += ` -H "Authorization: Bearer amp_…"`
	if example != "" {
		curl += ` -H "Content-Type: application/json" -d '` + example + `'`
	}
	if text == "" {
		text = op.Str("summary")
	}
	return map[string]any{"method": method, "path": path, "text": text, "scope": need, "params": params, "body": body,
		"curl": curl + " " + base + path}
}

// GET /docs — tài liệu API gọn cho điện thoại (chỉ khi đăng nhập web).
func (s *Server) apiDocsPage(w http.ResponseWriter, r *http.Request) {
	if s.auth.CurrentUser(r) == "" {
		redirect(w, "/login")
		return
	}
	loadAPIDocs()
	pick := query(r, "lang")
	if pick == "" {
		if c, err := r.Cookie("amp_lang"); err == nil {
			pick = c.Value
		}
	}
	if pick == "" {
		al := []rune(r.Header.Get("Accept-Language"))
		if len(al) > 2 {
			al = al[:2]
		}
		pick = string(al)
	}
	lang := "en"
	if strings.HasPrefix(strings.ToLower(pick), "vi") {
		lang = "vi"
	}
	base := strings.TrimRight(s.baseURL(r), "/")
	guide := []any{}
	seen := map[string]bool{}
	for _, g := range apiGuide {
		text := g[2]
		if lang == "vi" {
			text = g[3]
		}
		guide = append(guide, apiDocEntry(base, g[0], g[1], text, g[4]))
		seen[g[0]+" "+g[1]] = true
	}
	paths := make([]string, 0, len(apiDocsPaths))
	for _, kv := range apiDocsPaths {
		paths = append(paths, kv.Key)
	}
	sort.Strings(paths)
	others := []any{}
	for _, p := range paths {
		ops, _ := getOrdered(apiDocsPaths, p)
		for _, kv := range ops {
			m := strings.ToUpper(kv.Key)
			if !seen[m+" "+p] {
				others = append(others, apiDocEntry(base, m, p, "", ""))
			}
		}
	}
	s.renderHTML(w, "api_docs.html", map[string]any{"version": s.cfg.Version, "lang": lang, "guide": guide,
		"others": others, "base": base, "embed": query(r, "embed") == "1"})
}
