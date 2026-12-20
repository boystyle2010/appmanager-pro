package selfupdate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// Request = tham số _trigger_self_update_helper.
type Request struct {
	DataDir, ComposePath, Mode, Title, From, To, HistoryMode string
	ComposeOriginal                                          *string // nil = không đổi compose
	OwnName, OwnImageID, ImageRef, Service                   string
	Mounts                                                   []Mount
	HealthWait                                               string // setting thô; rỗng / hỏng → 120
	Prune                                                    bool
	Now                                                      time.Time
	// Extra được trải vào cuối job (run_body, run_extra_networks, run_image_ref).
	Extra jsonx.Ordered
	// Run tạo container phụ. Trả lỗi = chưa chạy được (không được báo thành công).
	Run func(ctx context.Context, spec Spec) error
	// BackupDB sao lưu sqlite. nil = bỏ qua (test). Lỗi = không ghi job.
	BackupDB func(dest string) error
	// Collect đọc kết quả cũ trước khi ghi đè. nil = bỏ qua.
	Collect func()
	// RemoveHelper xoá container phụ cũ. nil = bỏ qua.
	RemoveHelper func(ctx context.Context) error
}

// Mount = một mount của container AppManager.
type Mount struct {
	Type, Name, Source, Destination string
}

// Spec = containers.run của container phụ.
type Spec struct {
	Image, Name, WorkDir string
	Cmd                  []string
	Env                  []string
	Binds                []string
	Labels               map[string]string
}

// Window = max(90, min(300, int(health_wait)*4)); lỗi → 120.
func Window(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 120
	}
	w := n * 4
	if w < 90 {
		w = 90
	}
	if w > 300 {
		w = 300
	}
	return w
}

// Trigger chạy container phụ. nil = đã tạo được container. Lỗi = không có helper (job file bị xoá nếu đã ghi).
func Trigger(ctx context.Context, r Request) error {
	if r.Now.IsZero() {
		r.Now = time.Now()
	}
	if r.RemoveHelper != nil {
		_ = r.RemoveHelper(ctx)
	}
	if r.Collect != nil {
		r.Collect()
	}
	dataVol, ok := dataVolume(r.Mounts, r.DataDir)
	if !ok {
		return fmt.Errorf("%s is not mounted from the host; cannot run a safe self-update", r.DataDir)
	}
	if r.BackupDB != nil {
		if err := r.BackupDB(filepath.Join(r.DataDir, DBBakFile)); err != nil {
			return err
		}
	}
	job := jobJSON(r, dataVol)
	js, err := jsonx.Dumps(job, jsonx.PyDefault)
	if err != nil {
		return err
	}
	jobPath := JobPath(r.DataDir)
	if err := os.MkdirAll(r.DataDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(jobPath, []byte(js), 0o644); err != nil {
		return err
	}
	if r.Run == nil {
		_ = os.Remove(jobPath)
		return fmt.Errorf("self-update helper is not available in this build yet")
	}
	if err := r.Run(ctx, specOf(r, dataVol)); err != nil {
		_ = os.Remove(jobPath)
		return err
	}
	return nil
}

func dataVolume(mounts []Mount, dataDir string) (host string, ok bool) {
	for _, m := range mounts {
		if m.Destination != dataDir {
			continue
		}
		if m.Type == "volume" && m.Name != "" {
			return m.Name, true
		}
		if m.Source != "" {
			return m.Source, true
		}
	}
	return "", false
}

func jobJSON(r Request, _ string) jsonx.Ordered {
	var original any
	if r.ComposeOriginal != nil {
		original = *r.ComposeOriginal
	}
	o := jsonx.Ordered{
		{Key: "container", Val: r.OwnName},
		{Key: "service", Val: r.Service},
		{Key: "compose_path", Val: r.ComposePath},
		{Key: "compose_original", Val: original},
		{Key: "old_image_id", Val: r.OwnImageID},
		{Key: "image_ref", Val: r.ImageRef},
		{Key: "mode", Val: r.Mode},
		{Key: "history_mode", Val: r.HistoryMode},
		{Key: "title", Val: r.Title},
		{Key: "from_version", Val: r.From},
		{Key: "to_version", Val: r.To},
		{Key: "window", Val: Window(r.HealthWait)},
		{Key: "prune_old_image", Val: r.Prune},
		{Key: "started", Val: int(r.Now.Unix())},
	}
	// Python trải extra_job rồi mới gán db_backup / db_name (đè nếu trùng khoá).
	o = append(o, r.Extra...)
	o = o.Set("db_backup", DBBakFile)
	o = o.Set("db_name", "appmanager.db")
	return o
}

func specOf(r Request, dataHost string) Spec {
	binds := []string{"/var/run/docker.sock:/var/run/docker.sock:rw"}
	if dir := strings.TrimRight(filepath.Dir(r.ComposePath), string(filepath.Separator)); r.ComposePath != "" && dir != "" && dir != "." {
		binds = append(binds, dir+":"+dir+":rw")
	}
	binds = append(binds, dataHost+":"+r.DataDir+":rw")
	env := []string{"APP_DATA_DIR=" + r.DataDir}
	if st, err := os.Stat(filepath.Join(r.DataDir, "docker-config", "config.json")); err == nil && !st.IsDir() {
		env = append(env, "DOCKER_CONFIG="+filepath.Join(r.DataDir, "docker-config"))
	}
	return Spec{
		Image: r.OwnImageID, Name: HelperName, WorkDir: "/app",
		Cmd: []string{"amp", "self-update-helper"}, Env: env, Binds: binds,
		Labels: map[string]string{"appmanager-pro.helper": HelperLabel},
	}
}
