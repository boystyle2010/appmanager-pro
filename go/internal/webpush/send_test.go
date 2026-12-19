package webpush

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
)

// SendAll: badge (số app có bản cập nhật, âm → 0), url / tag / Urgency tới dịch vụ push giả (HTTPS thật bằng httptest).
func TestSendAllBadgeAndUrgency(t *testing.T) {
	var bodies [][]byte
	var urg []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, b)
		urg = append(urg, r.Header.Get("Urgency"))
		w.WriteHeader(201)
	}))
	defer srv.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	_ = os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600)
	t.Setenv("SSL_CERT_FILE", ca)
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		t.Setenv(k, "")
	}
	d0, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d0.Close()
	if err := d0.Init(false); err != nil {
		t.Fatal(err)
	}
	s := New(d0, netx.New(d0, t.TempDir()))
	s.Now = func() time.Time { return time.Unix(1797600000, 0) }
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	sub := jsonx.Ordered{{Key: "endpoint", Val: srv.URL + "/push/1"},
		{Key: "keys", Val: jsonx.Ordered{{Key: "p256dh", Val: B64u(ua.PublicKey().Bytes())}, {Key: "auth", Val: B64u(auth)}}}}
	if _, err := s.Add(sub, "dev", "admin"); err != nil {
		t.Fatal(err)
	}
	decrypt := func(body []byte) jsonx.Ordered {
		asPub := body[21 : 21+int(body[20])]
		peer, _ := ecdh.P256().NewPublicKey(asPub)
		secret, _ := ua.ECDH(peer)
		ikm := hkdf(auth, secret, append(append([]byte("WebPush: info\x00"), ua.PublicKey().Bytes()...), asPub...), 32)
		cek := hkdf(body[:16], ikm, []byte("Content-Encoding: aes128gcm\x00"), 16)
		nonce := hkdf(body[:16], ikm, []byte("Content-Encoding: nonce\x00"), 12)
		plain, err := gcmOpen(cek, nonce, body[21+int(body[20]):])
		if err != nil {
			t.Fatal(err)
		}
		v, _ := jsonx.Loads(plain[:len(plain)-1])
		return v.(jsonx.Ordered)
	}
	b3, bneg := int64(3), int64(-2)
	for i, c := range []struct {
		badge  *int64
		urgent bool
		want   string
	}{
		{&b3, false, `{"title":"T","body":"B","url":"/?filter=updates","tag":"update_available","ts":1797600000,"badge":3}`},
		{&bneg, true, `{"title":"T","body":"B","url":"/?filter=updates","tag":"update_available","ts":1797600000,"badge":0}`},
		{nil, true, `{"title":"T","body":"B","url":"/?filter=updates","tag":"update_available","ts":1797600000}`},
	} {
		ok, msg := s.SendAll(context.Background(), "T", "B", "/?filter=updates", "update_available", c.urgent, "", c.badge)
		if !ok || msg != "dev: OK" {
			t.Fatalf("#%d send: %v %s", i, ok, msg)
		}
		got, _ := jsonx.Dumps(decrypt(bodies[i]), jsonx.Options{ItemSep: ",", KeySep: ":"})
		wantU := map[bool]string{true: "high", false: "normal"}[c.urgent]
		if got != c.want || urg[i] != wantU {
			t.Errorf("#%d payload %s urgency %s, want %s %s", i, got, urg[i], c.want, wantU)
		}
	}
}

func gcmOpen(key, nonce, ct []byte) ([]byte, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	return g.Open(nil, nonce, ct, nil)
}
