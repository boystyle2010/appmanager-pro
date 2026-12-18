package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Tham số mặc định của argon2-cffi PasswordHasher() — mã băm mới giống hệt bản Python (bản Python đọc được).
const (
	argonTime    = 3
	argonMemory  = 65536 // KiB
	argonThreads = 4
	argonKeyLen  = 32
	argonSaltLen = 16
)

// FIX-06: mỗi lần băm Argon2 tốn 64 MB RAM. Bản Python không giới hạn số lần băm cùng lúc → nhiều yêu cầu đăng nhập
// song song có thể làm máy nhỏ (Raspberry Pi) hết RAM. Bản Go cho tối đa 2 lần băm cùng lúc, còn lại xếp hàng.
var argonSlots = make(chan struct{}, 2)

func withSlot[T any](f func() T) T {
	argonSlots <- struct{}{}
	defer func() { <-argonSlots }()
	return f()
}

var b64 = base64.RawStdEncoding

// HashPassword = ph.hash(password): "$argon2id$v=19$m=65536,t=3,p=4$<muối>$<băm>".
func HashPassword(password string) string {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		panic(err)
	}
	key := withSlot(func() []byte {
		return argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	})
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		b64.EncodeToString(salt), b64.EncodeToString(key))
}

type argonParams struct {
	m       uint32
	t       uint32
	p       uint8
	salt    []byte
	hash    []byte
	version int
}

func parseArgon2id(encoded string) (*argonParams, error) {
	parts := strings.Split(encoded, "$")
	// "", "argon2id", "v=19", "m=..,t=..,p=..", salt, hash
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return nil, errors.New("not an argon2id hash")
	}
	ap := &argonParams{}
	v, ok := strings.CutPrefix(parts[2], "v=")
	if !ok {
		return nil, errors.New("bad version")
	}
	var err error
	if ap.version, err = strconv.Atoi(v); err != nil || ap.version != argon2.Version {
		return nil, errors.New("unsupported argon2 version")
	}
	for _, kv := range strings.Split(parts[3], ",") {
		k, val, _ := strings.Cut(kv, "=")
		n, err := strconv.ParseUint(val, 10, 32)
		if err != nil {
			return nil, errors.New("bad parameter")
		}
		switch k {
		case "m":
			ap.m = uint32(n)
		case "t":
			ap.t = uint32(n)
		case "p":
			if n == 0 || n > 255 {
				return nil, errors.New("bad parallelism")
			}
			ap.p = uint8(n)
		}
	}
	// giới hạn hợp lý: mã băm lạ không được bắt máy dùng hàng GB RAM
	if ap.m < 8 || ap.m > 1<<21 || ap.t < 1 || ap.t > 64 || ap.p == 0 {
		return nil, errors.New("argon2 parameters out of range")
	}
	if ap.salt, err = b64.DecodeString(parts[4]); err != nil {
		return nil, err
	}
	if ap.hash, err = b64.DecodeString(parts[5]); err != nil || len(ap.hash) < 4 || len(ap.hash) > 128 {
		return nil, errors.New("bad hash")
	}
	return ap, nil
}

// VerifyPassword = verify_password(): đúng mật khẩu? Mã băm hỏng / lạ → false.
func VerifyPassword(encoded, password string) bool {
	ap, err := parseArgon2id(encoded)
	if err != nil {
		return false
	}
	key := withSlot(func() []byte {
		return argon2.IDKey([]byte(password), ap.salt, ap.t, ap.m, ap.p, uint32(len(ap.hash)))
	})
	return subtle.ConstantTimeCompare(key, ap.hash) == 1
}

// dummyHash dùng khi không có tài khoản: vẫn tốn đúng thời gian băm → không dò được tên đăng nhập qua thời gian trả lời.
var dummyHash = HashPassword("amp-dummy-password-for-timing")

// VerifyDummy chạy một lần xác minh giả (luôn false).
func VerifyDummy(password string) bool { VerifyPassword(dummyHash, password); return false }
