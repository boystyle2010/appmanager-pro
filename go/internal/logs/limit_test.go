package logs

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
)

// FIX-50: 50.000 dòng dài / khung khai 4 GB / dòng không xuống dòng không được giữ hết trong RAM.
func TestLogsAreBounded(t *testing.T) {
	line := strings.Repeat("é", 4000)
	const lines = 3000 // ≈ 24 MB
	mode := "lines"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/logs") {
			_, _ = io.WriteString(w, `{"Id":"x","Name":"/x","Config":{"Tty":false}}`)
			return
		}
		frame := func(n uint32, b []byte) {
			h := make([]byte, 8)
			h[0] = 1
			binary.BigEndian.PutUint32(h[4:], n)
			_, _ = w.Write(append(h, b...))
		}
		switch mode {
		case "lines":
			for i := 0; i < lines; i++ {
				frame(uint32(len(line)+1), []byte(line+"\n"))
			}
			frame(5, []byte("last\n"))
		case "huge": // khai 4 GB nhưng chỉ có vài byte
			frame(0xffffffff, []byte("tail\n"))
		case "one", "one\n": // một dòng 20 MB, có / không có xuống dòng
			frame(4, []byte("old\n"))
			b := bytes.Repeat([]byte("é"), 1<<19)
			for i := 0; i < 20; i++ {
				frame(uint32(len(b)), b)
			}
			if mode != "one" {
				frame(1, []byte("\n"))
			}
		case "endless":
			b := bytes.Repeat([]byte("a"), 1<<20)
			for i := 0; i < 8; i++ {
				frame(uint32(len(b)), b)
			}
		}
	}))
	defer srv.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(srv.URL, "http://"))
	dc := docker.New()
	res, err := Fetch(context.Background(), dc, "x", "all", "", "", 5000)
	if err != nil {
		t.Fatal(err)
	}
	text := res.Str("text")
	if c, _ := res.Get("capped"); c != true || len(text) > MaxText || !strings.HasSuffix(text, "\nlast\n") || strings.Contains(text, "\ufffd") {
		t.Fatal(c, len(text))
	}
	if n, _ := res.Get("scanned"); n.(int) > MaxBytes/len(line)+2 || n.(int) < 1000 {
		t.Fatal(n)
	}
	mode = "huge"
	if res, err = Fetch(context.Background(), dc, "x", "all", "", "", 100); err != nil || res.Str("text") != "tail\n" {
		t.Fatal(res, err)
	}
	for _, mode = range []string{"one", "one\n"} {
		res, err = Fetch(context.Background(), dc, "x", "all", "", "", 100)
		n := len(res.Str("text"))
		tr, _ := res.Get("truncated")
		if err != nil || n > MaxText || n < MaxText-8 || tr != true || strings.Contains(res.Str("text"), "\ufffd") {
			t.Fatal(mode, n, tr, err)
		}
	}
	mode = "endless"
	_, write, err := Download(context.Background(), dc, "x", "all", "", "")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := write(&out, func() {}); err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(out.String(), "\n") {
		if len(l) > MaxLine+(64<<10) {
			t.Fatal("line", len(l))
		}
	}
	if strings.Count(out.String(), "a") < 8<<20 {
		t.Fatal("lost data")
	}
}
