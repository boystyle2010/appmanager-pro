package updater

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/backup"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
	"github.com/boystyle2010/appmanager-pro/go/internal/registry"
	"github.com/boystyle2010/appmanager-pro/go/internal/runmgr"
)

// Update = update_app_stream(). Trả dict {ok, error?, from_version?, to_version?, self_update?}.
func (u *Service) Update(ctx context.Context, name, mode, forceTag string, log func(string)) (res jsonx.Ordered) {
	if log == nil {
		log = func(string) {}
	}
	unlock, ok := TryLock(name)
	if !ok {
		msg := "This app is already being updated. Please wait for it to finish."
		log("[ERROR] " + msg + "\n")
		return fail(msg)
	}
	defer unlock()

	var chunks []string
	tee := func(text string) {
		if !strings.Contains(text, "__SELF_UPDATE_RELOAD__") {
			chunks = append(chunks, text)
		}
		log(text)
	}
	before, haveBefore := int64(0), false
	if u.DB != nil {
		if id, err := u.DB.LastUpdateHistoryID(); err == nil {
			before, haveBefore = id, true
		}
	}
	defer func() {
		if haveBefore && u.DB != nil {
			if err := u.DB.AttachUpdateLog(name, before, strings.Join(chunks, "")); err != nil {
				slog.Error("cannot save update log", "app", name, "err", err)
			}
		}
	}()
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("update crashed", "app", name, "err", rec)
			msg := fmt.Sprintf("Unexpected error: %v", rec)
			// FIX-21: bản Python gọi tee_log (đã thêm vào chunks) rồi chunks.append lần nữa → nhật ký Lịch sử bị đúp dòng.
			line := "\n[ERROR] " + msg + "\n"
			tee(line)
			u.history(name, name, "", "", mode, "failed", pyx.Cut(msg, 300))
			res = fail(msg)
		}
	}()
	res = u.impl(ctx, name, mode, forceTag, tee)
	return res
}

