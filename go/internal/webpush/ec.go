// Package webpush = webpush.py + ec256.py: Web Push (RFC 8291 aes128gcm + VAPID RFC 8292).
// P-256 dùng thư viện chuẩn (crypto/ecdh kiểm tra điểm trên đường cong); chữ ký ES256 tất định RFC 6979 + low-s
// giống hệt bản Python (cùng khoá + cùng nội dung → cùng chữ ký từng byte).
package webpush

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"math/big"
)

var (
	curveN, _ = new(big.Int).SetString("FFFFFFFF00000000FFFFFFFFFFFFFFFFBCE6FAADA7179E84F3B9CAC2FC632551", 16)
	halfN     = new(big.Int).Rsh(curveN, 1)
)

func be32(x *big.Int) []byte {
	b := make([]byte, 32)
	return x.FillBytes(b)
}

// privKey dựng khoá ecdh từ số d (1 ≤ d < N).
func privKey(d *big.Int) (*ecdh.PrivateKey, error) {
	if d.Sign() <= 0 || d.Cmp(curveN) >= 0 {
		return nil, errors.New("invalid private key")
	}
	return ecdh.P256().NewPrivateKey(be32(d))
}

// Keypair = ec256.keypair(): (d, khoá công khai 65 byte 0x04||X||Y).
func Keypair() (*big.Int, []byte, error) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	return new(big.Int).SetBytes(k.Bytes()), k.PublicKey().Bytes(), nil
}

// PublicFromPrivate = ec256.public_from_private(d).
func PublicFromPrivate(d *big.Int) ([]byte, error) {
	k, err := privKey(d)
	if err != nil {
		return nil, err
	}
	return k.PublicKey().Bytes(), nil
}

// DecodePoint = ec256.decode_point(): điểm không nén 65 byte, phải nằm trên đường cong.
func DecodePoint(raw []byte) error {
	if len(raw) != 65 || raw[0] != 4 {
		return errors.New("Expected an uncompressed P-256 point (65 bytes)")
	}
	if _, err := ecdh.P256().NewPublicKey(raw); err != nil {
		return errors.New("Point is not on the P-256 curve")
	}
	return nil
}

// ECDH = ec256.ecdh(d, peer): toạ độ x của d·Q (32 byte).
func ECDH(d *big.Int, peer []byte) ([]byte, error) {
	if err := DecodePoint(peer); err != nil {
		return nil, err
	}
	k, err := privKey(d)
	if err != nil {
		return nil, err
	}
	pub, _ := ecdh.P256().NewPublicKey(peer)
	return k.ECDH(pub)
}

func bits2int(b []byte) *big.Int { return new(big.Int).SetBytes(b) } // 256 bit = độ dài N: không cần dịch

func mac(key []byte, parts ...[]byte) []byte {
	m := hmac.New(sha256.New, key)
	for _, p := range parts {
		m.Write(p)
	}
	return m.Sum(nil)
}

// Sign = ec256.sign(d, message): ES256 dạng JOSE r||s, k tất định RFC 6979, s thấp.
func Sign(d *big.Int, message []byte) ([]byte, error) {
	h1 := sha256.Sum256(message)
	e := new(big.Int).Mod(bits2int(h1[:]), curveN)
	x, h := be32(d), be32(e)
	V := make([]byte, 32)
	K := make([]byte, 32)
	for i := range V {
		V[i] = 1
	}
	K = mac(K, V, []byte{0}, x, h)
	V = mac(K, V)
	K = mac(K, V, []byte{1}, x, h)
	V = mac(K, V)
	for i := 0; i < 1000; i++ {
		V = mac(K, V)
		k := bits2int(V)
		if k.Sign() > 0 && k.Cmp(curveN) < 0 {
			kp, err := privKey(k)
			if err != nil {
				return nil, err
			}
			pt := kp.PublicKey().Bytes()
			r := new(big.Int).Mod(new(big.Int).SetBytes(pt[1:33]), curveN)
			if r.Sign() != 0 {
				s := new(big.Int).ModInverse(k, curveN)
				s.Mul(s, new(big.Int).Add(e, new(big.Int).Mul(r, d)))
				s.Mod(s, curveN)
				if s.Sign() != 0 {
					if s.Cmp(halfN) > 0 {
						s.Sub(curveN, s)
					}
					return append(be32(r), be32(s)...), nil
				}
			}
		}
		K = mac(K, V, []byte{0})
		V = mac(K, V)
	}
	return nil, errors.New("unreachable")
}
