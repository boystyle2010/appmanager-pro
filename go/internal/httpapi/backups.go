package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/backup"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

func (s *Server) backupRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /api/backups/restore", s.apiBackupRestore)
	m.HandleFunc("POST /api/backups/delete", s.apiBackupDelete)
}

func inputError(w http.ResponseWriter, err error) bool {
	var ie *backup.InputError
	if errors.As(err, &ie) {
		errorJSON(w, 400, ie.Msg)
		return true
	}
	return false
}

// POST /api/backups/restore {app, file}: khôi phục cấu hình app (quyền Cập nhật trở lên, Token update).
func (s *Server) apiBackupRestore(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, backupActionSpec)
	if !ok {
		return
	}
	app, file := b.str("app"), b.str("file")
	// Khôi phục chạy tới hết kể cả khi trình duyệt đóng (như asyncio.to_thread của bản Python).
	ctx := context.WithoutCancel(r.Context())
	res, err := s.backup.Restore(ctx, app, file, backup.RestoreOptions{Start: true, Version: true})
	if inputError(w, err) {
		return
	}
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	okv, _ := res.Get("ok")
	good, _ := okv.(bool)
	s.audit(r, user.Str("username"), "backup_restore", app, file, good)
	if !good {
		msg, _ := res.Get("error")
		detail, _ := msg.(string)
		if detail == "" {
			detail = "Restore failed"
		}
		lg, _ := res.Get("log")
		if lg == nil {
			lg = []any{}
		}
		writeJSON(w, 400, jsonx.Ordered{{Key: "detail", Val: detail}, {Key: "log", Val: lg}})
		return
	}
	writeJSON(w, 200, res)
}

// POST /api/backups/delete {app, file} (Quản trị).
func (s *Server) apiBackupDelete(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, backupActionSpec)
	if !ok {
		return
	}
	app, file := b.str("app"), b.str("file")
	if err := s.backup.Delete(app, file); err != nil {
		if !inputError(w, err) {
			errorJSON(w, 500, err.Error())
		}
		return
	}
	s.audit(r, user.Str("username"), "backup_delete", app, file, true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}})
}

// runComposeSnapshot = job compose_snapshot (30 phút, lần đầu sau 3 phút).
func (s *Server) runComposeSnapshot(ctx context.Context) {
	s.snap.SnapshotRunning(ctx, s.apps, s.docker)
}

// composeSnapshotFirst: lần chạy đầu của compose_snapshot.
func composeSnapshotFirst() time.Time { return time.Now().Add(3 * time.Minute) }