func (u *Service) impl(ctx context.Context, name, mode, forceTag string, log func(string)) jsonx.Ordered {
	app, attrs, err := u.lookup(ctx, name)
	if err != nil {
		panic(err) // như get_app_by_name ném lỗi Docker: update_app_stream bắt thành Unexpected error
	}
	if app == nil {
		log(fmt.Sprintf("[ERROR] Container '%s' not found.\n", name))
		return fail("Container not found")
	}
	if app.Str("manage") == "run" && !appBool(app, "is_self") {
		return u.updateRun(ctx, name, app, attrs, mode, forceTag, log)
	}
	if app.Str("manage") == "run" && appBool(app, "is_self") {
		return u.selfRunNotReady(name, app, mode, forceTag, log)
	}
	composePath := app.Str("compose_path")
	if composePath == "" || !isFile(composePath) {
		msg := "No accessible docker-compose.yml found for this container."
		log("[ERROR] " + msg + "\n")
		return fail(msg)
	}
	title := app.Str("title")
	fromVer := app.Str("version")
	targetTag := app.Str("target_tag")
	targetVer := app.Str("remote_version")
	if targetVer == "" {
		targetVer = targetTag
	}
	if targetVer == "" {
		targetVer = "latest"
	}
	if forceTag != "" {
		targetTag = forceTag
		if ver, found := channelVersion(app, forceTag); found {
			targetVer = ver
			log(fmt.Sprintf("==> Switching release channel: %s -> %s\n", orQ(app.Str("image_tag")), forceTag))
		} else {
			targetVer = registry.PinnedVersionLabel(forceTag)
			if targetVer == "" {
				targetVer = forceTag
			}
			log(fmt.Sprintf("==> Switching image version: %s -> %s\n", orQ(app.Str("image_tag")), forceTag))
		}
	}
	oldImageID := app.Str("image_id")
	composeDir := filepath.Dir(composePath)
	service := app.Str("service")
	pre, err := pyx.ReadText(composePath)
	if err != nil {
		panic(err)
	}
	if attrs == nil {
		attrs = docker.Obj{}
	}
	rollbackText, drift := "", ""
	if u.Snap != nil {
		rollbackText, drift = u.Snap.RollbackText(name, composePath, pre, attrs)
	} else {
		rollbackText = pre
	}
	if drift != "" {
		log(fmt.Sprintf("==> [NOTE] %s.\n", drift))
	}
	bumped := false
	if targetTag != "" {
		br := bumpComposeTag(composePath, service, name, app.Str("image"), targetTag)
		if br.err != "" {
			log("[ERROR] " + br.err + "\n")
			// FIX-25: bản Python không ghi Lịch sử khi không sửa được compose (vd image ${VAR}) — lỗi biến mất sau khi job hết.
			u.history(name, title, fromVer, targetVer, mode, "failed", pyx.Cut(br.err, 300))
			return fail(br.err)
		}
		if br.changed {
			bumped = true
			if u.DataDir != "" {
				if err := saveComposeBackup(u.DataDir, name, pre, u.now()); err != nil {
					slog.Error("cannot add compose backup", "app", name, "err", err)
				}
			}
			log(fmt.Sprintf("==> Backup created: %s\n", br.bak))
			log(fmt.Sprintf("==> Updated compose image: %s -> %s\n\n", app.Str("image"), br.newImg))
		}
	}
	if appBool(app, "is_self") {
		return u.selfNotReady(ctx, name, title, fromVer, targetVer, mode, composePath, pre, log)
	}

	log(fmt.Sprintf("==> Updating %s (%s)\n", title, name))
	log(fmt.Sprintf("==> Compose file: %s\n\n", composePath))

	backupName := ""
	if u.flag("backup_before_update", "true") {
		where := app.Str("appdata_path")
		if where == "" {
			where = "no config folder"
		}
		log(fmt.Sprintf("==> Backing up image + docker-compose.yml and config files (%s)...\n", where))
		maxMB, keep, fileMax := u.backupLimits()
		fm := fileMax
		if fm < 1 {
			fm = 1 // create_backup của Python: max(1, file_max_mb). 0 ở gói backup nghĩa là "mặc định 50".
		}
		var bres jsonx.Ordered
		if u.Backup != nil {
			bres = u.Backup.Create(backup.CreateOptions{
				Container: name, SourceDir: app.Str("appdata_path"), Version: fromVer,
				MaxMB: maxMB, Keep: keep, Mounts: mountsOf(attrs), FileMaxMB: fm,
				ImageID: oldImageID, ImageDigest: firstDigest(field(app, "local_digests")), ImageRef: app.Str("image"),
				ComposePath: composePath, Service: service, ComposeText: &rollbackText,
			})
		} else {
			bres = jsonx.Ordered{{Key: "ok", Val: false}, {Key: "message", Val: "backup is not configured"}}
		}
		if truthy(bres, "ok") {
			backupName = strField(bres, "file")
			log(fmt.Sprintf("==> %s — archive %s\n", strField(bres, "message"), strField(bres, "size")))
			roots, _ := bres.Get("roots")
			log("    Included: " + strings.Join(asStrings(roots), ", ") + "\n")
			sm, _ := bres.Get("skipped_mounts")
			for _, s := range asStrings(sm) {
				log("    Skipped mount: " + s + "\n")
			}
			sk, _ := bres.Get("skipped")
			skipped := asStrings(sk)
			n := len(skipped)
			if n > 15 {
				n = 15
			}
			for _, item := range skipped[:n] {
				log("    Skipped: " + item + "\n")
			}
			if len(skipped) > 15 {
				log(fmt.Sprintf("    ... and %d more skipped item(s)\n", len(skipped)-15))
			}
			log("\n")
		} else {
			log(fmt.Sprintf("==> [WARN] %s — continuing without data backup (a failed update still restores docker-compose.yml and the previous image).\n\n", strField(bres, "message")))
		}
	}

	var baseline *Probe
	if p, err := u.probe(ctx, name); err == nil {
		baseline = &p
	}

	pull := append(u.composeCmd(composePath), "pull")
	if service != "" {
		pull = append(pull, service)
	}
	log("$ " + strings.Join(pull, " ") + "\n")
	rc := u.RunCmd(ctx, pull, composeDir, log)
	if rc != 0 {
		if bumped {
			_ = pyx.WriteText(composePath, pre)
			log("==> docker-compose.yml restored (nothing else was changed).\n")
		}
		log(fmt.Sprintf("\n[ERROR] docker compose pull failed (exit %d).\n", rc))
		u.history(name, title, fromVer, targetVer, mode, "failed", fmt.Sprintf("Pull exit %d", rc))
		return fail(fmt.Sprintf("Pull failed (exit %d)", rc))
	}

	// FIX-24: `--remove-orphans` khi chỉ `up` một service xoá mọi container không khai báo trong file
	// (kể cả service khác của cùng project). Chỉ dùng khi cập nhật cả file.
	up := append(u.composeCmd(composePath), "up", "-d")
	if service == "" {
		up = append(up, "--remove-orphans")
	} else {
		up = append(up, service)
	}
	log("\n$ " + strings.Join(up, " ") + "\n")
	rc2 := u.RunCmd(ctx, up, composeDir, log)

	window := u.healthWindow()
	var healthy bool
	var reason string
	if rc2 != 0 {
		healthy, reason = false, fmt.Sprintf("docker compose up failed (exit %d)", rc2)
		log("\n[ERROR] " + reason + "\n")
	} else {
		log(fmt.Sprintf("\n==> Checking the new container for %ds...\n", window))
		healthy, reason = u.WaitHealthy(ctx, name, log, window, baseline)
		log("==> " + reason + "\n")
	}
	if !healthy {
		log(u.diag(ctx, name))
	}
	if !healthy && u.flag("auto_rollback", "true") {
		rbOK, rbReason := u.rollback(ctx, composePath, composeDir, service, name, app.Str("image"), oldImageID, rollbackText, log, window, backupName)
		if rbOK {
			log("\n↩️ Rolled back: the previous version is running again.\n")
			u.history(name, title, fromVer, targetVer, mode, "rolled_back", fmt.Sprintf("Update failed (%s); previous version restored", reason))
			u.refresh(ctx, name)
			back := fromVer
			if back == "" {
				back = "previous version"
			}
			return fail(fmt.Sprintf("Update failed (%s); rolled back to %s", reason, back))
		}
		log("\n[ERROR] Rollback failed: " + rbReason + "\n")
		reason = reason + "; rollback failed: " + rbReason
	}

	refreshed, _, rerr := u.lookup(ctx, name)
	if rerr != nil {
		panic(rerr)
	}
	runningVer := ""
	newImageID := ""
	newStatus := "unknown"
	tagForVer := forceTag
	if tagForVer == "" {
		tagForVer = targetTag
	}
	if refreshed != nil {
		runningVer = refreshed.Str("version")
		newImageID = refreshed.Str("image_id")
		if st := refreshed.Str("status"); st != "" {
			newStatus = st
		} else {
			newStatus = ""
		}
	}
	newVer := FinalVersion(runningVer, targetVer, tagForVer)
	if healthy && u.Snap != nil {
		u.Snap.SaveGood(name, composePath, nil)
	}
	if healthy && u.flag("prune_old_images", "true") {
		if msg := u.prune(ctx, oldImageID, newImageID); msg != "" {
			log("\n==> " + msg + "\n")
		}
	}
	log("==> Refreshing update status...\n")
	u.refresh(ctx, name)
	final := "failed"
	msg := pyx.Cut(fmt.Sprintf("%s (status: %s)", reason, newStatus), 300)
	if healthy && (newStatus == "running" || newStatus == "exited") {
		final = "success"
		msg = "Container status: " + newStatus
	}
	u.history(name, title, fromVer, newVer, mode, final, msg)
	if final == "success" {
		log(fmt.Sprintf("\n✅ %s updated successfully (%s -> %s)!\n", title, fromVer, newVer))
		return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "from_version", Val: fromVer}, {Key: "to_version", Val: newVer}}
	}
	log(fmt.Sprintf("\n⚠️ Container status after update: %s. Check Live Logs.\n", newStatus))
	return fail("Status is " + newStatus)
}

