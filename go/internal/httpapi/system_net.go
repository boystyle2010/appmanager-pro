package httpapi

import (
	"net/http"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// GET /api/system/api-status — tình trạng giới hạn API từng nguồn + tài khoản registry (không có Token).
func (s *Server) apiNetStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	logins := []any{}
	for _, l := range s.net.Logins() {
		logins = append(logins, jsonx.Ordered{{Key: "registry", Val: l.Registry}, {Key: "username", Val: l.Username}})
	}
	sources := []any{}
	for _, x := range s.net.Status() {
		sources = append(sources, x)
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "sources", Val: sources}, {Key: "logins", Val: logins}})
}

var registryLoginSpec = []fieldSpec{{name: "registry", kind: kStr, required: true}, {name: "username", kind: kStr, def: ""},
	{name: "token", kind: kStr, def: ""}}

// POST /api/system/registry-logins
func (s *Server) apiRegistryLoginSave(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, registryLoginSpec)
	if !ok {
		return
	}
	reg := strings.ToLower(strings.TrimSpace(b.str("registry")))
	username, token := strings.TrimSpace(b.str("username")), strings.TrimSpace(b.str("token"))
	if reg == "" || strings.ContainsAny(reg, "/ ") || len([]rune(reg)) > 200 || username == "" || token == "" {
		errorJSON(w, 400, "Registry, username and token are required")
		return
	}
	ok, msg := s.net.TestLogin(r.Context(), reg, username, token)
	s.audit(r, user.Str("username"), "registry_login", reg, msg, ok)
	if !ok {
		errorJSON(w, 400, msg)
		return
	}
	if err := s.net.SaveLogin(reg, b.str("username"), b.str("token")); err != nil {
		errorJSON(w, 500, "Internal Server Error")
		return
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "message", Val: msg}})
}

// POST /api/system/registry-logins/delete
func (s *Server) apiRegistryLoginDelete(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, registryLoginSpec)
	if !ok {
		return
	}
	if err := s.net.DeleteLogin(b.str("registry")); err != nil {
		errorJSON(w, 500, "Internal Server Error")
		return
	}
	s.audit(r, user.Str("username"), "registry_logout", strings.ToLower(strings.TrimSpace(b.str("registry"))), "", true)
	writeJSON(w, 200, map[string]any{"ok": true})
}

var sourceSpec = []fieldSpec{{name: "source", kind: kStr, def: ""}}

// POST /api/system/api-status/resume — bỏ tạm dừng một nguồn.
func (s *Server) apiNetResume(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, sourceSpec)
	if !ok {
		return
	}
	s.net.ClearBlock(b.str("source"))
	s.audit(r, user.Str("username"), "api_resume", b.str("source"), "", true)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// POST /api/system/api-cache/clear
func (s *Server) apiNetCacheClear(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	n := s.net.ClearCache()
	s.audit(r, user.Str("username"), "api_cache_clear", "", itoa(n), true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "cleared", Val: n}})
}
