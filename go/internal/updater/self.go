package updater

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
	"github.com/boystyle2010/appmanager-pro/go/internal/registry"
	"github.com/boystyle2010/appmanager-pro/go/internal/runmgr"
	"github.com/boystyle2010/appmanager-pro/go/internal/secrets"
	"github.com/boystyle2010/appmanager-pro/go/internal/selfupdate"
)

const helperLaunched = "==> Helper launched! AppManager Pro restarts in a few seconds. The new version is checked and " +
	"rolled back automatically if it does not start; the result appears in Settings → History.\n"

// launchSelf = _trigger_self_update_helper. SelfTrigger thay cho test. nil = Docker thật.
func (u *Service) launchSelf(ctx context.Context, r selfupdate.Request) error {
	if u.SelfTrigger != nil {
		return u.SelfTrigger(ctx, r)
	}
	r.DataDir = u.DataDir
	if r.ComposePath != "" && u.Apps != nil {
		if _, err := u.Apps.ByName(ctx, r.OwnName); err != nil { // cập nhật danh sách file compose của AppManager
			return err
		}
		if files := u.Apps.ComposeFiles(r.OwnName); len(files) > 1 {
			cmd, err := u.Apps.ComposeCmd(r.ComposePath, r.OwnName)
			if err != nil {
				return err
			}
			r.ComposeCmd, r.ComposeFiles = cmd, files
		} else if u.Docker != nil {
			if o, err := u.Docker.InspectContainer(ctx, r.OwnName); err == nil {
				cfg := docker.Labels(docker.M(docker.M(o, "Config"), "Labels"))["com.docker.compose.project.config_files"]
				if _, serr := os.Stat(cfg); strings.Contains(cfg, ",") && serr != nil {
					return fmt.Errorf("AppManager runs from several compose files and not all of them can be read: %s", cfg)
				}
			}
		}
	}
	if u.DB != nil {
		r.HealthWait = u.DB.GetSetting("health_wait_seconds", "25")
		r.Prune = strings.ToLower(u.DB.GetSetting("prune_old_images", "true")) == "true"
		r.BackupDB = func(dest string) error {
			secrets.BakMu.Lock()
			defer secrets.BakMu.Unlock()
			_ = os.Remove(dest)
			q := strings.ReplaceAll(dest, "'", "''")
			_, err := u.DB.Exec("VACUUM INTO '" + q + "'")
			return err
		}
		r.Collect = func() {
			(&selfupdate.Collector{DataDir: u.DataDir, History: u.histBefore, Attach: u.DB.AttachUpdateLog,
				HelperAlive: func() bool { return u.helperAlive(ctx) }}).Collect()
		}
	}
	r.RemoveHelper = func(ctx context.Context) error {
		if u.Docker == nil {
			return nil
		}
		return u.Docker.RemoveContainer(ctx, selfupdate.HelperName)
	}
	r.Running = func() bool { return u.helperAlive(ctx) }
	r.OnAbandon = func(container, title, from, to, mode string) error {
		if u.DB == nil {
			return nil
		}
		return u.DB.AddUpdateHistory(container, title, from, to, mode, "failed",
			"Self-update was replaced before the helper reported a result")
	}
	r.Run = func(ctx context.Context, spec selfupdate.Spec) error {
		if u.Docker == nil {
			return fmt.Errorf("docker is not connected")
		}
		_, err := u.Docker.RunHelper(ctx, docker.HelperSpec{
			Name: spec.Name, Image: spec.Image, WorkingDir: spec.WorkDir, Cmd: spec.Cmd, Env: spec.Env,
			Binds: spec.Binds, Labels: spec.Labels, RestartName: "on-failure", RestartMax: 5,
		})
		return err
	}
	if r.Now.IsZero() && u.Now != nil {
		r.Now = u.Now()
	}
	return selfupdate.Trigger(ctx, r)
}

func (u *Service) helperAlive(ctx context.Context) bool {
	if u.Docker == nil {
		return false
	}
	_, err := u.Docker.InspectContainer(ctx, selfupdate.HelperName)
	return err == nil
}

