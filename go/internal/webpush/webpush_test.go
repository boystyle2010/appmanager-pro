package webpush

import (
	"encoding/hex"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

const pyCrypto = `
from app.core import ec256, webpush, database
store = {}
webpush.get_setting = lambda k, d=None: store.get(k, d)
webpush.set_setting = lambda k, v: store.__setitem__(k, v)
inp = json.load(sys.stdin)
out = {"sign": [], "pub": [], "enc": [], "vapid": [], "bad": []}
for c in inp["sign"]:
    d = int(c["d"], 16)
    out["sign"].append(ec256.sign(d, bytes.fromhex(c["m"])).hex())
    out["pub"].append(ec256.public_from_private(d).hex())
for c in inp["enc"]:
    out["enc"].append(webpush.encrypt(bytes.fromhex(c["p"]), bytes.fromhex(c["ua"]), bytes.fromhex(c["auth"]),
                                      as_private=int(c["as"], 16), salt=bytes.fromhex(c["salt"])).hex())
for c in inp["vapid"]:
    store["webpush_vapid"] = json.dumps({"d": c["d"], "public": c["pub"], "created": 1})
    out["vapid"].append(webpush.vapid_headers(c["ep"], now=c["now"])["Authorization"])
for raw in inp["bad"]:
    try:
        ec256.decode_point(bytes.fromhex(raw)); out["bad"].append("ok")
    except ValueError as e:
        out["bad"].append(str(e))
print(json.dumps(out))
`

func TestCryptoMatchesPython(t *testing.T) {
	type sc struct{ D, M string }
	type ec struct{ P, UA, Auth, As, Salt string }
	type vc struct {
		D, Pub, Ep string
		Now        int64
	}
	in := map[string]any{}
	var signs []map[string]string
	ds := []*big.Int{big.NewInt(1), big.NewInt(2), new(big.Int).Sub(curveN, big.NewInt(1))}
	for i := 0; i < 12; i++ {
		d, _, _ := Keypair()
		ds = append(ds, d)
	}
	for i, d := range ds {
		signs = append(signs, map[string]string{"d": d.Text(16), "m": hex.EncodeToString([]byte(fmt.Sprintf("msg %d %s", i, "é✓")))})
	}
	in["sign"] = signs
	var encs []map[string]string
	for i := 0; i < 5; i++ {
		_, ua, _ := Keypair()
		as, _, _ := Keypair()
		payload := []byte(fmt.Sprintf(`{"title":"T%d","body":"Thân ✓"}`, i))
		if i == 4 {
			payload = make([]byte, MaxPayload)
		}
		encs = append(encs, map[string]string{"p": hex.EncodeToString(payload), "ua": hex.EncodeToString(ua),
			"auth": hex.EncodeToString([]byte("0123456789abcdef")), "as": as.Text(16), "salt": hex.EncodeToString([]byte(fmt.Sprintf("salt-salt-salt-%d", i)))})
	}
	in["enc"] = encs
	var vaps []map[string]any
	for i, ep := range []string{"https://fcm.googleapis.com/fcm/send/abc", "https://web.push.apple.com:443/x?y", "HTTPS://Updates.Push.Services.mozilla.com/wpush/v2/z"} {
		d := ds[3+i]
		pub, _ := PublicFromPrivate(d)
		vaps = append(vaps, map[string]any{"d": d.Text(16), "pub": B64u(pub), "ep": ep, "now": int64(1766130000 + i)})
	}
	in["vapid"] = vaps
	_, good, _ := Keypair()
	offCurve := append([]byte{}, good...)
	offCurve[64] ^= 1
	bad := []string{hex.EncodeToString(good), hex.EncodeToString(offCurve), hex.EncodeToString(good[:64]), "05" + hex.EncodeToString(good[1:])}
	in["bad"] = bad

	var py map[string][]string
	pyref.Run(t, pyCrypto, in, &py)
	for i, c := range signs {
		d, _ := new(big.Int).SetString(c["d"], 16)
		m, _ := hex.DecodeString(c["m"])
		sig, err := Sign(d, m)
		if err != nil || hex.EncodeToString(sig) != py["sign"][i] {
			t.Errorf("sign %d: go %x, py %s (%v)", i, sig, py["sign"][i], err)
		}
		pub, _ := PublicFromPrivate(d)
		if hex.EncodeToString(pub) != py["pub"][i] {
			t.Errorf("pub %d differs", i)
		}
	}
	for i, c := range encs {
		h := func(s string) []byte { b, _ := hex.DecodeString(s); return b }
		as, _ := new(big.Int).SetString(c["as"], 16)
		got, err := Encrypt(h(c["p"]), h(c["ua"]), h(c["auth"]), as, h(c["salt"]))
		if err != nil || hex.EncodeToString(got) != py["enc"][i] {
			t.Errorf("encrypt %d: err %v, equal %v", i, err, hex.EncodeToString(got) == py["enc"][i])
		}
	}
	d0, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d0.Close()
	if err := d0.Init(false); err != nil {
		t.Fatal(err)
	}
	s := New(d0, nil)
	for i, c := range vaps {
		v := jsonx.Ordered{{Key: "d", Val: c["d"]}, {Key: "public", Val: c["pub"]}, {Key: "created", Val: int64(1)}}
		_ = d0.SetSetting(VapidSetting, dumps(v))
		got, err := s.VapidHeader(c["ep"].(string), c["now"].(int64))
		if err != nil || got != py["vapid"][i] {
			t.Errorf("vapid %d:\ngo %s\npy %s (%v)", i, got, py["vapid"][i], err)
		}
	}
	for i, raw := range bad {
		b, _ := hex.DecodeString(raw)
		got := "ok"
		if err := DecodePoint(b); err != nil {
			got = err.Error()
		}
		if got != py["bad"][i] {
			t.Errorf("decode %d: go %q, py %q", i, got, py["bad"][i])
		}
	}
	if _, err := Encrypt(make([]byte, MaxPayload+1), mustPub(t), []byte("0123456789abcdef"), nil, nil); err == nil || err.Error() != "Push message too large" {
		t.Errorf("too large: %v", err)
	}
	_ = time.Now
}

func mustPub(t *testing.T) []byte {
	_, p, err := Keypair()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCleanNameAndOrigin(t *testing.T) {
	for in, want := range map[string]string{"  a \t\n b ": "a b", "": "Device", "\u3000": "Device"} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q", in, got)
		}
	}
	if origin("HTTPS://A.b:443/x?y") != "https://A.b:443" {
		t.Error(origin("HTTPS://A.b:443/x?y"))
	}
}
