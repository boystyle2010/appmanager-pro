package notify

import (
	"encoding/base64"
	"io"
	"mime/quotedprintable"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

// Python: EmailMessage.set_content(text) → Content-Transfer-Encoding + nội dung giải mã.
const pyCTE = `
from email.message import EmailMessage
out = []
for s in json.load(sys.stdin):
    m = EmailMessage()
    m.set_content(s)
    out.append({"cte": m["Content-Transfer-Encoding"], "text": m.get_payload(decode=True).decode()})
print(json.dumps(out))
`

func decodeCTE(t *testing.T, cte, payload string) string {
	switch cte {
	case "base64":
		b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(payload, "\r\n", ""))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n")
	case "quoted-printable":
		b, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(payload)))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n")
	}
	return strings.ReplaceAll(payload, "\r\n", "\n")
}

func TestEncodeTextMatchesPython(t *testing.T) {
	long := strings.Repeat("word ", 30)
	cases := []string{
		"Short ascii\n\nbody\n\n— AppManager Pro",
		"plain ascii only",
		"Ứng dụng đã cập nhật\n\nnginx: 1.25 → 1.27",
		"Changelog\n\n" + long + "\nend",
		"Nhật ký\n\n" + strings.Repeat("Cập nhật thất bại ở bước kiểm tra sức khoẻ ", 4) + "\n— AppManager Pro",
		strings.Repeat("x", 78) + "\n" + strings.Repeat("y", 79),
		"a\r\nb\rc\n.dot line\n",
	}
	var py []map[string]string
	pyref.Run(t, pyCTE, cases, &py)
	for i, c := range cases {
		cte, payload := encodeText(c)
		if cte != py[i]["cte"] {
			t.Errorf("#%d cte = %s, python %s", i, cte, py[i]["cte"])
		}
		if got := decodeCTE(t, cte, payload); got != py[i]["text"] {
			t.Errorf("#%d text = %q, python %q", i, got, py[i]["text"])
		}
	}
}

func TestBuildMessageRejectsHeaderBreaks(t *testing.T) {
	cfg := jsonx.Ordered{{Key: "sender", Val: "a@b"}, {Key: "to", Val: "c@d"}}
	if _, err := buildMessage(cfg, "ok\ntitle", "b", testNow()); err != nil {
		t.Fatalf("newline in title is replaced, got %v", err)
	}
	for _, bad := range []jsonx.Ordered{
		{{Key: "sender", Val: "a@b\nBcc: x@y"}, {Key: "to", Val: "c@d"}},
		{{Key: "sender", Val: "a@b"}, {Key: "to", Val: "c@d\rBcc: x@y"}},
	} {
		if _, err := buildMessage(bad, "t", "b", testNow()); err == nil {
			t.Errorf("header break accepted: %v", bad)
		}
	}
	if _, err := buildMessage(cfg, "t\rx", "b", testNow()); err == nil {
		t.Error("CR in subject accepted")
	}
}

func testNow() time.Time { return time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC) }
