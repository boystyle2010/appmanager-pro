package webpush

import (
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// Lỗi do bản cũ lưu (chưa lọc) không được trả nguyên về trình duyệt.
func TestPublicSubRedactsOldError(t *testing.T) {
	s := PublicSub(jsonx.Ordered{{Key: "id", Val: "1"}, {Key: "endpoint", Val: "https://push.example/send/SECRETTOKEN123"},
		{Key: "auth", Val: "AUTHSECRET99"}, {Key: "last_error", Val: "POST https://push.example/send/SECRETTOKEN123 AUTHSECRET99 failed"}})
	if e := s.Str("last_error"); strings.Contains(e, "SECRET") || !strings.Contains(e, "failed") {
		t.Fatal(e)
	}
}
