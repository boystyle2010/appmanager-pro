package httpapi

import (
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/config"
)

// FIX-57: sửa cấu hình app docker run phải kiểm tra container mới; không có Wait thì container cũ bị xoá ngay.
func TestRunEditChecksTheNewContainer(t *testing.T) {
	s := &Server{cfg: &config.Config{}}
	r := s.runRequest("web", "x:1", "", 25, boolPtr(true), func(string) {})
	if r.Wait == nil || r.PullFn == nil || r.Diag == nil {
		t.Fatal("missing health check, pull or diagnostics")
	}
}
