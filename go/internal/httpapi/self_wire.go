package httpapi

import (
	"context"
	"errors"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/secrets"
	"github.com/boystyle2010/appmanager-pro/go/internal/selfupdate"
)

func (s *Server) wireSelfUpdate() {
	s.data.Trigger = func(ctx context.Context, ownCompose string, extra jsonx.Ordered) error {
		name, err := ownContainerName(ctx, s.docker)
		if err != nil {
			return err
		}
		attrs, err := s.docker.InspectContainer(ctx, name)
		if err != nil {
			return err
		}
		return s.upd.TriggerRecreate(ctx, name, ownCompose, "data_setup", "", "", "", nil, attrs, extra)
	}
}

func (s *Server) collectSelfUpdate() {
	if s.upd == nil || s.cfg == nil {
		return
	}
	(&selfupdate.Collector{
		DataDir: s.cfg.DataDir,
		History: func(container, title, from, to, mode, status, message string) (int64, error) {
			before, _ := s.db.LastUpdateHistoryID()
			err := s.db.AddUpdateHistory(container, title, from, to, mode, status, message)
			return before, err
		},
		Attach: s.db.AttachUpdateLog,
		HelperAlive: func() bool {
			if s.docker == nil {
				return false
			}
			_, err := s.docker.InspectContainer(context.Background(), selfupdate.HelperName)
			return err == nil
		},
		RemoveFinished: func() {
			if s.docker == nil {
				return
			}
			ctx := context.Background()
			o, err := s.docker.InspectContainer(ctx, selfupdate.HelperName)
			if err != nil {
				return
			}
			st := docker.S(docker.M(o, "State"), "Status")
			if st == "exited" || st == "dead" || st == "created" {
				_ = s.docker.RemoveContainerOpts(ctx, docker.S(o, "Id"), true, false)
			}
		},
	}).Collect()
	secrets.ScrubBak(s.cfg.DataDir, s.db, s.helperLook)
}

// helperLook phân biệt "không còn container" với "không hỏi được Docker".
// Không hỏi được thì không xoá bản bak.
func (s *Server) helperLook() secrets.HelperLook {
	if s.docker == nil {
		return secrets.HelperUnknown
	}
	_, err := s.docker.InspectContainer(context.Background(), selfupdate.HelperName)
	if err == nil {
		return secrets.HelperRunning
	}
	if errors.Is(err, docker.ErrNotFound) {
		return secrets.HelperGone
	}
	return secrets.HelperUnknown
}
