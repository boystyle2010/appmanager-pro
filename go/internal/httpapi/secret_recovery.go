package httpapi

import (
	"context"
	"net/http"
	"os"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/auth"
	"github.com/boystyle2010/appmanager-pro/go/internal/cfgbak"
	"github.com/boystyle2010/appmanager-pro/go/internal/secrets"
)

// Khoá mất hoặc không khớp thì tiến trình vẫn nghe cổng. Đường khôi phục duy nhất là .ampbak,
// sau khi mật khẩu tài khoản đúng. Mã xác thực không kiểm được khi ô totp đang bọc mà không có khoá:
// mã dự phòng vẫn dùng được; muốn bỏ qua thì phải đặt AMP_SECRET_RECOVERY=1 trước khi khởi động.

func (s *Server) EnableRecovery(msg string, ctx context.Context) {
	s.recovery = msg
	s.life = ctx
}

func (s *Server) blockedWhileRecovering(w http.ResponseWriter, r *http.Request) bool {
	if s.recovery == "" {
		return false
	}
	if r.Method == http.MethodGet && r.URL.Path == "/" {
		redirect(w, "/secret-recovery")
		return true
	}
	if recoveryAllowed(r) {
		return false
	}
	errorJSON(w, http.StatusServiceUnavailable, s.recovery)
	return true
}

func recoveryAllowed(r *http.Request) bool {
	p := r.URL.Path
	switch {
	case r.Method == http.MethodGet && (p == "/login" || p == "/secret-recovery" || p == "/api/health" || p == "/manifest.json" || p == "/sw.js"):
		return true
	case r.Method == http.MethodGet && (strings.HasPrefix(p, "/static/") || strings.HasPrefix(p, "/assets/")):
		return true
	case r.Method == http.MethodPost && p == "/api/secret-recovery":
		return true
	default:
		return false
	}
}

func recoveryOptIn() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AMP_SECRET_RECOVERY"))) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func (s *Server) secretRecoveryPage(w http.ResponseWriter, r *http.Request) {
	if s.recovery == "" {
		redirect(w, "/")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(recoveryPage))
}

var recoverySpec = []fieldSpec{
	{name: "username", kind: kStr, required: true},
	{name: "password", kind: kStr, required: true},
	{name: "otp", kind: kStr, nullable: true, def: nil},
	{name: "data", kind: kStr, required: true},
	{name: "backup_password", kind: kStr, required: true},
}

