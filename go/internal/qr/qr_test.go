package qr

import (
	"encoding/json"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// So từng byte với segno (auth.totp_qr_svg của bản Python) trên mọi phiên bản 1..40 và nhiều chuỗi otpauth thật.
func TestMatchesSegno(t *testing.T) {
	py := os.Getenv("AMP_PY")
	if py == "" {
		t.Skip("AMP_PY not set (python with segno)")
	}
	rng := rand.New(rand.NewSource(7))
	const chars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789%-._~:/?&="
	var inputs []string
	for _, u := range []string{"admin", "a.b_c@d-e", "token:x", "x"} {
		inputs = append(inputs, "otpauth://totp/AppManager%20Pro:"+u+"?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP&issuer=AppManager%20Pro")
	}
	for n := 20; n <= 2330; n += 5 + n/40 {
		for k := 0; k < 3; k++ {
			b := make([]byte, n)
			for i := range b {
				b[i] = chars[rng.Intn(len(chars))]
			}
			b[0] = 'o' // luôn có chữ thường → chế độ byte
			inputs = append(inputs, string(b))
		}
	}
	_, f, _, _ := runtime.Caller(0)
	cmd := exec.Command(py, "-c", `import sys, json
from app.core.auth import totp_qr_svg
print(json.dumps([totp_qr_svg(s) for s in json.load(sys.stdin)]))`)
	cmd.Dir = filepath.Clean(filepath.Join(filepath.Dir(f), "..", "..", ".."))
	in, _ := json.Marshal(inputs)
	cmd.Stdin = strings.NewReader(string(in))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python: %v", err)
	}
	var want []string
	if err := json.Unmarshal(out, &want); err != nil {
		t.Fatal(err)
	}
	versions := map[int]bool{}
	for i, s := range inputs {
		got := TOTPSVG(s)
		if got != want[i] {
			c, _ := Encode(s, M)
			v := 0
			if c != nil {
				v = c.Version
			}
			t.Fatalf("input %d (len %d, version %d) differs:\n go=%.200q\npy=%.200q", i, len(s), v, got, want[i])
		}
		if c, err := Encode(s, M); err == nil {
			versions[c.Version] = true
		}
	}
	if len(versions) < 38 {
		t.Fatalf("only %d versions covered", len(versions))
	}
}

func TestUnsupported(t *testing.T) {
	for _, s := range []string{"short", "OTPAUTH://TOTP/ABC:DEF-12345 SECRET", "otpauth://totp/x?secret=ä" + strings.Repeat("a", 20)} {
		if TOTPSVG(s) != "" {
			t.Fatalf("%q should be unsupported", s)
		}
	}
}
