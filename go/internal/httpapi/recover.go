package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
	"github.com/boystyle2010/appmanager-pro/go/internal/runmgr"
	"github.com/boystyle2010/appmanager-pro/go/internal/updater"
)

var errNoDocker = errors.New("docker is not connected")

// recoverInterrupted = recover_and_record(): phục hồi container bị cắt ngang lúc cập nhật / sửa + ghi Lịch sử. Gọi lúc
// khởi động và mỗi phút (xem lại những app mà lần trước healthcheck của container mới chưa kết luận).
func (s *Server) recoverInterrupted(ctx context.Context) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("Recovery of interrupted updates failed", "err", rec)
		}
	}()
	startup := !s.recovered
	if !startup {
		open := false
		for _, n := range runmgr.PendingNames(s.cfg.DataDir) {
			if p := runmgr.LoadPending(s.cfg.DataDir, n); p != nil && !p.Kept {
				open = true
			}
		}
		if !open {
			return
		}
	}
	busy := map[string]bool{}
	for _, n := range runmgr.PendingNames(s.cfg.DataDir) {
		busy[n] = updater.Held(n)
	}
	if st, err := os.Stat(filepath.Join(s.cfg.DataDir, "self-update-job.json")); err == nil && !st.IsDir() {
		name := "appmanager-pro"
		if n, err := ownContainerName(ctx, s.docker); err == nil && n != "" {
			name = n
		}
		busy[name] = true
	}
	lines, err := runmgr.Recover(ctx, runmgr.DockerEngine{C: s.docker}, s.cfg.DataDir, busy, startup)
	if err != nil {
		slog.Error("Recovery of interrupted updates failed", "err", err)
		return
	}
	s.recovered = true
	for _, line := range lines {
		slog.Warn("Recovery: " + line)
		if !startup && strings.Contains(line, "could not recover") {
			continue // thử lại mỗi phút: không ghi Lịch sử mỗi lần
		}
		name := line
		if i := strings.IndexByte(line, ':'); i >= 0 {
			name = line[:i]
		}
		status := "success"
		if strings.Contains(line, "restored") {
			status = "rolled_back"
		}
		if err := s.db.AddUpdateHistory(name, name, "", "", "recovery", status, pyx.Cut(line, 300)); err != nil {
			slog.Error("Recovery of interrupted updates failed", "err", err)
			return
		}
	}
}

func ownContainerName(ctx context.Context, dk *docker.Client) (string, error) {
	if dk == nil {
		return "", errNoDocker
	}
	h, _ := os.Hostname()
	if o, err := dk.InspectContainer(ctx, h); err == nil {
		return docker.Name(o), nil
	}
	o, err := dk.InspectContainer(ctx, "appmanager-pro")
	if err != nil {
		return "", err
	}
	return docker.Name(o), nil
}
