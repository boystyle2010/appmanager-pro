// Package secrets bọc các bí mật đọc ngược được trong SQLite (AES-256-GCM).
// Khoá nằm ngoài cây AppData. Ô đã bọc có dạng v1:<keyid>:<base64(nonce‖ciphertext‖tag)>.
// AAD là tên bảng, tên cột và khoá chính, nên không hoán ciphertext giữa hai ô được.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	blobPrefix = "v1:"
	fileMagic  = "v1"
	keyBytes   = 32
	idBytes    = 8
	gcmNonce   = 12
	gcmTag     = 16
)

// SettingKeys là các khoá settings còn giá trị gốc (không phải hash).
var SettingKeys = map[string]bool{
	"session_secret":  true,
	"github_token":    true,
	"registry_logins": true,
	"notify_channels": true,
	"oidc_config":     true,
	"homeos_link":     true,
	"webpush_vapid":   true,
	"remote_servers":  true,
}

// UserCols là cột users còn giá trị gốc. password_hash và backup_codes là hash, không bọc.
var UserCols = map[string]bool{
	"totp_secret":  true,
	"totp_pending": true,
}

// MarkerKeys không phải bí mật. Đọc bằng SQL thô, không đi qua hàm giải mã.
var MarkerKeys = map[string]bool{
	"secrets_sealed":    true,
	"secrets_phase":     true,
	"secrets_bak_stamp": true,
}

// Box giữ các khoá. Khoá đầu tiên trong file là khoá đang dùng để bọc mới.
type Box struct {
	ids  []string
	keys map[string][]byte
}

// SealSetting bọc một ô settings. Khoá không thuộc danh sách, hoặc chuỗi rỗng, giữ nguyên.
func (b *Box) SealSetting(key, plain string) (string, error) {
	if b == nil || !SettingKeys[key] || plain == "" || MarkerKeys[key] {
		return plain, nil
	}
	return b.seal("settings", "value", key, plain)
}

// OpenSetting mở một ô settings. Chưa bọc thì trả nguyên (dòng cũ).
func (b *Box) OpenSetting(key, stored string) (string, error) {
	if b == nil || !SettingKeys[key] || stored == "" || !IsSealed(stored) {
		return stored, nil
	}
	return b.open("settings", "value", key, stored)
}

// SealUser bọc totp_secret / totp_pending. id là khoá chính dạng thập phân.
func (b *Box) SealUser(id, column, plain string) (string, error) {
	if b == nil || !UserCols[column] || plain == "" {
		return plain, nil
	}
	return b.seal("users", column, id, plain)
}

// OpenUser mở một cột user. Chưa bọc thì trả nguyên.
func (b *Box) OpenUser(id, column, stored string) (string, error) {
	if b == nil || !UserCols[column] || stored == "" || !IsSealed(stored) {
		return stored, nil
	}
	return b.open("users", column, id, stored)
}

// IsSealed đúng khi giá trị đủ cấu trúc v1:<keyid 16 hex>:<base64(nonce‖ciphertext‖tag)>.
// Tiền tố v1: một mình không đủ: token plaintext như v1:hello:world vẫn là bí mật chưa bọc.
func IsSealed(stored string) bool {
	_, raw, ok := splitSealed(stored)
	if !ok {
		return false
	}
	buf, err := base64.RawStdEncoding.DecodeString(raw)
	return err == nil && len(buf) >= gcmNonce+gcmTag
}

// HasKey báo file khoá có keyid này không.
func (b *Box) HasKey(id string) bool {
	_, ok := b.keys[id]
	return ok
}

func (b *Box) seal(table, column, pk, plain string) (string, error) {
	if len(b.ids) == 0 {
		return "", errors.New("no secret key")
	}
	id := b.ids[0]
	block, err := aes.NewCipher(b.keys[id])
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	out := aead.Seal(nonce, nonce, []byte(plain), aad(table, column, pk))
	return blobPrefix + id + ":" + base64.RawStdEncoding.EncodeToString(out), nil
}

