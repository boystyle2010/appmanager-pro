package auth

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func runPy(t *testing.T, code string, args ...string) string {
	t.Helper()
	py := os.Getenv("AMP_PY")
	if py == "" {
		t.Skip("AMP_PY not set (python with argon2-cffi / itsdangerous)")
	}
	_, f, _, _ := runtime.Caller(0)
	cmd := exec.Command(py, append([]string{"-c", code}, args...)...)
	cmd.Dir = filepath.Clean(filepath.Join(filepath.Dir(f), "..", "..", ".."))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func TestArgon2CrossCompat(t *testing.T) {
	h := HashPassword("pässword-Go")
	if !VerifyPassword(h, "pässword-Go") || VerifyPassword(h, "wrong") {
		t.Fatal("self verify")
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=4$") {
		t.Fatalf("format %s", h)
	}
	if got := runPy(t, "import sys; from argon2 import PasswordHasher as P; print(P().verify(sys.argv[1], sys.argv[2]))", h, "pässword-Go"); got != "True" {
		t.Fatalf("python could not verify Go hash: %s", got)
	}
	ph := runPy(t, "import sys; from argon2 import PasswordHasher as P; print(P().hash(sys.argv[1]))", "Py-pass word ✓")
	if !VerifyPassword(ph, "Py-pass word ✓") || VerifyPassword(ph, "Py-pass word") {
		t.Fatalf("Go could not verify Python hash %s", ph)
	}
	for _, bad := range []string{"", "$argon2i$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA", "$argon2id$v=19$m=999999999,t=3,p=4$c2FsdHNhbHQ$aGFzaGhhc2g", "plain"} {
		if VerifyPassword(bad, "x") {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestSessionCookieCrossCompat(t *testing.T) {
	now := time.Now()
	secret := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	tok := SignTimed(secret, sessionSalt, []byte(`{"u":"admin","r":true,"v":2}`), now)
	got := runPy(t, "import sys, json; from itsdangerous import URLSafeTimedSerializer as S; print(json.dumps(S(sys.argv[1], salt='appmanager-pro-auth').loads(sys.argv[2], max_age=60)))", secret, tok)
	if got != `{"u": "admin", "r": true, "v": 2}` {
		t.Fatalf("python loads: %s", got)
	}
	pyTok := runPy(t, "import sys; from itsdangerous import URLSafeTimedSerializer as S; print(S(sys.argv[1], salt='appmanager-pro-auth').dumps({'u': 'Bé', 'r': False, 'v': 1}))", secret)
	raw, err := UnsignTimed(secret, sessionSalt, pyTok, time.Minute, time.Now())
	if err != nil || string(raw) != `{"u":"Bé","r":false,"v":1}` {
		t.Fatalf("go loads python token: %s %v", raw, err)
	}
	// cùng thời điểm → cùng chuỗi từng byte với itsdangerous
	pyAt := runPy(t, "import sys, time; from unittest import mock; from itsdangerous import URLSafeTimedSerializer as S\nwith mock.patch('time.time', return_value=1766000000):\n  print(S(sys.argv[1], salt='appmanager-pro-auth').dumps({'u':'admin','r':True,'v':1}))", secret)
	if g := SignTimed(secret, sessionSalt, []byte(`{"u":"admin","r":true,"v":1}`), time.Unix(1766000000, 0)); g != pyAt {
		t.Fatalf("token differs:\n go %s\n py %s", g, pyAt)
	}
	// compressed payload from Python (long name)
	long := strings.Repeat("a", 300)
	pyLong := runPy(t, "import sys; from itsdangerous import URLSafeTimedSerializer as S; print(S(sys.argv[1], salt='appmanager-pro-auth').dumps({'u': sys.argv[2]}))", secret, long)
	if !strings.HasPrefix(pyLong, ".") {
		t.Fatal("expected compressed token")
	}
	if raw, err := UnsignTimed(secret, sessionSalt, pyLong, time.Minute, time.Now()); err != nil || !strings.Contains(string(raw), long) {
		t.Fatalf("compressed: %v", err)
	}
	// sai: sửa 1 ký tự, sai salt, sai khoá, hết hạn, thời điểm tương lai
	bad := []string{tok[:len(tok)-2] + "AA", tok + "x", "abc", ""}
	for _, b := range bad {
		if _, err := UnsignTimed(secret, sessionSalt, b, time.Minute, now); err == nil {
			t.Fatalf("accepted %q", b)
		}
	}
	if _, err := UnsignTimed(secret, "other-salt", tok, time.Minute, now); err == nil {
		t.Fatal("wrong salt accepted")
	}
	if _, err := UnsignTimed(secret+"0", sessionSalt, tok, time.Minute, now); err == nil {
		t.Fatal("wrong secret accepted")
	}
	if _, err := UnsignTimed(secret, sessionSalt, tok, time.Minute, now.Add(2*time.Minute)); err != ErrExpired {
		t.Fatalf("expired: %v", err)
	}
	if _, err := UnsignTimed(secret, sessionSalt, tok, time.Minute, now.Add(-time.Hour)); err == nil {
		t.Fatal("future token accepted")
	}
}

func TestTOTPMatchesPython(t *testing.T) {
	secret := "JBSWY3DPEHPK3PXP"
	at := time.Unix(1766000123, 0)
	py := runPy(t, "import sys; from app.core.auth import totp_now; print(totp_now(sys.argv[1], 1766000123))", secret)
	code, _ := hotp(secret, at.Unix()/30)
	if code != py {
		t.Fatalf("totp go %s py %s", code, py)
	}
	step := at.Unix() / 30
	if VerifyTOTP(secret, code, 0, at) != step || VerifyTOTP(secret, code, step, at) != 0 {
		t.Fatal("verify / replay")
	}
	prev, _ := hotp(secret, step-1)
	if VerifyTOTP(secret, prev[:3]+" "+prev[3:], 0, at) != step-1 {
		t.Fatal("±1 step with space")
	}
	old, _ := hotp(secret, step-2)
	if VerifyTOTP(secret, old, 0, at) != 0 {
		t.Fatal("2 steps old accepted")
	}
	// RFC 6238 véc-tơ (SHA1, 8 số → lấy 6 số cuối): T=59 → 94287082
	if c, _ := hotp("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", 1); c != "287082" {
		t.Fatalf("rfc vector %s", c)
	}
	uri := TOTPURI(secret, "bé/x y")
	pyURI := runPy(t, "import sys; from app.core.auth import totp_uri; print(totp_uri(sys.argv[1], sys.argv[2]))", secret, "bé/x y")
	if uri != pyURI {
		t.Fatalf("uri\n go %s\n py %s", uri, pyURI)
	}
	if HashBackupCode(" abcde-fghij ") != runPy(t, "from app.core.auth import _hash_code; print(_hash_code(' abcde-fghij '))") {
		t.Fatal("backup hash")
	}
	codes, js := NewBackupCodes(8)
	rest, ok := takeBackupCode(js, strings.ToLower(codes[3]))
	if !ok || strings.Count(rest, ",") != 6 {
		t.Fatal("take backup code")
	}
	if _, ok := takeBackupCode(rest, codes[3]); ok {
		t.Fatal("backup code reused")
	}
}