func (s *Server) apiSecretRecovery(w http.ResponseWriter, r *http.Request) {
	if s.recovery == "" {
		errorJSON(w, http.StatusNotFound, "Not Found")
		return
	}
	s.recoverMu.Lock()
	defer s.recoverMu.Unlock()
	if s.recovery == "" {
		errorJSON(w, http.StatusConflict, "The key is already restored")
		return
	}
	b, ok := readBody(w, r, recoverySpec)
	if !ok {
		return
	}
	ip := s.proxies.ClientIP(r)
	name := strings.TrimSpace(b.str("username"))
	password := b.str("password")
	rem, unlock := s.auth.LockIP(ip)
	defer unlock()
	if rem > 0 {
		errorJSON(w, http.StatusTooManyRequests, "Too many failed attempts. Try again later.")
		return
	}
	u, err := s.db.UserByName(name)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	good := false
	if u == nil {
		auth.VerifyDummy(password)
	} else {
		good = auth.VerifyPassword(u.Str("password_hash"), password)
	}
	if !good {
		s.auth.RecordFailedAttempt(ip)
		errorJSON(w, http.StatusUnauthorized, "Invalid username or password")
		return
	}
	user := u.Str("username")
	if u.Int("disabled") != 0 {
		errorJSON(w, http.StatusForbidden, "This account is disabled. Ask an administrator.")
		return
	}
	_, data, err := cfgbak.Decrypt(b.str("data"), b.str("backup_password"))
	if err != nil {
		cfgFail(w, err)
		return
	}
	if u.Int("totp_enabled") != 0 {
		var raw string
		_ = s.db.QueryRow("SELECT totp_secret FROM users WHERE username = ?", user).Scan(&raw)
		code, _ := b["otp"].(string)
		code = strings.TrimSpace(code)
		if code != "" && s.auth.CheckSecondFactor(u, code) {
			// mã dự phòng, hoặc mã xác thực nếu bí mật còn mở được
		} else if secrets.IsSealed(raw) && recoveryOptIn() {
			// chủ máy đã bật AMP_SECRET_RECOVERY vì mã xác thực không mở được
		} else {
			if code != "" {
				s.auth.RecordFailedAttempt(ip)
			}
			if secrets.IsSealed(raw) {
				errorJSON(w, http.StatusForbidden, "The authenticator secret cannot be checked without the key file. Enter a backup code, or set AMP_SECRET_RECOVERY=1 and restart to restore with the account password.")
				return
			}
			if code == "" {
				errorJSON(w, http.StatusUnauthorized, "Two-factor code required")
				return
			}
			errorJSON(w, http.StatusUnauthorized, "Invalid two-factor code")
			return
		}
	}
	box, created, err := secrets.KeyForRestore(s.cfg.SecretDir)
	if err != nil {
		errorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	prev := s.db.Secrets
	s.db.Secrets = box
	if _, err = s.cfgbak.Restore(data, cfgbak.Sections, b.str("backup_password"), s.cfg.Version); err != nil {
		s.db.Secrets = prev
		if created {
			secrets.DiscardKey(s.cfg.SecretDir)
		}
		cfgFail(w, err)
		return
	}
	if err = secrets.BlankUnreadable(s.db); err != nil {
		errorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.db.GetSetting("session_secret", "") == "" {
		if err = s.db.RotateSessionSecret(); err != nil {
			errorJSON(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if err = secrets.Migrate(s.db); err != nil {
		errorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.auth.ClearFailedAttempts(ip)
	s.recovery = ""
	s.audit(r, user, "config_restore", "", "secret key recovery", true)
	if s.sched != nil {
		ctx := s.life
		if ctx == nil {
			ctx = context.Background()
		}
		s.startOnce.Do(func() { s.Start(ctx) })
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

const recoveryPage = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Restore the secret key</title>
<style>
body{margin:0;background:#12141a;color:#e8e6e3;font:16px/1.45 system-ui,sans-serif}
main{max-width:32rem;margin:8vh auto;padding:0 1.25rem}
h1{font-size:1.35rem;font-weight:600}
p{color:#b7b3ac}
label{display:block;margin:1rem 0 .3rem}
input{width:100%;box-sizing:border-box;padding:.55rem .7rem;border:1px solid #3a3f4b;border-radius:8px;background:#1c1f27;color:inherit}
button{margin-top:1.2rem;padding:.6rem 1rem;border:0;border-radius:8px;background:#7c6af7;color:#fff;font:inherit}
.err{color:#ffb4b4;min-height:1.4em}
</style>
</head>
<body>
<main>
<h1>The secret key is not available</h1>
<p>AppManager is up, but sealed secrets cannot be opened. Put the original key file back and restart, or restore a configuration backup (.ampbak). This replaces accounts and settings with that backup and seals them with the key on this machine.</p>
<p>If an account uses an authenticator, enter a backup code. Authenticator codes cannot be checked while the key is missing. Setting AMP_SECRET_RECOVERY=1 before restart allows the account password alone.</p>
<form id="f">
<label>Username <input name="username" autocomplete="username" required></label>
<label>Password <input name="password" type="password" autocomplete="current-password" required></label>
<label>Backup code, if the account uses an authenticator <input name="otp" autocomplete="one-time-code"></label>
<label>Configuration backup <input name="file" type="file" accept=".ampbak,text/plain" required></label>
<label>Backup password <input name="backup_password" type="password" required></label>
<p class="err" id="err"></p>
<button type="submit">Restore</button>
</form>
</main>
<script>
document.getElementById("f").onsubmit = async (ev) => {
  ev.preventDefault();
  const err = document.getElementById("err");
  err.textContent = "";
  const fd = new FormData(ev.target);
  const file = fd.get("file");
  let data = "";
  try { data = await file.text(); } catch (e) { err.textContent = "Could not read the backup file"; return; }
  const res = await fetch("/api/secret-recovery", {
    method: "POST",
    headers: {"Content-Type": "application/json"},
    body: JSON.stringify({
      username: fd.get("username"),
      password: fd.get("password"),
      otp: fd.get("otp") || "",
      data: data,
      backup_password: fd.get("backup_password")
    })
  });
  const js = await res.json().catch(() => ({}));
  if (!res.ok) { err.textContent = js.detail || "Restore failed"; return; }
  location.href = "/login";
};
</script>
</body>
</html>
`
