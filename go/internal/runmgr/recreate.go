package runmgr

import (
	"context"
	"fmt"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// Engine là các lệnh Docker của recreate_stream. Test gán bản giả.
type Engine interface {
	Inspect(ctx context.Context, name string) (docker.Obj, error)
	InspectImage(ctx context.Context, ref string) (docker.Obj, error)
	Remove(ctx context.Context, id string, force, volumes bool) error
	Stop(ctx context.Context, id string, timeout int) error
	Rename(ctx context.Context, id, newName string) error
	Start(ctx context.Context, id string) error
	Create(ctx context.Context, name string, built Built) (string, error)
	List(ctx context.Context) ([]docker.Obj, error)
}

// Result = dict trả về của recreate_stream.
type Result struct {
	OK, Changed, RolledBack bool
	Reason                  string
	OldImageID, NewImageID  string
}

// Request = tham số recreate_stream.
// Pull == nil nghĩa là true (mặc định của Python). AutoRollback == nil nghĩa là true.
type Request struct {
	Name, ImageRef string
	Window         int
	Pull           *bool
	Force          bool
	AutoRollback   *bool
	NetworkMode    string
	DataDir        string
	YamlText       string // sửa cấu hình: dựng body từ YAML trước khi dừng container
	Engine         Engine
	PullFn         func(ctx context.Context, ref string, log func(string)) int
	Wait           func(ctx context.Context, name string, window int) (bool, string)
	Diag           func(ctx context.Context, name string, tail int) (string, error)
}

func (r Request) pulling() bool {
	if r.Pull == nil {
		return true
	}
	return *r.Pull
}

func (r Request) rollbackOn() bool {
	if r.AutoRollback == nil {
		return true
	}
	return *r.AutoRollback
}

// Recreate = recreate_stream().
func Recreate(ctx context.Context, r Request, log func(string)) Result {
	if log == nil {
		log = func(string) {}
	}
	if r.Window <= 0 {
		r.Window = 25
	}
	eng := r.Engine
	old, err := eng.Inspect(ctx, r.Name)
	if err != nil {
		return Result{Reason: fmt.Sprintf("Container not found (%s)", err.Error())}
	}
	labels := docker.Labels(docker.M(docker.M(old, "Config"), "Labels"))
	if apps.ManageKind(labels) != "run" {
		return Result{Reason: "This container is not a docker run container managed by AppManager"}
	}
	if autoRemove(old) {
		return Result{Reason: "The container was started with --rm (Docker deletes it when it stops), so it cannot be recreated safely; nothing was changed"}
	}
	oldImageID := docker.S(old, "Image")
	oldCfg := map[string]any{}
	if img, err := eng.InspectImage(ctx, oldImageID); err == nil {
		oldCfg = m(img, "Config")
	}
	saveSnapshot(r.DataDir, r.Name, old, oldCfg)

	imageRef := r.ImageRef
	doPull := r.pulling()
	var edited *Built
	if strings.TrimSpace(r.YamlText) != "" {
		b, err := BodyFromYAML(old, oldCfg, r.YamlText, r.Name)
		if err != nil {
			return Result{Reason: "Invalid configuration: " + err.Error() + "; nothing was changed"}
		}
		edited = &b
		imageRef = str(b.Body, "Image")
		local := false
		if _, e := eng.InspectImage(ctx, imageRef); e == nil {
			local = true
		}
		cur := str(m(old, "Config"), "Image")
		doPull = doPull && (!local || imageRef != cur)
		r.Force = true
	}
	if doPull {
		log("$ docker pull " + imageRef + "\n")
		rc := 0
		if r.PullFn != nil {
			rc = r.PullFn(ctx, imageRef, log)
		}
		if rc != 0 {
			if _, err := eng.InspectImage(ctx, imageRef); err == nil {
				log("[WARN] docker pull failed; using the image already on this host\n")
			} else {
				return Result{Reason: fmt.Sprintf("docker pull failed (exit %d); nothing was changed", rc)}
			}
		}
	}
	newImage, err := eng.InspectImage(ctx, imageRef)
	if err != nil {
		return Result{Reason: fmt.Sprintf("Image %s is not available (%s); nothing was changed", imageRef, err.Error())}
	}
	newID := docker.S(newImage, "Id")
	if newID == oldImageID && !r.Force {
		log("==> The container already runs this image; nothing to do.\n")
		return Result{OK: true, OldImageID: oldImageID, NewImageID: newID}
	}
	built := BuildCreateConfig(old, oldCfg, imageRef)
	if edited != nil {
		built = *edited
	}
	if r.NetworkMode != "" {
		m(built.Body, "HostConfig")["NetworkMode"] = r.NetworkMode
	}
	if strings.HasPrefix(str(m(built.Body, "HostConfig"), "NetworkMode"), "container:") {
		stripSharedNet(built.Body)
		built.ExtraNetworks = map[string]map[string]any{}
	}
	deps := dependents(ctx, eng, r.Name, docker.S(old, "Id"))
	wasRunning := truthy(m(old, "State")["Running"])
	backup := r.Name + OldSuffix
	oldCID := docker.S(old, "Id")
	if err := clearStale(ctx, eng, r.DataDir, r.Name, backup); err != nil {
		return Result{Reason: err.Error()}
	}
	if err := SavePending(r.DataDir, Pending{Name: r.Name, Leftover: backup, OldID: oldCID, WasRunning: wasRunning}); err != nil {
		return Result{Reason: "Cannot record the update in the data folder: " + err.Error() + "; nothing was changed"}
	}
	stopTimeout := 20
	if n := num(m(old, "Config")["StopTimeout"]); n > 0 {
		stopTimeout = int(n)
	}
	log(fmt.Sprintf("==> Stopping %s and keeping it as %s until the new container works\n", r.Name, backup))
	if wasRunning {
		if err := eng.Stop(ctx, oldCID, stopTimeout); err != nil {
			_ = eng.Start(ctx, oldCID)
			ClearPending(r.DataDir, r.Name)
			return Result{Reason: "Cannot stop / rename the container: " + err.Error()}
		}
	}
	if err := eng.Rename(ctx, oldCID, backup); err != nil {
		if wasRunning {
			_ = eng.Start(ctx, oldCID)
		}
		ClearPending(r.DataDir, r.Name)
		return Result{Reason: "Cannot stop / rename the container: " + err.Error()}
	}
	log(fmt.Sprintf("==> Creating %s from %s with the same settings\n", r.Name, imageRef))
	newCID, cerr := eng.Create(ctx, r.Name, built)
	healthy := true
	reason := "Container created (it was stopped before, so it is left stopped)"
	if cerr != nil {
		healthy = false
		reason = "Cannot create/start the new container: " + pyx.Cut(cerr.Error(), 300)
	} else if wasRunning {
		if err := eng.Start(ctx, newCID); err != nil {
			healthy = false
			reason = "Cannot create/start the new container: " + pyx.Cut(err.Error(), 300)
		} else {
			log(fmt.Sprintf("==> Checking the new container for %ds...\n", r.Window))
			if r.Wait != nil {
				healthy, reason = r.Wait(ctx, r.Name, r.Window)
			} else {
				healthy, reason = true, fmt.Sprintf("Status after %ds: status=running health=-", r.Window)
			}
		}
	}
	log("==> " + reason + "\n")
	if healthy {
		if err := eng.Remove(ctx, oldCID, false, false); err != nil {
			log(fmt.Sprintf("[WARN] Could not remove %s: %s\n", backup, err.Error()))
		} else {
			log(fmt.Sprintf("==> Removed %s (volumes and data kept)\n", backup))
			ClearPending(r.DataDir, r.Name)
		}
		if cur, err := eng.Inspect(ctx, r.Name); err == nil {
			imgCfg := m(newImage, "Config")
			saveSnapshot(r.DataDir, r.Name, cur, imgCfg)
		}
		for _, d := range deps {
			what := "shares this container's network"
			if d.how == "link" {
				what = "is linked to this container (--link)"
			}
			if d.kind != "run" {
				log(fmt.Sprintf("[WARN] %s %s but is managed by %s; recreate it so it uses the new container\n", d.name, what, d.kind))
				continue
			}
			log(fmt.Sprintf("==> %s %s; recreating it to use the new container\n", d.name, what))
			depObj, err := eng.Inspect(ctx, d.name)
			if err != nil {
				log(fmt.Sprintf("[WARN] Could not recreate %s: %s\n", d.name, err.Error()))
				continue
			}
			img, ok := docker.M(depObj, "Config")["Image"].(string)
			if !ok {
				log(fmt.Sprintf("[WARN] Could not recreate %s: 'Image'\n", d.name))
				continue
			}
			mode := ""
			if d.how == "network" {
				mode = "container:" + r.Name
			}
			off := false
			on := r.rollbackOn()
			w := r.Window
			if w > 15 {
				w = 15
			}
			sub := Recreate(ctx, Request{
				Name: d.name, ImageRef: img,
				Window: w, Pull: &off, Force: true, AutoRollback: &on,
				NetworkMode: mode, DataDir: r.DataDir, Engine: eng, PullFn: r.PullFn, Wait: r.Wait, Diag: r.Diag,
			}, log)
			msg := "ok"
			if !sub.OK {
				msg = sub.Reason
			}
			log(fmt.Sprintf("==> %s: %s\n", d.name, msg))
		}
		return Result{OK: true, Changed: true, Reason: reason, OldImageID: oldImageID, NewImageID: newID}
	}
	if newCID != "" && r.Diag != nil {
		if text, err := r.Diag(ctx, r.Name, 40); err == nil && text != "" {
			log(text)
		}
	}
	if !r.rollbackOn() {
		if err := SavePending(r.DataDir, Pending{Name: r.Name, Leftover: backup, OldID: oldCID, WasRunning: wasRunning, Kept: true}); err != nil {
			log("[WARN] Cannot record the kept container: " + err.Error() + "\n")
		}
		log(fmt.Sprintf("==> Automatic rollback is disabled; the previous container is kept as %s (stopped).\n", backup))
		return Result{Reason: reason, OldImageID: oldImageID}
	}
	log("==> Rolling back to the previous container...\n")
	if newCID != "" {
		_ = eng.Remove(ctx, newCID, true, false)
	}
	if err := eng.Rename(ctx, oldCID, r.Name); err != nil {
		return Result{Reason: reason + "; rollback failed: " + err.Error(), OldImageID: oldImageID}
	}
	ClearPending(r.DataDir, r.Name) // tên gốc đã về đúng container cũ
	if wasRunning {
		if err := eng.Start(ctx, oldCID); err != nil {
			return Result{Reason: reason + "; rollback failed: " + err.Error(), OldImageID: oldImageID}
		}
		why := "running"
		ok := true
		if r.Wait != nil {
			ok, why = r.Wait(ctx, r.Name, r.Window)
		}
		log("==> Previous container: " + why + "\n")
		if !ok {
			return Result{Reason: reason + "; previous container: " + why, OldImageID: oldImageID}
		}
	}
	return Result{RolledBack: true, Reason: reason, OldImageID: oldImageID}
}

type dep struct{ name, kind, how string }

func dependents(ctx context.Context, eng Engine, name, cid string) []dep {
	list, err := eng.List(ctx)
	if err != nil {
		return nil
	}
	var out []dep
	for _, c := range list {
		n := docker.Name(c)
		if n == name {
			continue
		}
		host := docker.M(c, "HostConfig")
		kind := apps.ManageKind(docker.Labels(docker.M(docker.M(c, "Config"), "Labels")))
		mode := docker.S(host, "NetworkMode")
		if mode == "container:"+cid || mode == "container:"+name {
			out = append(out, dep{n, kind, "network"})
			continue
		}
		for _, l := range anySlice(host["Links"]) {
			if strings.SplitN(strOf(l), ":", 2)[0] == "/"+name {
				out = append(out, dep{n, kind, "link"})
				break
			}
		}
	}
	return out
}

func autoRemove(attrs docker.Obj) bool {
	return truthy(m(attrs, "HostConfig")["AutoRemove"])
}

func num(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return 0
	}
}