func (b *Box) open(table, column, pk, stored string) (string, error) {
	id, raw, ok := splitSealed(stored)
	if !ok {
		return "", fmt.Errorf("bad sealed value")
	}
	key, ok := b.keys[id]
	if !ok {
		return "", fmt.Errorf("secret key %s is not in the key file", id)
	}
	buf, err := base64.RawStdEncoding.DecodeString(raw)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(buf) < aead.NonceSize() {
		return "", errors.New("sealed value too short")
	}
	nonce, ct := buf[:aead.NonceSize()], buf[aead.NonceSize():]
	plain, err := aead.Open(nil, nonce, ct, aad(table, column, pk))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func aad(table, column, pk string) []byte {
	return []byte(table + "\x00" + column + "\x00" + pk)
}

func splitBlob(stored string) (id, raw string, ok bool) {
	if !strings.HasPrefix(stored, blobPrefix) {
		return "", "", false
	}
	rest := stored[len(blobPrefix):]
	i := strings.IndexByte(rest, ':')
	if i <= 0 || i == len(rest)-1 {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

func splitSealed(stored string) (id, raw string, ok bool) {
	id, raw, ok = splitBlob(stored)
	if !ok || len(id) != idBytes*2 || !onlyHex(id) {
		return "", "", false
	}
	return id, raw, true
}

// KeyID lấy keyid trong một giá trị đã bọc đúng cấu trúc. Giá trị thường → "", false.
func KeyID(stored string) (string, bool) {
	id, _, ok := splitSealed(stored)
	return id, ok
}

func newRing() (*Box, error) {
	id := make([]byte, idBytes)
	key := make([]byte, keyBytes)
	if _, err := io.ReadFull(rand.Reader, id); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	hid := hex.EncodeToString(id)
	return &Box{ids: []string{hid}, keys: map[string][]byte{hid: key}}, nil
}

// NewBox tạo một vòng khoá trong bộ nhớ, chưa ghi ra file.
func NewBox() (*Box, error) { return newRing() }

func (b *Box) marshal() string {
	var sb strings.Builder
	sb.WriteString(fileMagic)
	sb.WriteByte('\n')
	for _, id := range b.ids {
		sb.WriteString(id)
		sb.WriteByte(' ')
		sb.WriteString(base64.StdEncoding.EncodeToString(b.keys[id]))
		sb.WriteByte('\n')
	}
	return sb.String()
}

func parseKeyFile(text string) (*Box, error) {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != fileMagic {
		return nil, errors.New("secret key file must start with v1")
	}
	b := &Box{keys: map[string][]byte{}}
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		id, enc, ok := strings.Cut(line, " ")
		if !ok || len(id) != idBytes*2 || !onlyHex(id) {
			return nil, fmt.Errorf("bad secret key line")
		}
		key, err := base64.StdEncoding.DecodeString(enc)
		if err != nil || len(key) != keyBytes {
			return nil, fmt.Errorf("bad secret key line")
		}
		if _, dup := b.keys[id]; dup {
			return nil, fmt.Errorf("duplicate key id %s", id)
		}
		b.ids = append(b.ids, id)
		b.keys[id] = key
	}
	if len(b.ids) == 0 {
		return nil, errors.New("secret key file has no key")
	}
	return b, nil
}

func onlyHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil && len(s) == idBytes*2
}

// Locked là hộp không có khoá. Ô đã bọc mở ra lỗi, nên GetSetting trả mặc định
// chứ không dùng chính ciphertext làm bí mật. Không ghi bí mật mới.
type Locked struct{}

func (Locked) SealSetting(key, plain string) (string, error) {
	if SettingKeys[key] && plain != "" && !MarkerKeys[key] {
		return "", ErrKeyUnavailable
	}
	return plain, nil
}

func (Locked) OpenSetting(key, stored string) (string, error) {
	if SettingKeys[key] && IsSealed(stored) {
		return "", ErrKeyUnavailable
	}
	return stored, nil
}

func (Locked) SealUser(id, column, plain string) (string, error) {
	if UserCols[column] && plain != "" {
		return "", ErrKeyUnavailable
	}
	return plain, nil
}

func (Locked) OpenUser(id, column, stored string) (string, error) {
	if UserCols[column] && IsSealed(stored) {
		return "", ErrKeyUnavailable
	}
	return stored, nil
}