// TriggerRecreate = _trigger_self_update_helper mode=recreate (sửa compose / thêm thư mục Data).
func (u *Service) TriggerRecreate(ctx context.Context, name, composePath, historyMode, from, to, title string, original *string, attrs docker.Obj, extra jsonx.Ordered) error {
	if title == "" {
		title = "AppManager Pro"
	}
	imageID, imageRef, service, project := selfIDs(attrs)
	return u.launchSelf(ctx, selfupdate.Request{
		ComposePath: composePath, Mode: "recreate", Title: title, From: from, To: to,
		HistoryMode: historyMode, ComposeOriginal: original, OwnName: name, OwnImageID: imageID, OwnID: strOf(attrs["Id"]),
		ImageRef: imageRef, Service: service, ComposeProject: project, Mounts: selfMounts(attrs), Extra: extra,
	})
}

// TriggerRunEdit = trigger_self_run(mode=recreate, yaml_text=...) khi sửa cấu hình docker run của chính AppManager.
func (u *Service) TriggerRunEdit(ctx context.Context, name, yamlText, from, to string, attrs docker.Obj) error {
	imgCfg := map[string]any{}
	if u.Docker != nil {
		if img, err := u.Docker.InspectImage(ctx, docker.S(attrs, "Image")); err == nil {
			imgCfg = docker.M(img, "Config")
		}
	}
	built, err := runmgr.BodyFromYAML(map[string]any(attrs), imgCfg, yamlText, name)
	if err != nil {
		return err
	}
	if err := guardSelfMounts(built, u.DataDir); err != nil {
		return err
	}
	imageID, ref, service, project := selfIDs(attrs)
	extra := jsonx.Ordered{
		{Key: "run_body", Val: built.Body},
		{Key: "run_extra_networks", Val: built.ExtraNetworks},
		{Key: "run_image_ref", Val: strOf(built.Body["Image"])},
	}
	return u.launchSelf(ctx, selfupdate.Request{
		Mode: "recreate", Title: "AppManager Pro", From: from, To: to, HistoryMode: "manual",
		OwnName: name, OwnImageID: imageID, OwnID: strOf(attrs["Id"]), ImageRef: ref, Service: service, ComposeProject: project,
		Mounts: selfMounts(attrs), Extra: extra,
	})
}

func (u *Service) histBefore(container, title, from, to, mode, status, message string) (int64, error) {
	before, _ := u.DB.LastUpdateHistoryID()
	if err := u.DB.AddUpdateHistory(container, title, from, to, mode, status, message); err != nil {
		return before, err
	}
	return before, nil
}

func (u *Service) selfCompose(ctx context.Context, name, title, fromVer, targetVer, mode, composePath, pre, rollback string, attrs docker.Obj, log func(string)) jsonx.Ordered {
	log(fmt.Sprintf("==> Detected self-update for %s.\n", title))
	log("==> Launching detached helper container to pull & recreate...\n")
	imageID, imageRef, service, project := selfIDs(attrs)
	err := u.launchSelf(ctx, selfupdate.Request{
		ComposePath: composePath, Mode: "update", Title: title, From: fromVer, To: targetVer, HistoryMode: mode,
		ComposeOriginal: &rollback, OwnName: name, OwnImageID: imageID, OwnID: strOf(attrs["Id"]), ImageRef: imageRef, Service: service,
		ComposeProject: project, Mounts: selfMounts(attrs),
	})
	if err != nil {
		if werr := pyx.WriteText(composePath, pre); werr != nil {
			log("[ERROR] Cannot restore docker-compose.yml: " + werr.Error() + "\n")
		}
		log("[ERROR] Self-update failed: " + err.Error() + "\n")
		u.history(name, title, fromVer, targetVer, mode, "failed", err.Error())
		return fail(err.Error())
	}
	log(helperLaunched)
	log("__SELF_UPDATE_RELOAD__\n")
	return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "self_update", Val: true}, {Key: "to_version", Val: targetVer}}
}

