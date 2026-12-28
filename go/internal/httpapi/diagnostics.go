package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/config"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
)

// Khối chữ chẩn đoán để dán vào báo lỗi. DANH SÁCH TRƯỜNG CỐ ĐỊNH, giống app/core/diagnostics.py: chỉ thêm trường khi
// chắc nó không bao giờ chứa Token, cài đặt, biến môi trường, compose, đường dẫn hay câu lỗi.

var (
	vmRSS    = regexp.MustCompile(`(?m)^VmRSS:\s+(\d+) kB`)
	nameJunk = regexp.MustCompile(`[^A-Za-z0-9_.-]`)
)

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func fileMB(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return "none"
	}
	return fmt.Sprintf("%.1f MB", float64(st.Size())/1048576)
}

func memoryMB() string {
	m := vmRSS.FindStringSubmatch(readTrim("/proc/self/status"))
	if m == nil {
		return "unknown"
	}
	kb, _ := strconv.ParseFloat(m[1], 64)
	return fmt.Sprintf("%.1f MB", kb/1024)
}

// leftovers: số container cũ còn sót, số container phụ của lần tự cập nhật.
func (s *Server) leftovers(ctx context.Context) (string, string) {
	if s.docker == nil {
		return "unknown", "unknown"
	}
	list, err := s.docker.Containers(ctx, true)
	if err != nil {
		return "unknown", "unknown"
	}
	old, helpers := 0, 0
	for _, o := range list {
		if strings.HasSuffix(docker.Name(o), "-amp-old") {
			old++
		}
		if docker.S(docker.M(docker.M(o, "Config"), "Labels"), "appmanager-pro.helper") == "self-update" {
			helpers++
		}
	}
	return strconv.Itoa(old), strconv.Itoa(helpers)
}

func (s *Server) diagnosticsText(ctx context.Context) (string, error) {
	rows, err := s.db.UpdateHistory(10)
	if err != nil {
		return "", err
	}
	old, helpers := s.leftovers(ctx)
	build := strings.TrimSpace(config.Commit)
	if build == "" {
		build = "unknown"
	}
	version := s.cfg.Version
	if version == "" {
		version = config.Version
	}
	up := int(time.Since(aboutStarted).Seconds())
	dbFile := filepath.Join(s.cfg.DataDir, "appmanager.db")
	var files []string
	for _, f := range []string{"job", "progress", "result", "leftover"} {
		_, err := os.Stat(filepath.Join(s.cfg.DataDir, "self-update-"+f+".json"))
		files = append(files, f+" "+yesNo(err == nil))
	}
	lines := []string{
		"AppManager Pro diagnostics",
		"version: " + version,
		"build: " + build,
		"runtime: go " + strings.TrimPrefix(runtime.Version(), "go"),
		fmt.Sprintf("uptime: %dd %dh %dm", up/86400, up%86400/3600, up%3600/60),
		"secrets sealed: " + yesNo(s.db.SecretsSealed()),
		"database: " + fileMB(dbFile) + ", WAL " + fileMB(dbFile+"-wal"),
		"memory: " + memoryMB(),
		"leftover -amp-old containers: " + old,
		"self-update helper containers: " + helpers,
		"self-update files: " + strings.Join(files, ", "),
		"last updates (newest first):",
	}
	for _, r := range rows {
		name := nameJunk.ReplaceAllString(r.Str("container_name"), "?")
		status := r.Str("status")
		if status != "success" && status != "failed" && status != "rolled_back" {
			status = "other"
		}
		lines = append(lines, "- "+name[:min(len(name), 64)]+": "+status)
	}
	if len(rows) == 0 {
		lines = append(lines, "- none")
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// GET /api/config/diagnostics — nằm dưới /api/config nên chỉ Quản trị đăng nhập web xem được (Token: _NEVER).
func (s *Server) apiConfigDiagnostics(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	text, err := s.diagnosticsText(r.Context())
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(text))
}
