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
)

var errNoDocker = errors.New("docker is not connected")

// recoverInterrupted = lifespan của main.py: recover_interrupted_sync trước khi start_scheduler.
func (s *Server) recoverInterrupted(ctx context.Context) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("Recovery of interrupted updates failed", "err", rec)
		}
	}()
	busy := map[string]bool{}
	if st, err := os.Stat(filepath.Join(s.cfg.DataDir, "self-update-job.json")); err == nil && !st.IsDir() {
		name := "appmanager-pro"
		if n, err := ownContainerName(ctx, s.docker); err == nil && n != "" {
			name = n
		}
		busy[name] = true
	}
	lines := runmgr.Recover(ctx, runmgr.DockerEngine{C: s.docker}, s.cfg.DataDir, busy)
	for _, line := range lines {
		slog.Warn("Recovery: " + line)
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
