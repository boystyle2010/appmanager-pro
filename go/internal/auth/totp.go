package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/url"
	"strings"
	"time"
)

// TOTP RFC 6238 (30 s, 6 số) — giống auth.py.
const (
	TOTPPeriod = 30
	TOTPDigits = 6
)

// NewTOTPSecret = base32(20 byte ngẫu nhiên) không có "=".
func NewTOTPSecret() string {
	b := make([]byte, 20)
	rand.Read(b)
	return strings.TrimRight(base32.StdEncoding.EncodeToString(b), "=")
}

func hotp(secretB32 string, counter int64) (string, bool) {
	s := strings.ToUpper(secretB32)
	if pad := len(s) % 8; pad != 0 {
		s += strings.Repeat("=", 8-pad)
	}
	key, err := base32.StdEncoding.DecodeString(s)
	if err != nil {
		return "", false
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(counter))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	d := m.Sum(nil)
	off := d[len(d)-1] & 0x0f
	code := (binary.BigEndian.Uint32(d[off:off+4]) & 0x7fffffff) % 1000000
	return fmt.Sprintf("%06d", code), true
}

func onlyDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// VerifyTOTP = verify_totp(): bước thời gian hợp lệ (>0) nếu mã đúng (lệch ±1 bước, bước phải > lastStep — chống dùng lại).
func VerifyTOTP(secretB32, code string, lastStep int64, at time.Time) int64 {
	code = onlyDigits(code)
	if len(code) != TOTPDigits || secretB32 == "" {
		return 0
	}
	step := at.Unix() / TOTPPeriod
	for _, s := range []int64{step - 1, step, step + 1} {
		if s <= lastStep {
			continue
		}
		if want, ok := hotp(secretB32, s); ok && subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return s
		}
	}
	return 0
}

// TOTPURI = totp_uri() (otpauth://… cho app xác thực).
func TOTPURI(secretB32, username string) string {
	label := strings.ReplaceAll(url.QueryEscape("AppManager Pro:"+username), "+", "%20")
	label = strings.ReplaceAll(label, "%2F", "/") // quote() của Python giữ "/"
	return fmt.Sprintf("otpauth://totp/%s?secret=%s&issuer=AppManager%%20Pro&digits=%d&period=%d", label, secretB32, TOTPDigits, TOTPPeriod)
}

// HashBackupCode = _hash_code(): sha256(mã viết hoa, bỏ "-" và khoảng trắng hai đầu).
func HashBackupCode(code string) string {
	h := sha256.Sum256([]byte(strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(code)), "-", "")))
	return hex.EncodeToString(h[:])
}

// NewBackupCodes = new_backup_codes(n): (mã cho người dùng "XXXXX-XXXXX", JSON danh sách băm để lưu).
func NewBackupCodes(n int) ([]string, string) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	codes := make([]string, n)
	hashes := make([]string, n)
	for i := range codes {
		var b strings.Builder
		for j := 0; j < 10; j++ {
			k, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
			b.WriteByte(alphabet[k.Int64()])
		}
		raw := b.String()
		codes[i] = raw[:5] + "-" + raw[5:]
		hashes[i] = HashBackupCode(codes[i])
	}
	return codes, pyJSONList(hashes)
}

// pyJSONList viết ["a", "b"] giống json.dumps (dấu cách sau dấu phẩy) để cột backup_codes giống bản Python.
func pyJSONList(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	parts := make([]string, len(items))
	for i, s := range items {
		b, _ := json.Marshal(s)
		parts[i] = string(b)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// takeBackupCode: mã dự phòng đúng → trả JSON còn lại (đã bỏ mã đó) và true.
func takeBackupCode(stored, code string) (string, bool) {
	var hashes []string
	if json.Unmarshal([]byte(stored), &hashes) != nil {
		hashes = nil
	}
	h := HashBackupCode(code)
	for i, item := range hashes {
		if subtle.ConstantTimeCompare([]byte(item), []byte(h)) == 1 {
			hashes = append(hashes[:i], hashes[i+1:]...)
			return pyJSONList(hashes), true
		}
	}
	return "", false
}
