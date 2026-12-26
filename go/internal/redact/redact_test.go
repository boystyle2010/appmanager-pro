package redact

import (
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

type sample struct {
	Text   string
	Values []string
	Leaks  []string // không được còn trong kết quả
	Want   string   // "" = chỉ kiểm Leaks
}

var samples = []sample{
	{`Post "https://api.telegram.org/bot123456:AAbbCCdd/sendMessage": dial tcp: lookup api.telegram.org: no such host`,
		[]string{"123456:AAbbCCdd"}, []string{"AAbbCCdd"},
		`Post "https://api.telegram.org/***": dial tcp: lookup api.telegram.org: no such host`},
	{`Post "http://gotify.lan:8080/message?token=APPTOK": connect: connection refused`, []string{"APPTOK"}, []string{"APPTOK"},
		`Post "http://gotify.lan:8080/***": connect: connection refused`},
	{"HTTP 404: Cannot POST /hooks/abcdefgh12345", []string{"https://mm.lan/hooks/abcdefgh12345"}, []string{"abcdefgh12345"}, "HTTP 404: Cannot POST ***"},
	{"no route for abcdefgh12345", []string{"https://mm.lan/hooks/abcdefgh12345?wait=1"}, []string{"abcdefgh12345"}, "no route for ***"},
	{"bad url tgram://999:TOKENTOKEN/42 (999:TOKENTOKEN)", []string{"tgram://999:TOKENTOKEN/42, line://zzzzzzzzzz"}, []string{"TOKENTOKEN"}, ""},
	{"line zzzzzzzzzz failed", []string{"tgram://999:TOKENTOKEN/42, line://zzzzzzzzzz"}, []string{"zzzzzzzzzz"}, ""},
	{"number +84900000001 and %2B84900000001 unknown", []string{"+84900000001"}, []string{"84900000001"}, "number *** and *** unknown"},
	{"group.x1 / +84900000003", []string{"+84900000002, +84900000003;group.x1"}, []string{"+84900000003", "group.x1"}, "*** / ***"},
	{"https://user:pa55word@host.lan/x and https://host.lan/ ok", nil, []string{"pa55word"}, "https://host.lan/*** and https://host.lan ok"},
	{"chủ đề bí-mật-đỏ hỏng", []string{"bí-mật-đỏ"}, []string{"bí-mật-đỏ"}, "chủ đề *** hỏng"},
	{"All connection attempts failed", []string{"", "ab"}, nil, "All connection attempts failed"},
}

func TestText(t *testing.T) {
	for _, s := range samples {
		got := Text(s.Text, s.Values...)
		for _, l := range s.Leaks {
			if strings.Contains(got, l) {
				t.Errorf("Text(%q) = %q, still has %q", s.Text, got, l)
			}
		}
		if s.Want != "" && got != s.Want {
			t.Errorf("Text(%q) = %q, want %q", s.Text, got, s.Want)
		}
	}
}

func TestSameAsPython(t *testing.T) {
	var want []string
	pyref.Run(t, `from app.core.redact import redact
print(json.dumps([redact(s["Text"], s["Values"] or []) for s in json.load(sys.stdin)]))`, samples, &want)
	for i, s := range samples {
		if got := Text(s.Text, s.Values...); got != want[i] {
			t.Errorf("Text(%q) = %q, python %q", s.Text, got, want[i])
		}
	}
}
