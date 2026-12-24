package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/cfgbak"
	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/selfupdate"
)

func TestMountSeparateBind(t *testing.T) {
	text := "" +
		"1 0 8:1 / / rw - ext4 /dev/sda1 rw\n" +
		"2 1 8:1 /DATA/AppData/appmanager-pro/data /app/data rw - ext4 /dev/sda1 rw\n" +
		"3 1 8:1 /DATA/appmanager-pro-secret /app/secret rw - ext4 /dev/sda1 rw\n"
	ms := parseMountinfo(text)
	if err := mountOK(ms, "/app/secret", "/app/data"); err != nil {
		t.Fatal(err)
	}
	same := "1 0 8:1 / / rw - ext4 /dev/sda1 rw\n" +
		"2 1 8:1 /DATA/AppData/appmanager-pro/data /app/data rw - ext4 /dev/sda1 rw\n" +
		"3 1 8:1 /DATA/AppData/appmanager-pro/data /app/secret rw - ext4 /dev/sda1 rw\n"
	if err := mountOK(parseMountinfo(same), "/app/secret", "/app/data"); err == nil {
		t.Fatal("same host directory mounted twice must be refused")
	}
	if err := mountOK(parseMountinfo("1 0 8:1 / / rw - ext4 /dev/sda1 rw\n"), "/app/secret", "/app/data"); err == nil {
		t.Fatal("a directory inside the root mount must be refused")
	}
	if err := mountOK(nil, "/app/secret", "/app/data"); err == nil {
		t.Fatal("unreadable mount info must refuse")
	}
}

func TestAADAndKeyFile(t *testing.T) {
	b, err := newRing()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := b.SealSetting("github_token", "ghp_secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.OpenSetting("session_secret", sealed); err == nil {
		t.Fatal("swapped ciphertext must not open")
	}
	got, err := b.OpenSetting("github_token", sealed)
	if err != nil || got != "ghp_secret" {
		t.Fatal(got, err)
	}
	if s, err := b.SealSetting("api_tokens", "hash"); err != nil || s != "hash" {
		t.Fatal("hashes are not sealed", s, err)
	}
	if _, err := parseKeyFile(b.marshal()); err != nil {
		t.Fatal(err)
	}
	if len(b.ids[0]) != 16 {
		t.Fatalf("key id %q", b.ids[0])
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	var wg sync.WaitGroup
	errc := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := openOrCreate(path, true)
			errc <- err
		}()
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		if err != nil {
			t.Fatal(err)
		}
	}
	body, _ := os.ReadFile(path)
	if strings.Count(string(body), "\n") < 2 {
		t.Fatalf("key file overwritten or truncated: %q", body)
	}
}

