package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/auth"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/tokens"
)

// tokenUser = auth.token_user(): (nil, nil) = request không có Token. IP đang bị khoá → 429; Token sai → 401
// (tính vào khoá IP như đăng nhập sai, kèm WWW-Authenticate: Bearer); không đủ quyền / sai IP → 403.
func (s *Server) tokenUser(r *http.Request) (jsonx.Ordered, error) {
	tok := bearer(r)
	if tok == "" {
		return nil, nil
	}
	ip := s.proxies.ClientIP(r)
	if wait := s.auth.IPLocked(ip); wait > 0 {
		e := auth.Errf(429, fmt.Sprintf("Too many failed attempts from %s; try again in %d min", ip, wait/60+1))
		e.Header = http.Header{"Retry-After": {strconv.Itoa(wait)}}
		return nil, e
	}
	rec, terr := s.tokens.Verify(tok, ip, r.Method, r.URL.Path)
	if terr != nil {
		e := auth.Errf(terr.Status, terr.Detail)
		if terr.Status == 401 {
			s.auth.RecordFailedAttempt(ip)
			e.Header = http.Header{"Www-Authenticate": {"Bearer"}}
		}
		return nil, e
	}
	return rec, nil
}

// GET /api/tokens
func (s *Server) apiTokensList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "tokens", Val: s.tokens.List()}, {Key: "scopes", Val: tokens.Scopes}})
}

var tokenCreateSpec = []fieldSpec{{name: "name", kind: kStr, required: true}, {name: "scope", kind: kStr, def: "read"},
	{name: "days", kind: kInt, def: int64(0)}, {name: "ips", kind: kStr, def: ""}}

// POST /api/tokens — Token thô chỉ trả về 1 lần.
func (s *Server) apiTokensCreate(w http.ResponseWriter, r *http.Request) {
	me, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, tokenCreateSpec)
	if !ok {
		return
	}
	user := me.Str("username")
	rec, plain, err := s.tokens.Create(b.str("name"), b.str("scope"), b.integer("days"), b.str("ips"), user)
	if err != nil {
		errorJSON(w, 400, err.Error()) // ValueError → 400 như bản Python
		return
	}
	var ips []string
	if v, _ := rec.Get("ips"); v != nil {
		for _, x := range v.([]any) {
			ips = append(ips, fmt.Sprint(x))
		}
	}
	detail := fmt.Sprintf("%s, days=%d, ips=%s", rec.Str("scope"), b.integer("days"), strings.Join(ips, ","))
	s.audit(r, user, "token_create", rec.Str("name"), pyTrunc(detail, 300), true)
	if s.OnSecurity != nil {
		s.OnSecurity("sec_token_new", map[string]any{"name": rec.Str("name"), "scope": rec.Str("scope"), "user": user,
			"ip": s.proxies.ClientIP(r), "token": rec.Str("name")})
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "token", Val: plain}, {Key: "info", Val: rec}})
}

var tokenDeleteSpec = []fieldSpec{{name: "id", kind: kStr, required: true}}

// POST /api/tokens/delete
func (s *Server) apiTokensDelete(w http.ResponseWriter, r *http.Request) {
	me, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, tokenDeleteSpec)
	if !ok {
		return
	}
	rec := s.tokens.Delete(b.str("id"))
	if rec == nil {
		errorJSON(w, 404, "Token not found")
		return
	}
	s.audit(r, me.Str("username"), "token_delete", rec.Str("name"), "", true)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// AppsSummary = list_all_apps(False) rút gọn cho /api/health — gắn ở đợt 2 (Docker). nil → "degraded".
type AppsSummary struct {
	Summary     any
	LastChecked string
	Updates     []string
}

// GET /api/health — công khai {"status":"ok"}; có Token / phiên thêm phiên bản + tóm tắt app.
func (s *Server) apiHealth(w http.ResponseWriter, r *http.Request) {
	out := jsonx.Ordered{{Key: "status", Val: "ok"}}
	rec, err := s.tokenUser(r)
	authed := err == nil && rec != nil
	if !authed && err == nil {
		authed = s.auth.CurrentUser(r) != ""
	}
	if authed {
		out = append(out, jsonx.KV{Key: "version", Val: s.cfg.Version})
		if rec != nil {
			out = append(out, jsonx.KV{Key: "token_scope", Val: rec.Str("scope")})
		}
		var sum *AppsSummary
		var aerr error = fmt.Errorf("Docker is not available in this build yet")
		if s.Apps != nil {
			sum, aerr = s.Apps()
		}
		if aerr == nil {
			ups := sum.Updates
			if len(ups) > 100 {
				ups = ups[:100]
			}
			if ups == nil {
				ups = []string{}
			}
			out = append(out, jsonx.KV{Key: "apps", Val: sum.Summary}, jsonx.KV{Key: "last_checked", Val: sum.LastChecked},
				jsonx.KV{Key: "updates", Val: ups})
		} else {
			out = out.Set("status", "degraded")
			out = append(out, jsonx.KV{Key: "error", Val: "Docker: " + pyTrunc(aerr.Error(), 200)})
		}
	}
	writeJSON(w, 200, out)
}

// pyTrunc = s[:n] của Python (theo ký tự).
func pyTrunc(s string, n int) string {
	rs := []rune(s)
	if len(rs) > n {
		return string(rs[:n])
	}
	return s
}
