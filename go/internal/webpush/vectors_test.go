package webpush

import (
	"math/big"
	"testing"
)

// Véc-tơ chuẩn (không cần Python): RFC 8291 phụ lục A + RFC 6979 A.2.5 (P-256, SHA-256, "sample").
func TestStandardVectors(t *testing.T) {
	dec := func(s string) []byte {
		b, err := B64uDec(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	as := new(big.Int).SetBytes(dec("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	got, err := Encrypt([]byte("When I grow up, I want to be a watermelon"),
		dec("BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"), dec("BTBZMqHH6r4Tts7J_aSIgg"),
		as, dec("DGv6ra1nlYgDCS1FRnbzlw"))
	want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if err != nil || B64u(got) != want {
		t.Fatalf("RFC 8291 vector: %v\n got %s\nwant %s", err, B64u(got), want)
	}
	d, _ := new(big.Int).SetString("C9AFA9D845BA75166B5C215767B1D6934E50C3DB36E89B127B8A622B120F6721", 16)
	sig, err := Sign(d, []byte("sample"))
	r, _ := new(big.Int).SetString("EFD48B2AACB6A8FD1140DD9CD45E81D69D2C877B56AAF991C34D0EA84EAF3716", 16)
	s, _ := new(big.Int).SetString("F7CB1C942D657C41D436C7A1B6E29F65F3E900DBB9AFF4064DC4AB2F843ACDA8", 16)
	if s.Cmp(halfN) > 0 { // RFC 6979 cho s gốc; bản này dùng low-s (n − s) như ec256.sign
		s.Sub(curveN, s)
	}
	if err != nil || new(big.Int).SetBytes(sig[:32]).Cmp(r) != 0 || new(big.Int).SetBytes(sig[32:]).Cmp(s) != 0 {
		t.Fatalf("RFC 6979 vector: %v %x", err, sig)
	}
}
