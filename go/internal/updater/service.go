// Package updater = app/core/updater.py (bước 4.2: cập nhật app compose).
// Chữ log, câu lỗi và dòng Lịch sử khớp từng byte với bản Python. Docker run là bước 4.3,
// container phụ tự cập nhật là bước 4.6 — hai nhánh đó chưa chạy ở bước này.
package updater

import (
	"context"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/backup"
	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/snapshot"
)

// Service chạy một lần cập nhật. Các hàm Probe / Run / … để nil thì gọi Docker thật;
// test gán hàm giả để so log với bản Python mà không cần dockerd.
type Service struct {
	DB      *db.DB
	Docker  *docker.Client
	Apps    *apps.Service
	Backup  *backup.Service
	Snap    *snapshot.Store
	DataDir string
	// Refresh = check_one_app_by_name. nil = bỏ qua (bước này không bắt buộc registry).
	Refresh func(ctx context.Context, name string)
	// Lookup thay get_app_by_name + _container_attrs_sync. nil = Apps.ByName + inspect.
	Lookup func(ctx context.Context, name string) (*apps.App, docker.Obj, error)
	Probe  func(ctx context.Context, name string) (Probe, error)
	Run    func(ctx context.Context, cmd []string, cwd string, log func(string)) int
	Sleep  func(time.Duration)
	Now    func() time.Time
	// Diag thay _send_diagnostics (đã gồm newline đầu). nil = Diagnostics thật.
	Diag func(ctx context.Context, name string) string
	// Retag thay _retag_image_sync: "" = xong, khác rỗng = câu lỗi.
	Retag func(ctx context.Context, imageID, ref string) string
	// RestoreFn thay backup.Restore (test tầng 2, không cần dockerd). nil = Backup.Restore.
	RestoreFn func(ctx context.Context, name, file string) any
	// Users / RemoveImage thay image_users_sync + images.remove.
	Users       func(ctx context.Context, imageID string) ([]docker.ImageUser, error)
	RemoveImage func(ctx context.Context, imageID string) error
}

// New nối các gói đã có.
func New(dbx *db.DB, dk *docker.Client, a *apps.Service, b *backup.Service, snap *snapshot.Store, dataDir string) *Service {
	return &Service{DB: dbx, Docker: dk, Apps: a, Backup: b, Snap: snap, DataDir: dataDir}
}
