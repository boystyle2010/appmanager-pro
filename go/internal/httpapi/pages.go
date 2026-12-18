package httpapi

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
)

// appIcons = APP_ICONS của main.py: assets/icon-<tên>.png (Cài đặt → Giao diện → Biểu tượng app).
var appIcons = []string{"violet", "pink", "emerald", "amber", "graphite"}

func (s *Server) renderHTML(w http.ResponseWriter, name string, ctx map[string]any) {
	html, err := s.tpl.Render(name, ctx)
	if err != nil {
		slog.Error("render template", "template", name, "err", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", itoa(len(html)))
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(html))
}

// redirect = RedirectResponse(url, 302) (thân rỗng).
func redirect(w http.ResponseWriter, url string) {
	w.Header().Set("Location", url)
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusFound)
}

func (s *Server) hasAdmin() bool {
	ok, err := s.db.HasAdminUser()
	if err != nil {
		slog.Error("count users", "err", err)
	}
	return ok
}

// GET / — chưa có tài khoản / chưa đăng nhập → /login (giữ ?embed=homeos / ?app= qua trang đăng nhập).
func (s *Server) dashboardPage(w http.ResponseWriter, r *http.Request) {
	if !s.hasAdmin() || s.auth.CurrentUser(r) == "" {
		u := "/login"
		if r.URL.RawQuery != "" {
			u += "?" + r.URL.RawQuery
		}
		redirect(w, u)
		return
	}
	// PWA iPhone: thanh trạng thái ĐẶC: tối → "black", sáng → "default" (theo cookie amp_theme)
	statusBar := "black"
	if c, err := r.Cookie("amp_theme"); err == nil && c.Value == "light" {
		statusBar = "default"
	}
	s.renderHTML(w, "index.html", map[string]any{"version": s.cfg.Version, "status_bar": statusBar})
}

// GET /login
func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	isSetup := !s.hasAdmin()
	if !isSetup && s.auth.CurrentUser(r) != "" {
		redirect(w, "/")
		return
	}
	s.renderHTML(w, "auth.html", map[string]any{"is_setup": isSetup, "version": s.cfg.Version})
}

// GET /sw.js — Service Worker cho Web Push (phải nằm ở gốc trang để nhận thông báo cho cả app).
func (s *Server) serviceWorker(w http.ResponseWriter, r *http.Request) {
	b, err := os.ReadFile(filepath.Join(s.cfg.WebDir, "static", "sw.js"))
	if err != nil {
		errorJSON(w, http.StatusNotFound, "Not Found")
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "no-cache")
	h.Set("Service-Worker-Allowed", "/")
	h.Set("Content-Type", "application/javascript")
	h.Set("Content-Length", itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	w.Write(b)
}

// GET /manifest.json?icon=<tên>
func (s *Server) manifest(w http.ResponseWriter, r *http.Request) {
	src := "/assets/icon.png"
	if icon := query(r, "icon"); contains(appIcons, icon) {
		src = "/assets/icon-" + icon + ".png"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": "/", "name": "AppManager Pro", "short_name": "AppManager", "start_url": "/", "scope": "/",
		"display": "standalone", "background_color": "#090f1d", "theme_color": "#090f1d",
		"icons": []any{map[string]any{"src": src, "sizes": "512x512", "type": "image/png"}},
	})
}