func (u *Service) selfRun(ctx context.Context, name string, app *apps.App, mode, forceTag string, attrs docker.Obj, log func(string)) jsonx.Ordered {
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
	imgCfg := map[string]any{}
	if u.Docker != nil {
		if img, err := u.Docker.InspectImage(ctx, docker.S(attrs, "Image")); err == nil {
			imgCfg = docker.M(img, "Config")
		}
	}
	built := runmgr.BuildCreateConfig(attrs, imgCfg, imageRef)
	if err := guardSelfMounts(built, u.DataDir); err != nil {
		log("[ERROR] Self-update failed: " + err.Error() + "\n")
		u.history(name, app.Str("title"), app.Str("version"), toVer, mode, "failed", pyx.Cut(err.Error(), 300))
		return fail(err.Error())
	}
	imageID, ref, service, project := selfIDs(attrs)
	if ref == "" {
		ref = app.Str("image")
	}
	extra := jsonx.Ordered{
		{Key: "run_body", Val: built.Body},
		{Key: "run_extra_networks", Val: built.ExtraNetworks},
		{Key: "run_image_ref", Val: strOf(built.Body["Image"])},
	}
	err := u.launchSelf(ctx, selfupdate.Request{
		Mode: "update", Title: "AppManager Pro", From: app.Str("version"), To: toVer, HistoryMode: mode,
		OwnName: name, OwnImageID: imageID, OwnID: strOf(attrs["Id"]), ImageRef: ref, Service: service, ComposeProject: project,
		Mounts: selfMounts(attrs), Extra: extra,
	})
	if err != nil {
		log("[ERROR] Self-update failed: " + err.Error() + "\n")
		u.history(name, app.Str("title"), app.Str("version"), toVer, mode, "failed", pyx.Cut(err.Error(), 300))
		return fail(err.Error())
	}
	log(helperLaunched)
	log("__SELF_UPDATE_RELOAD__\n")
	return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "self_update", Val: true}, {Key: "to_version", Val: toVer}}
}

func guardSelfMounts(b runmgr.Built, dataDir string) error {
	targets := map[string]bool{}
	host, _ := b.Body["HostConfig"].(map[string]any)
	for _, raw := range asStrings(host["Binds"]) {
		if strings.Count(raw, ":") < 1 {
			continue
		}
		parts := strings.Split(raw, ":")
		if len(parts) >= 2 && parts[1] != "" {
			targets[parts[1]] = true
		}
	}
	if ms, ok := host["Mounts"].([]any); ok {
		for _, raw := range ms {
			m, _ := raw.(map[string]any)
			if t := strOf(m["Target"]); t != "" {
				targets[t] = true
			}
		}
	}
	if !targets[dataDir] {
		return fmt.Errorf("The new settings would remove AppManager's data folder (%s); not applied", dataDir)
	}
	if !targets["/var/run/docker.sock"] && !targets["/run/docker.sock"] {
		return fmt.Errorf("The new settings would remove the Docker socket; not applied")
	}
	return nil
}

func selfMounts(attrs docker.Obj) []selfupdate.Mount {
	raw, _ := attrs["Mounts"].([]any)
	out := []selfupdate.Mount{}
	for _, m := range raw {
		o, _ := m.(map[string]any)
		out = append(out, selfupdate.Mount{Type: strOf(o["Type"]), Name: strOf(o["Name"]), Source: strOf(o["Source"]), Destination: strOf(o["Destination"])})
	}
	return out
}

func selfIDs(attrs docker.Obj) (imageID, imageRef, service, project string) {
	imageID = strOf(attrs["Image"])
	cfg, _ := attrs["Config"].(map[string]any)
	imageRef = strOf(cfg["Image"])
	labels, _ := cfg["Labels"].(map[string]any)
	service = strOf(labels["com.docker.compose.service"])
	project = strOf(labels["com.docker.compose.project"])
	return imageID, imageRef, service, project
}
