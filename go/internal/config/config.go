// Package config đọc cấu hình từ biến môi trường — CÙNG tên và mặc định với bản Python
// (APP_DATA_DIR, TRUSTED_PROXIES, EMBED_ORIGINS, RESET_AUTH, ALLOWED_ORIGINS, …).
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Config là toàn bộ cấu hình lúc khởi động. Đọc một lần trong main rồi truyền xuống.
type Config struct {
	DataDir        string   // APP_DATA_DIR (mặc định /app/data)
	SecretDir      string   // APP_SECRET_DIR (mặc định /app/secret) — mount riêng, ngoài AppData
	WebDir         string   // thư mục chứa templates/ + static/ (AMP_WEB_DIR; mặc định tự dò: ./app hoặc /app/app)
	AssetsDir      string   // assets/ (icon PWA), cạnh WebDir
	Listen         string   // AMP_LISTEN (mặc định :8000 — giống CMD uvicorn của image Python)
	Version        string   // APP_VERSION (ldflags, hoặc đọc từ app/core/docker_client.py khi chạy chung repo)
	TrustedProxies string   // TRUSTED_PROXIES (thô; auth phân tích)
	TrustCFIP      bool     // TRUST_CF_CONNECTING_IP
	AllowedOrigins []string // ALLOWED_ORIGINS
	EmbedOrigins   []string // EMBED_ORIGINS (đã lọc hợp lệ)
	ResetAuth      bool     // RESET_AUTH
	CasaOSAppsDir  string   // CASAOS_APPS_DIR
	AppDataDir     string   // APPDATA_DIR
	TZ             string   // TZ (chỉ để log; Go tự đọc TZ qua time.Local)
}

// Version được gắn lúc build: -ldflags "-X github.com/boystyle2010/appmanager-pro/go/internal/config.Version=0.35.13".
// Commit / Built là git sha ngắn và giờ dựng (trang Giới thiệu). Để trống khi chạy từ mã nguồn.
var (
	Version = ""
	Commit  = ""
	Built   = ""
)

var embedOriginRe = regexp.MustCompile(`^https?://[A-Za-z0-9.\-]+(:\d{1,5})?$`)
var appVersionRe = regexp.MustCompile(`(?m)^APP_VERSION\s*=\s*"([^"]+)"`)

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

func isTrue(key string) bool { return strings.ToLower(env(key, "false")) == "true" }

// Load đọc cấu hình. Lỗi chỉ khi không tìm được giao diện (templates) — thiếu thì không chạy được trang nào.
func Load() (*Config, error) {
	c := &Config{
		DataDir:        env("APP_DATA_DIR", "/app/data"),
		SecretDir:      env("APP_SECRET_DIR", "/app/secret"),
		Listen:         env("AMP_LISTEN", ":8000"),
		TrustedProxies: os.Getenv("TRUSTED_PROXIES"),
		TrustCFIP:      isTrue("TRUST_CF_CONNECTING_IP"),
		ResetAuth:      isTrue("RESET_AUTH"),
		CasaOSAppsDir:  env("CASAOS_APPS_DIR", "/var/lib/casaos/apps"),
		AppDataDir:     env("APPDATA_DIR", "/DATA/AppData"),
		TZ:             os.Getenv("TZ"),
	}
	for _, h := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		if h = strings.TrimSpace(h); h != "" {
			c.AllowedOrigins = append(c.AllowedOrigins, h)
		}
	}
	for _, o := range strings.Split(os.Getenv("EMBED_ORIGINS"), ",") {
		o = strings.TrimRight(strings.TrimSpace(o), "/")
		if embedOriginRe.MatchString(o) {
			c.EmbedOrigins = append(c.EmbedOrigins, o)
		}
	}
	web, err := findWebDir(os.Getenv("AMP_WEB_DIR"))
	if err != nil {
		return nil, err
	}
	c.WebDir = web
	c.AssetsDir = filepath.Join(filepath.Dir(web), "assets")
	c.Version = Version
	if c.Version == "" {
		// Chạy chung repo với bản Python (tới đợt 5): số phiên bản do bot quản lý trong docker_client.py
		if b, err := os.ReadFile(filepath.Join(web, "core", "docker_client.py")); err == nil {
			if m := appVersionRe.FindSubmatch(b); m != nil {
				c.Version = string(m[1])
			}
		}
	}
	if c.Version == "" {
		c.Version = "0.0.0-dev"
	}
	return c, nil
}

func findWebDir(explicit string) (string, error) {
	cands := []string{explicit}
	if explicit == "" {
		cands = []string{"app", "../app", "/app/app"}
		if exe, err := os.Executable(); err == nil {
			d := filepath.Dir(exe)
			cands = append(cands, filepath.Join(d, "app"), filepath.Join(d, "..", "app"), filepath.Join(d, "..", "..", "app"))
		}
	}
	for _, d := range cands {
		if d == "" {
			continue
		}
		if st, err := os.Stat(filepath.Join(d, "templates", "index.html")); err == nil && !st.IsDir() {
			abs, err := filepath.Abs(d)
			if err != nil {
				return "", err
			}
			return abs, nil
		}
	}
	if explicit != "" {
		return "", fmt.Errorf("AMP_WEB_DIR=%s: templates/index.html not found", explicit)
	}
	return "", errors.New("web files not found (set AMP_WEB_DIR to the folder that holds templates/ and static/)")
}

// EnsureDataDir tạo thư mục dữ liệu (giống DATA_DIR.mkdir(parents=True)) và kiểm tra ghi được.
func (c *Config) EnsureDataDir() error {
	if err := os.MkdirAll(c.DataDir, 0o755); err != nil {
		return fmt.Errorf("cannot create data folder %s: %w", c.DataDir, err)
	}
	f, err := os.CreateTemp(c.DataDir, ".amp-write-test-*")
	if err != nil {
		return fmt.Errorf("data folder %s is not writable: %w", c.DataDir, err)
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return nil
}