// selfRunNotReady: tự cập nhật bản docker run là bước 4.6.
func (u *Service) selfRunNotReady(name string, app *apps.App, mode, forceTag string, log func(string)) jsonx.Ordered {
	tag := forceTag
	if tag == "" {
		tag = app.Str("target_tag")
	}
	imageRef := app.Str("image")
	if tag != "" {
		imageRef = runmgr.ImageRefWithTag(app.Str("image"), tag)
	}
	toVer := app.Str("remote_version")
	if forceTag != "" {
		toVer = registry.PinnedVersionLabel(forceTag)
		if toVer == "" {
			toVer = forceTag
		}
	} else if toVer == "" {
		toVer = tag
		if toVer == "" {
			toVer = "latest"
		}
	}
	log(fmt.Sprintf("==> Detected self-update of %s (docker run): %s -> %s\n", app.Str("title"), app.Str("image"), imageRef))
	log("==> Launching detached helper container to pull & recreate...\n")
	exc := "self-update helper is not available in this build yet"
	log("[ERROR] Self-update failed: " + exc + "\n")
	u.history(name, app.Str("title"), app.Str("version"), toVer, mode, "failed", pyx.Cut(exc, 300))
	return fail(exc)
}

// selfNotReady: container phụ tự cập nhật là bước 4.6. Trả compose như nhánh except của Python rồi báo lỗi.
func (u *Service) selfNotReady(ctx context.Context, name, title, fromVer, targetVer, mode, composePath, pre string, log func(string)) jsonx.Ordered {
	log(fmt.Sprintf("==> Detected self-update for %s.\n", title))
	log("==> Launching detached helper container to pull & recreate...\n")
	_ = pyx.WriteText(composePath, pre)
	exc := "self-update helper is not available in this build yet"
	log("[ERROR] Self-update failed: " + exc + "\n")
	u.history(name, title, fromVer, targetVer, mode, "failed", exc)
	return fail(exc)
}

