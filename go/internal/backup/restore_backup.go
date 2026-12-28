package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/datasetup"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// RestoreOptions: Start=false → chỉ khôi phục dữ liệu, để container dừng (rollback: bước sau tự tạo lại container);
// Version=false → không đụng tới image / compose.
type RestoreOptions struct{ Start, Version bool }

func fail(msg string, log []string) jsonx.Ordered {
	out := jsonx.Ordered{{Key: "ok", Val: false}, {Key: "error", Val: msg}}
	if log != nil {
		out = append(out, jsonx.KV{Key: "log", Val: strList(log)})
	}
	return out
}

// ErrDocker: không kết nối được Docker (route trả 500 như bản Python).
var ErrDocker = errors.New("cannot connect to Docker")

// Restore = restore_backup(container, filename, start=…, restore_version=…). Lỗi *InputError = tên sai / không có.
// Kết quả: {ok, message | warning | error, log}.
func (s *Service) Restore(ctx context.Context, container, filename string, o RestoreOptions) (jsonx.Ordered, error) {
	log := []string{}
	f, err := s.file(container, filename)
	if err != nil {
		return nil, err
	}
	var meta jsonx.Ordered
	if b, err := os.ReadFile(f + ".json"); err == nil {
		if v, err := jsonx.Loads(b); err == nil {
			meta, _ = v.(jsonx.Ordered) // FIX-19: không phải object → coi như thiếu
		}
	}
	if meta == nil {
		return fail("Backup metadata is missing", nil), nil
	}
	source := metaStr(meta, "source")
	versionOnly := source == ""
	dest := datasetup.PathlibStr(source) // Path(source): bỏ "/" thừa và "."
	if !versionOnly && !pyx.Inside(dest, s.AppDataDir) {
		return fail("Backup target is outside the app data folder", nil), nil
	}

	var attrs docker.Obj
	wasRunning := false
	currentImage := ""
	c, err := s.Docker.InspectContainer(ctx, container)
	var apiErr *docker.APIError
	if err != nil && !errors.Is(err, docker.ErrNotFound) && !errors.As(err, &apiErr) {
		return nil, ErrDocker // docker.from_env() không kết nối được: Python lỗi 500 trước khi đụng tới file nào
	}
	if err == nil {
		attrs = c
		currentImage = docker.S(c, "Image")
		// "restarting" = app lỗi & khởi động lại liên tục (thường gặp sau cập nhật hỏng): vẫn phải dừng trước khi ghi
		// đè dữ liệu và chạy lại sau khi khôi phục.
		st := docker.S(docker.M(c, "State"), "Status")
		wasRunning = st == "running" || st == "restarting"
		if wasRunning {
			log = append(log, "Stopping container "+container+" ...")
			if err := s.Docker.StopWait(ctx, container, 30); err != nil {
				attrs = nil
			}
		}
	}

	previous := dest
	if !versionOnly {
		previous = filepath.Join(filepath.Dir(dest), filepath.Base(dest)+".pre-restore")
		log = append(log, "Restoring config files from "+filename+" into "+dest+" ...")
	} else {
		log = append(log, "Backup contains image + docker-compose.yml only (no config files to restore).")
	}
	if !versionOnly {
		var rerr error
		if metaHas(meta, "roots") {
			rerr = restoreSelected(f, dest, previous, meta)
		} else {
			rerr = restoreWholeFolder(f, dest, previous) // bản sao lưu cũ: cả thư mục
		}
		if rerr != nil {
			if attrs != nil && wasRunning && o.Start {
				_ = s.Docker.Action(ctx, container, "start")
			}
			log = append(log, "[ERROR] "+rerr.Error())
			return fail("Restore failed: "+rerr.Error(), log), nil
		}
		log = append(log, "Config files restored. Replaced files kept in "+filepath.Base(previous)+".")
	}
	base := "Config files restored from " + filename + "."
	if versionOnly {
		base = "Restored from " + filename + "."
	}
	ok := func(k, v string) jsonx.Ordered {
		return jsonx.Ordered{{Key: "ok", Val: true}, {Key: k, Val: v}, {Key: "log", Val: strList(log)}}
	}
	if !o.Start {
		return ok("message", base), nil
	}
	note := ""
	if o.Version {
		recreated, n, err := s.restoreVersion(ctx, meta, container, currentImage, &log)
		if err != nil {
			log = append(log, "[ERROR] "+err.Error())
			return ok("warning", base+" "+err.Error()), nil
		}
		note = n
		if recreated {
			log = append(log, "Container recreated.")
			return ok("message", strings.TrimSpace(base+" "+note)), nil
		}
	}
	if attrs != nil {
		// Sau khi khôi phục luôn chạy lại app (kể cả khi trước đó nó đã dừng vì lỗi)
		log = append(log, "Starting container "+container+" ...")
		if err := s.Docker.Action(ctx, container, "start"); err != nil {
			log = append(log, "[ERROR] "+err.Error())
			return ok("warning", base+" Container failed to start: "+err.Error()), nil
		}
	}
	if note != "" {
		return ok("warning", base+" "+note), nil
	}
	return ok("message", base), nil
}