func TestMigrateLeavesHashes(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	if err := d.SetSetting("github_token", "ghp_one"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetSetting("api_tokens", `[{"hash":"abc"}]`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec("INSERT INTO users (username, password_hash, totp_secret) VALUES ('a', 'argon', 'TOTP')"); err != nil {
		t.Fatal(err)
	}
	box, err := newRing()
	if err != nil {
		t.Fatal(err)
	}
	d.Secrets = box
	if err := Migrate(d); err != nil {
		t.Fatal(err)
	}
	var raw, tok, hash, totp, phase, sealed string
	_ = d.QueryRow("SELECT value FROM settings WHERE key = 'github_token'").Scan(&raw)
	_ = d.QueryRow("SELECT value FROM settings WHERE key = 'api_tokens'").Scan(&tok)
	_ = d.QueryRow("SELECT password_hash, totp_secret FROM users WHERE username = 'a'").Scan(&hash, &totp)
	_ = d.QueryRow("SELECT value FROM settings WHERE key = 'secrets_phase'").Scan(&phase)
	_ = d.QueryRow("SELECT value FROM settings WHERE key = 'secrets_sealed'").Scan(&sealed)
	if !IsSealed(raw) || IsSealed(tok) || hash != "argon" || !IsSealed(totp) {
		t.Fatalf("raw=%s tok=%s hash=%s totp=%s", raw, tok, hash, totp)
	}
	if phase != phaseScrubbed || sealed != "1" || IsSealed(phase) {
		t.Fatalf("phase %s sealed %s", phase, sealed)
	}
	if d.GetSetting("github_token", "") != "ghp_one" {
		t.Fatal("getter did not open")
	}
	u, err := d.UserByName("a")
	if err != nil || u.Str("totp_secret") != "TOTP" || u.Str("password_hash") != "argon" {
		t.Fatal(u, err)
	}
	again := raw
	if err := Migrate(d); err != nil {
		t.Fatal(err)
	}
	_ = d.QueryRow("SELECT value FROM settings WHERE key = 'github_token'").Scan(&raw)
	if raw != again {
		t.Fatal("second migrate rewrote a sealed value")
	}
	if selfupdate.DBBakFile != bakName {
		t.Fatal("bak filename drifted")
	}
}

func TestScrubBak(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	bak := filepath.Join(dir, bakName)
	body := []byte(sqliteHeader + "rest-of-plaintext-database")
	if err := os.WriteFile(bak, body, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := statFile(bak)
	if err != nil {
		t.Fatal(err)
	}
	if err := putMarkerDB(d, "secrets_phase", phaseScrubbed); err != nil {
		t.Fatal(err)
	}
	if err := putMarkerDB(d, "secrets_bak_stamp", formatStamp(st)); err != nil {
		t.Fatal(err)
	}
	gone := func() HelperLook { return HelperGone }
	os.WriteFile(filepath.Join(dir, jobName), []byte("{}"), 0o600)
	ScrubBak(dir, d, gone)
	if _, err := os.Stat(bak); err != nil {
		t.Fatal("job file present: bak must stay")
	}
	os.Remove(filepath.Join(dir, jobName))
	ScrubBak(dir, d, func() HelperLook { return HelperUnknown })
	if _, err := os.Stat(bak); err != nil {
		t.Fatal("docker unknown: bak must stay")
	}
	rewritten := append([]byte(nil), body...)
	rewritten[len(sqliteHeader)] = 'X'
	f, err := os.OpenFile(bak, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(rewritten); err != nil {
		t.Fatal(err)
	}
	f.Close()
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(bak, future, future); err != nil {
		t.Fatal(err)
	}
	ScrubBak(dir, d, gone)
	left, err := os.ReadFile(bak)
	if err != nil || string(left) != string(rewritten) {
		t.Fatalf("in-place sqlite rewrite was touched: %q %v", left, err)
	}
	zeroed := make([]byte, len(body))
	f, _ = os.OpenFile(bak, os.O_WRONLY, 0)
	_, _ = f.Write(zeroed)
	f.Close()
	later := time.Now().Add(4 * time.Second)
	_ = os.Chtimes(bak, later, later)
	ScrubBak(dir, d, gone)
	if _, err := os.Stat(bak); !os.IsNotExist(err) {
		t.Fatal("interrupted zero should be removed", err)
	}
}

func TestLoadRefusesSharedMount(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	sec := filepath.Join(dir, "secret")
	if err := os.Mkdir(sec, 0o700); err != nil {
		t.Fatal(err)
	}
	ms := parseMountinfo("1 0 8:1 / / rw - ext4 /dev/sda1 rw\n")
	if _, err := load(sec, d, ms); err == nil {
		t.Fatal("expected mount refusal")
	}
	if _, err := os.Stat(filepath.Join(sec, "key")); !os.IsNotExist(err) {
		t.Fatal("refused load must not create a key")
	}
}

func TestRestoreSealsBeforeCommit(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	box, err := newRing()
	if err != nil {
		t.Fatal(err)
	}
	d.Secrets = box
	data := jsonx.Ordered{
		{Key: "accounts", Val: []any{jsonx.Ordered{
			{Key: "username", Val: "admin"}, {Key: "password_hash", Val: "argon"},
			{Key: "role", Val: "admin"}, {Key: "disabled", Val: int64(0)},
			{Key: "totp_secret", Val: "TOTPPLAIN"},
		}}},
		{Key: "settings", Val: jsonx.Ordered{{Key: "github_token", Val: "ghp_restore"}}},
	}
	if _, err := cfgbak.New(d, dir).Restore(data, []string{"accounts", "settings"}, "backup-pw", "test"); err != nil {
		t.Fatal(err)
	}
	var token, totp, hash string
	_ = d.QueryRow("SELECT value FROM settings WHERE key = 'github_token'").Scan(&token)
	_ = d.QueryRow("SELECT totp_secret, password_hash FROM users WHERE username = 'admin'").Scan(&totp, &hash)
	if !IsSealed(token) || !IsSealed(totp) || hash != "argon" {
		t.Fatalf("token=%s totp=%s hash=%s", token, totp, hash)
	}
	if d.GetSetting("github_token", "") != "ghp_restore" {
		t.Fatal("restored token did not open")
	}
	u, err := d.UserByName("admin")
	if err != nil || u.Str("totp_secret") != "TOTPPLAIN" {
		t.Fatal(u, err)
	}
}