func (u *Service) lookup(ctx context.Context, name string) (*apps.App, docker.Obj, error) {
	if u.Lookup != nil {
		return u.Lookup(ctx, name)
	}
	if u.Apps == nil {
		return nil, nil, fmt.Errorf("apps service is not configured")
	}
	a, err := u.Apps.ByName(ctx, name)
	if err != nil || a == nil {
		return a, nil, err
	}
	attrs := docker.Obj{}
	if u.Docker != nil {
		if o, e := u.Docker.InspectContainer(ctx, name); e == nil && o != nil {
			attrs = o
		}
	}
	return a, attrs, nil
}

func (u *Service) refresh(ctx context.Context, name string) {
	if u.Refresh != nil {
		u.Refresh(ctx, name)
	}
}

func (u *Service) history(container, title, from, to, mode, status, message string) {
	if u.DB == nil {
		return
	}
	_ = u.DB.AddUpdateHistory(container, title, from, to, mode, status, message)
}

func (u *Service) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now()
}

func (u *Service) flag(key, def string) bool {
	if u.DB == nil {
		return strings.ToLower(def) == "true"
	}
	return strings.ToLower(u.DB.GetSetting(key, def)) == "true"
}

func (u *Service) backupLimits() (maxMB, keep, fileMax int) {
	maxMB, keep, fileMax = 2048, 3, 50
	if u.DB == nil {
		return
	}
	a, e1 := pyIntOr(u.DB.GetSetting("backup_max_mb", "2048"), 2048)
	b, e2 := pyIntOr(u.DB.GetSetting("backup_keep", "3"), 3)
	c, e3 := pyIntOr(u.DB.GetSetting("backup_file_max_mb", "50"), 50)
	if e1 != nil || e2 != nil || e3 != nil {
		return 2048, 3, 50
	}
	return a, b, c
}

func (u *Service) healthWindow() int {
	raw := "25"
	if u.DB != nil {
		raw = u.DB.GetSetting("health_wait_seconds", "25")
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 25
	}
	if n < 10 {
		n = 10
	}
	if n > 120 {
		n = 120
	}
	return n
}

// pyIntOr = int(value or ifEmpty). Chuỗi toàn khoảng trắng là truthy nhưng int() lỗi (ValueError).
func pyIntOr(raw string, ifEmpty int) (int, error) {
	if raw == "" {
		return ifEmpty, nil
	}
	return strconv.Atoi(strings.TrimSpace(raw))
}

func fail(msg string) jsonx.Ordered {
	return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "error", Val: msg}}
}

func appBool(app *apps.App, k string) bool {
	v, ok := app.Get(k)
	if !ok {
		return false
	}
	b, _ := v.(bool)
	return b
}

func field(app *apps.App, k string) any {
	v, _ := app.Get(k)
	return v
}

func orQ(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

func channelVersion(app *apps.App, tag string) (string, bool) {
	v, _ := app.Get("channels")
	list, _ := v.([]any)
	for _, c := range list {
		switch m := c.(type) {
		case jsonx.Ordered:
			if m.Str("tag") == tag {
				ver := m.Str("version")
				if ver == "" {
					ver = tag
				}
				return ver, true
			}
		case map[string]any:
			t, _ := m["tag"].(string)
			if t == tag {
				ver, _ := m["version"].(string)
				if ver == "" {
					ver = tag
				}
				return ver, true
			}
		default:
			panic(fmt.Sprintf("channel is not an object (%T)", c)) // giống c.get khi phần tử không phải dict
		}
	}
	return "", false
}

func firstDigest(v any) string {
	switch xs := v.(type) {
	case []any:
		if len(xs) == 0 {
			return ""
		}
		s, _ := xs[0].(string)
		return s
	case []string:
		if len(xs) == 0 {
			return ""
		}
		return xs[0]
	default:
		return ""
	}
}

func mountsOf(attrs docker.Obj) []backup.Mount {
	raw, _ := attrs["Mounts"].([]any)
	out := []backup.Mount{}
	for _, m := range raw {
		o, _ := m.(map[string]any)
		out = append(out, backup.Mount{Type: strOf(o["Type"]), Source: strOf(o["Source"]), Destination: strOf(o["Destination"])})
	}
	return out
}

func asStrings(v any) []string {
	switch xs := v.(type) {
	case []any:
		out := []string{}
		for _, x := range xs {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return xs
	default:
		return nil
	}
}

func strField(v any, k string) string {
	switch o := v.(type) {
	case jsonx.Ordered:
		return o.Str(k)
	case map[string]any:
		s, _ := o[k].(string)
		return s
	default:
		return ""
	}
}

func truthy(v any, k string) bool {
	switch o := v.(type) {
	case jsonx.Ordered:
		x, ok := o.Get(k)
		return ok && pyx.Truthy(x)
	case map[string]any:
		return pyx.Truthy(o[k])
	default:
		return false
	}
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
