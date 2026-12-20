package updater

import (
	"context"
	"fmt"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/backup"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
	"github.com/boystyle2010/appmanager-pro/go/internal/registry"
	"github.com/boystyle2010/appmanager-pro/go/internal/runmgr"
)

// updateRun = _update_run_app().
func (u *Service) updateRun(ctx context.Context, name string, app *apps.App, attrs docker.Obj, mode, forceTag string, log func(string)) jsonx.Ordered {
	title := app.Str("title")
	fromVer := app.Str("version")
	tag := forceTag
	if tag == "" {
		tag = app.Str("target_tag")
	}
	imageRef := app.Str("image")
	if tag != "" {
		imageRef = runmgr.ImageRefWithTag(app.Str("image"), tag)
	}
	var targetVer string
	if forceTag != "" {
		targetVer = runForceVersion(app, forceTag)
		log(fmt.Sprintf("==> Switching image: %s -> %s\n", app.Str("image"), imageRef))
	} else {
		targetVer = app.Str("remote_version")
		if targetVer == "" {
			targetVer = tag
		}
		if targetVer == "" {
			targetVer = "latest"
		}
		if tag != "" {
			log(fmt.Sprintf("==> Pinned tag: %s -> %s\n", app.Str("image"), imageRef))
		}
	}
	log(fmt.Sprintf("==> Updating %s (%s) — docker run container, recreated with the same settings\n\n", title, name))

	window := u.healthWindow()
	backupName := ""
	if u.flag("backup_before_update", "true") {
		where := app.Str("appdata_path")
		if where == "" {
			where = "no config folder"
		}
		log(fmt.Sprintf("==> Backing up image + container settings and config files (%s)...\n", where))
		maxMB, keep, fileMax := u.backupLimits()
		fm := fileMax
		if fm < 1 {
			fm = 1
		}
		snap := u.runSnapshot(ctx, name, attrs)
		var mounts []backup.Mount
		if snap != nil {
			mounts = mountsOf(asObj(snap["attrs"]))
		}
		var bres jsonx.Ordered
		if u.Backup != nil {
			bres = u.Backup.Create(backup.CreateOptions{
				Container: name, SourceDir: app.Str("appdata_path"), Version: fromVer,
				MaxMB: maxMB, Keep: keep, Mounts: mounts, FileMaxMB: fm,
				ImageID: app.Str("image_id"), ImageDigest: firstDigest(field(app, "local_digests")), ImageRef: app.Str("image"),
				RunSnapshot: snap,
			})
		} else {
			bres = jsonx.Ordered{{Key: "ok", Val: false}, {Key: "message", Val: "backup is not configured"}}
		}
		if truthy(bres, "ok") {
			backupName = strField(bres, "file")
			log(fmt.Sprintf("==> %s — archive %s\n\n", strField(bres, "message"), strField(bres, "size")))
		} else {
			log(fmt.Sprintf("==> [WARN] %s — continuing without backup\n\n", strField(bres, "message")))
		}
	}

	eng := u.RunEngine
	if eng == nil && u.Docker != nil {
		eng = runmgr.DockerEngine{C: u.Docker}
	}
	if eng == nil {
		panic(fmt.Errorf("docker is not connected"))
	}
	auto := u.flag("auto_rollback", "true")
	res := runmgr.Recreate(ctx, runmgr.Request{
		Name: name, ImageRef: imageRef, Window: window, Force: forceTag != "" || mode == "manual",
		AutoRollback: &auto, DataDir: u.DataDir, Engine: eng,
		PullFn: func(ctx context.Context, ref string, lg func(string)) int {
			return u.RunCmd(ctx, []string{"docker", "pull", ref}, "", lg)
		},
		Wait: func(ctx context.Context, n string, w int) (bool, string) {
			return u.WaitHealthy(ctx, n, log, w, nil)
		},
		Diag: func(ctx context.Context, n string, tail int) (string, error) {
			if u.RunDiag != nil {
				return u.RunDiag(ctx, n, tail), nil
			}
			return u.diagnosticsTail(ctx, n, tail)
		},
	}, log)

	if !res.OK && !res.RolledBack && backupName != "" && auto && !strings.Contains(res.Reason, "nothing was changed") {
		log(fmt.Sprintf("==> The previous container does not start with the current config files; restoring %s...\n", backupName))
		rr := u.restoreRunBackup(ctx, name, backupName)
		for _, line := range logLines(rr) {
			log("    " + line + "\n")
		}
		running := false
		if st, err := u.probe(ctx, name); err == nil {
			running = st.Status == "running" && !st.Restarting
		}
		if truthy(rr, "ok") && running {
			res.RolledBack = true
			res.Reason = fmt.Sprintf("%s; config files restored from %s", res.Reason, backupName)
		}
	}
	log("==> Refreshing update status...\n")
	u.refresh(ctx, name)
	if res.OK {
		if res.Changed && u.flag("prune_old_images", "true") {
			if msg := u.prune(ctx, res.OldImageID, res.NewImageID); msg != "" {
				log("==> " + msg + "\n")
			}
		}
		refreshed, _, rerr := u.lookup(ctx, name)
		if rerr != nil {
			panic(rerr)
		}
		runningVer := ""
		if refreshed != nil {
			runningVer = refreshed.Str("version")
		}
		newVer := FinalVersion(runningVer, targetVer, forceTagOr(forceTag, tag))
		msg := "Already up to date"
		if res.Changed {
			msg = "Recreated (docker run)"
		}
		u.history(name, title, fromVer, newVer, mode, "success", msg)
		log(fmt.Sprintf("\n✅ %s updated successfully (%s -> %s)!\n", title, fromVer, newVer))
		return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "from_version", Val: fromVer}, {Key: "to_version", Val: newVer}}
	}
	reason := res.Reason
	if reason == "" {
		reason = "Update failed"
	}
	if res.RolledBack {
		u.history(name, title, fromVer, targetVer, mode, "rolled_back", pyx.Cut(fmt.Sprintf("Update failed (%s); previous container restored", reason), 300))
		log("\n↩️ Rolled back: the previous container is running again.\n")
		back := fromVer
		if back == "" {
			back = "previous version"
		}
		return fail(fmt.Sprintf("Update failed (%s); rolled back to %s", reason, back))
	}
	u.history(name, title, fromVer, targetVer, mode, "failed", pyx.Cut(reason, 300))
	log("\n[ERROR] " + reason + "\n")
	return fail(reason)
}

