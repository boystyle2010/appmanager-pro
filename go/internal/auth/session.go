package auth

import (
	"bytes"
	"compress/zlib"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

// Cookie phiên tương thích itsdangerous.URLSafeTimedSerializer(secret, salt) của bản Python:
// <base64url(JSON gọn, nén zlib nếu ngắn hơn: thêm "." đầu)>.<base64url(thời điểm)>.<base64url(HMAC-SHA1)>,
// khoá ký = sha1(salt + "signer" + secret) (django-concat). Cookie Python cấp dùng được ở Go và ngược lại.

var b64url = base64.RawURLEncoding

// ErrBadSignature / ErrExpired giống BadSignature / SignatureExpired.
var (
	ErrBadSignature = errors.New("bad signature")
	ErrExpired      = errors.New("signature expired")
)

func deriveKey(secret, salt string) []byte {
	h := sha1.Sum([]byte(salt + "signer" + secret))
	return h[:]
}

func intToBytes(n int64) []byte {
	var b []byte
	for n > 0 {
		b = append([]byte{byte(n & 0xff)}, b...)
		n >>= 8
	}
	return b
}

func bytesToInt(b []byte) int64 {
	var n int64
	for _, c := range b {
		n = n<<8 | int64(c)
	}
	return n
}

// SignTimed = URLSafeTimedSerializer.dumps(): payload là JSON đã viết sẵn (gọn, giữ thứ tự khoá như Python).
func SignTimed(secret, salt string, jsonPayload []byte, now time.Time) string {
	data := jsonPayload
	prefix := ""
	var zb bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&zb, 6)
	zw.Write(data)
	zw.Close()
	if zb.Len() < len(data)-1 {
		data = zb.Bytes()
		prefix = "."
	}
	value := prefix + b64url.EncodeToString(data) + "." + b64url.EncodeToString(intToBytes(now.Unix()))
	mac := hmac.New(sha1.New, deriveKey(secret, salt))
	mac.Write([]byte(value))
	return value + "." + b64url.EncodeToString(mac.Sum(nil))
}

// UnsignTimed = URLSafeTimedSerializer.loads(token, max_age): trả JSON gốc.
func UnsignTimed(secret, salt, token string, maxAge time.Duration, now time.Time) ([]byte, error) {
	i := strings.LastIndexByte(token, '.')
	if i < 0 {
		return nil, ErrBadSignature
	}
	value, sig := token[:i], token[i+1:]
	want := hmac.New(sha1.New, deriveKey(secret, salt))
	want.Write([]byte(value))
	got, err := b64url.DecodeString(sig)
	if err != nil || subtle.ConstantTimeCompare(got, want.Sum(nil)) != 1 {
		return nil, ErrBadSignature
	}
	j := strings.LastIndexByte(value, '.')
	if j < 0 {
		return nil, ErrBadSignature
	}
	payload, tsb := value[:j], value[j+1:]
	tsRaw, err := b64url.DecodeString(tsb)
	if err != nil {
		return nil, ErrBadSignature
	}
	age := now.Unix() - bytesToInt(tsRaw)
	if age > int64(maxAge/time.Second) {
		return nil, ErrExpired
	}
	if age < 0 { // itsdangerous: "Signature age … < 0" → BadSignature
		return nil, ErrBadSignature
	}
	compressed := strings.HasPrefix(payload, ".")
	raw, err := b64url.DecodeString(strings.TrimPrefix(payload, "."))
	if err != nil {
		return nil, ErrBadSignature
	}
	if compressed {
		zr, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, ErrBadSignature
		}
		raw, err = io.ReadAll(io.LimitReader(zr, 1<<20))
		if err != nil {
			return nil, ErrBadSignature
		}
	}
	if !json.Valid(raw) {
		return nil, ErrBadSignature
	}
	return raw, nil
}
