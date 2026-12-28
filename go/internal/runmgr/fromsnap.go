package runmgr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// RecreateFromSnapshot = recreate_from_snapshot_sync().
// log là danh sách dòng KHÔNG có newline cuối (người gọi in "    {dòng}").
// Wait == nil → WaitRunning (ngủ thật, cửa sổ 20s).
func RecreateFromSnapshot(ctx context.Context, eng Engine, dataDir, name string, snapshot map[string]any, imageRef string, log *[]string, wait func(context.Context, string) (bool, string)) (bool, string) {
	if log == nil {
		buf := []string{}
		log = &buf
	}
	release, free := Work(name)
	if !free {
		return false, busyMsg
	}
	defer release()
	attrs := asMap(snapshot["attrs"])
	built := BuildCreateConfig(attrs, asMap(snapshot["image_config"]), imageRef)
	backup := name + OldSuffix
	if note, err := ClearStale(ctx, eng, dataDir, name, backup); err != nil {
		return false, err.Error()
	} else if note != "" {
		*log = append(*log, strings.TrimSpace(note))
	}
	old, err := eng.Inspect(ctx, name)
	if err != nil && !errors.Is(err, docker.ErrNotFound) {
		return false, "Cannot read the current container: " + err.Error() + "; nothing was changed"
	}
	if err != nil {
		old = nil
		*log = append(*log, fmt.Sprintf("Container %s does not exist any more; creating it from the saved settings", name))
	}
	wasRunning := false
	if old != nil {
		id := docker.S(old, "Id")
		wasRunning = truthy(m(old, "State")["Running"])
		if err := SavePending(dataDir, Pending{Name: name, Leftover: backup, OldID: id, WasRunning: wasRunning}); err != nil {
			return false, "Cannot record the restore in the data folder: " + err.Error() + "; nothing was changed"
		}
		_ = eng.Stop(ctx, id, 20)
		if rerr := eng.Rename(ctx, id, backup); rerr != nil {
			if wasRunning {
				_ = eng.Start(ctx, id)
			}
			ClearPending(dataDir, name)
			return false, rerr.Error()
		}
	}
	newID := ""
	var ok bool
	var why string
	newID, cerr := eng.Create(ctx, name, built)
	if cerr != nil {
		ok, why = false, "Cannot create/start the container: "+pyx.Cut(cerr.Error(), 300)
	} else if serr := eng.Start(ctx, newID); serr != nil {
		ok, why = false, "Cannot create/start the container: "+pyx.Cut(serr.Error(), 300)
	} else if wait != nil {
		ok, why = wait(ctx, name)
	} else {
		ok, why = WaitRunning(ctx, eng, name, 20, time.Sleep)
	}
	*log = append(*log, "New container: "+why)
	if ok {
		if old != nil {
			*log = append(*log, strings.TrimSpace(FinishOld(ctx, eng, dataDir, name, backup, docker.S(old, "Id"), wasRunning)))
		}
		if cur, ierr := eng.Inspect(ctx, name); ierr == nil {
			saveSnapshot(dataDir, name, cur, asMap(snapshot["image_config"]))
		}
		*log = append(*log, "Container recreated from the saved settings")
		return true, why
	}
	if newID != "" {
		_ = eng.Remove(ctx, newID, true, false)
	}
	if old != nil {
		if rerr := eng.Rename(ctx, docker.S(old, "Id"), name); rerr != nil {
			*log = append(*log, "[ERROR] Cannot restore the previous container: "+rerr.Error())
		} else if serr := startOld(ctx, eng, dataDir, name, docker.S(old, "Id")); serr != nil {
			*log = append(*log, "[ERROR] Cannot restore the previous container: "+serr.Error())
		} else {
			*log = append(*log, "Previous container started again")
		}
	}
	return false, "Restored container did not start: " + why
}

// startOld: tên gốc đã về container cũ → xoá dấu rồi chạy lại.
func startOld(ctx context.Context, eng Engine, dataDir, name, id string) error {
	ClearPending(dataDir, name)
	return eng.Start(ctx, id)
}

// WaitRunning = _wait_running_sync().
func WaitRunning(ctx context.Context, eng Engine, name string, window int, sleep func(time.Duration)) (bool, string) {
	if window <= 0 {
		window = 20
	}
	if sleep == nil {
		sleep = time.Sleep
	}
	deadline := time.Now().Add(time.Duration(window) * time.Second)
	last := "unknown"
	for time.Now().Before(deadline) {
		sleep(2 * time.Second)
		o, err := eng.Inspect(ctx, name)
		if err != nil {
			last = fmt.Sprintf("not found (%s)", err.Error())
			continue
		}
		st := m(o, "State")
		health := str(m(st, "Health"), "Status")
		if health == "" {
			health = "-"
		}
		status := pyStatus(st["Status"])
		last = fmt.Sprintf("status=%s health=%s", status, health)
		if truthy(st["Restarting"]) || num(o["RestartCount"]) > 0 {
			return false, "Container keeps restarting (" + last + ")"
		}
		if status == "exited" || status == "dead" {
			return false, "Container exited with code " + pyExit(st["ExitCode"])
		}
		if health == "unhealthy" {
			return false, "Healthcheck reports unhealthy"
		}
		if health == "healthy" {
			return true, "Healthcheck is healthy"
		}
	}
	return strings.HasPrefix(last, "status=running"), fmt.Sprintf("Status after %ds: %s", window, last)
}

func pyStatus(v any) string {
	if v == nil {
		return "None"
	}
	s, ok := v.(string)
	if !ok {
		return fmt.Sprint(v)
	}
	return s
}

func pyExit(v any) string {
	if v == nil {
		return "None"
	}
	switch n := v.(type) {
	case float64:
		if n == float64(int64(n)) {
			return fmt.Sprintf("%d", int64(n))
		}
		return fmt.Sprint(n)
	case int:
		return fmt.Sprintf("%d", n)
	default:
		return fmt.Sprint(v)
	}
}
