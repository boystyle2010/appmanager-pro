package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/auth"
	"github.com/boystyle2010/appmanager-pro/go/internal/cfgbak"
	"github.com/boystyle2010/appmanager-pro/go/internal/config"
	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/secrets"
)

func TestSecretRecoveryRestoresAndRefusesTwoFactorBypass(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	hash := auth.HashPassword("correct-horse")
	if _, err := d.Exec("INSERT INTO users (username, password_hash, role, disabled) VALUES ('admin', ?, 'admin', 0)", hash); err != nil {
		t.Fatal(err)
	}
	box, err := secrets.NewBox()
	if err != nil {
		t.Fatal(err)
	}
	d.Secrets = box
	if err := d.SetSetting("github_token", "ghp_old"); err != nil {
		t.Fatal(err)
	}
	if err := secrets.Migrate(d); err != nil {
		t.Fatal(err)
	}
	d.Secrets = secrets.Locked{}
	sec := filepath.Join(dir, "secret")
	if err := os.Mkdir(sec, 0o700); err != nil {
		t.Fatal(err)
	}
	bak, err := cfgbak.New(d, dir).Encrypt(jsonx.Ordered{
		{Key: "accounts", Val: []any{jsonx.Ordered{
			{Key: "username", Val: "admin"}, {Key: "password_hash", Val: hash},
			{Key: "role", Val: "admin"}, {Key: "disabled", Val: int64(0)},
		}}},
		{Key: "settings", Val: jsonx.Ordered{{Key: "github_token", Val: "ghp_back"}}},
	}, "backup-pw", "test")
	if err != nil {
		t.Fatal(err)
	}
	s := recoveryServer(d, dir, sec)
	body := []byte(`{"username":"admin","password":"correct-horse","data":` + jsonString(bak) + `,"backup_password":"backup-pw"}`)
	w := httptest.NewRecorder()
	s.apiSecretRecovery(w, httptest.NewRequest(http.MethodPost, "/api/secret-recovery", bytes.NewReader(body)))
	if w.Code != 200 {
		t.Fatalf("restore %d %s", w.Code, w.Body.String())
	}
	if s.recovery != "" {
		t.Fatal("recovery mode stayed on")
	}
	if d.GetSetting("github_token", "") != "ghp_back" {
		t.Fatal("restored token did not open")
	}
	if _, err := os.Stat(filepath.Join(sec, "key")); err != nil {
		t.Fatal("restore did not create a key", err)
	}

	dir2 := t.TempDir()
	d2, err := db.Open(dir2)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if err := d2.Init(false); err != nil {
		t.Fatal(err)
	}
	sealed, err := box.SealUser("1", "totp_secret", "TOTP")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d2.Exec("INSERT INTO users (username, password_hash, role, disabled, totp_enabled, totp_secret) VALUES ('admin', ?, 'admin', 0, 1, ?)", hash, sealed); err != nil {
		t.Fatal(err)
	}
	sec2 := filepath.Join(dir2, "secret")
	if err := os.Mkdir(sec2, 0o700); err != nil {
		t.Fatal(err)
	}
	s2 := recoveryServer(d2, dir2, sec2)
	w = httptest.NewRecorder()
	s2.apiSecretRecovery(w, httptest.NewRequest(http.MethodPost, "/api/secret-recovery", bytes.NewReader(body)))
	if w.Code != http.StatusForbidden {
		t.Fatalf("2FA bypass %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(sec2, "key")); !os.IsNotExist(err) {
		t.Fatal("refused recovery created a key")
	}
}

func recoveryServer(d *db.DB, dir, sec string) *Server {
	p := auth.NewProxies("", false, nil)
	return &Server{
		cfg:      &config.Config{SecretDir: sec, DataDir: dir, Version: "test"},
		db:       d,
		proxies:  p,
		auth:     auth.New(d, p),
		cfgbak:   cfgbak.New(d, dir),
		recovery: "missing key",
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