func forceTagOr(force, tag string) string {
	if force != "" {
		return force
	}
	return tag
}

// runForceVersion = ch.get("version") or pinned_version_label or force_tag.
func runForceVersion(app *apps.App, forceTag string) string {
	v, _ := app.Get("channels")
	list, _ := v.([]any)
	for _, c := range list {
		ver, tag, ok := channelVer(c)
		if ok && tag == forceTag && ver != "" {
			return ver
		}
	}
	if p := registry.PinnedVersionLabel(forceTag); p != "" {
		return p
	}
	return forceTag
}

func channelVer(c any) (ver, tag string, ok bool) {
	switch m := c.(type) {
	case jsonx.Ordered:
		return m.Str("version"), m.Str("tag"), true
	case map[string]any:
		ver, _ = m["version"].(string)
		tag, _ = m["tag"].(string)
		return ver, tag, true
	default:
		panic(fmt.Sprintf("channel is not an object (%T)", c))
	}
}

func (u *Service) runSnapshot(ctx context.Context, name string, attrs docker.Obj) map[string]any {
	eng := u.RunEngine
	if eng == nil && u.Docker != nil {
		eng = runmgr.DockerEngine{C: u.Docker}
	}
	if eng == nil {
		return nil
	}
	if attrs == nil {
		o, err := eng.Inspect(ctx, name)
		if err != nil {
			return nil
		}
		attrs = o
	}
	imgCfg := map[string]any{}
	if img, err := eng.InspectImage(ctx, docker.S(attrs, "Image")); err == nil {
		imgCfg = docker.M(img, "Config")
	}
	return map[string]any{"saved": u.now().Unix(), "attrs": map[string]any(attrs), "image_config": imgCfg}
}

func (u *Service) restoreRunBackup(ctx context.Context, name, file string) any {
	if u.RunRestoreFn != nil {
		return u.RunRestoreFn(ctx, name, file)
	}
	if u.Backup == nil {
		return map[string]any{"ok": false, "error": "backup is not configured"}
	}
	res, err := u.Backup.Restore(ctx, name, file, backup.RestoreOptions{Start: true, Version: true})
	if err != nil {
		panic(err)
	}
	return res
}

func logLines(v any) []string {
	var raw any
	switch o := v.(type) {
	case jsonx.Ordered:
		raw, _ = o.Get("log")
	case map[string]any:
		raw = o["log"]
	}
	return asStrings(raw)
}

func asObj(v any) docker.Obj {
	if m, ok := v.(map[string]any); ok && m != nil {
		return m
	}
	return docker.Obj{}
}
