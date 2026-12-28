package httpapi

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/boystyle2010/appmanager-pro/go/internal/compose"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/runmgr"
	"github.com/boystyle2010/appmanager-pro/go/internal/updater"
)

func (s *Server) composeRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /api/deploy/generate", s.apiDeployGenerate)
	m.HandleFunc("POST /api/deploy/validate", s.apiDeployValidate)
	m.HandleFunc("GET /api/apps/{container_name}/compose", s.apiGetCompose)
	m.HandleFunc("POST /api/apps/{container_name}/compose/to-yaml", s.apiComposeToYAML)
	m.HandleFunc("POST /api/apps/{container_name}/compose/to-ui", s.apiComposeToUI)
	m.HandleFunc("POST /api/apps/{container_name}/compose/duplicates", s.apiComposeDuplicates)
	m.HandleFunc("GET /api/apps/{container_name}/compose/apply-status", s.apiApplyStatus)
	m.HandleFunc("POST /api/apps/{container_name}/compose/apply", s.apiApplyCompose)
	m.HandleFunc("POST /api/apps/{container_name}/compose/validate", s.apiValidateCompose)
	m.HandleFunc("POST /api/apps/{container_name}/compose/rollback", s.apiRollbackCompose)
	m.HandleFunc("GET /api/apps/{container_name}/uninstall-check", s.apiUninstallCheck)
	m.HandleFunc("POST /api/apps/{container_name}/uninstall", s.apiUninstall)
	m.HandleFunc("GET /api/apps/{container_name}/compose-convert", s.apiConvertPreview)
	m.HandleFunc("POST /api/apps/{container_name}/compose-convert", s.apiConvert)
	m.HandleFunc("GET /api/apps/{container_name}/run-command", s.apiRunCommand)
}

func (s *Server) healthWindow() int {
	raw := s.db.GetSetting("health_wait_seconds", "25")
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if raw == "" || err != nil {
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

// validateSet = kiểm tra compose của một app đang có: app chạy từ nhiều file thì kiểm tra cùng các file còn lại.
func validateSet(path string) func(base []string, err error) func(text, dir string) (bool, string) {
	return func(base []string, err error) func(text, dir string) (bool, string) {
		return func(text, dir string) (bool, string) {
			if err != nil {
				return false, err.Error()
			}
			return compose.ValidateComposeSet(text, dir, path, base)
		}
	}
}

// runRequest: sửa cấu hình app docker run — kiểm tra container mới, chẩn đoán và tải image khi sửa cấu hình app docker run.
func (s *Server) runRequest(name, image, yaml string, window int, rollback *bool, log func(string)) runmgr.Request {
	return runmgr.Request{
		Name: name, ImageRef: image, Window: window, YamlText: yaml, AutoRollback: rollback,
		DataDir: s.cfg.DataDir, Engine: runmgr.DockerEngine{C: s.docker}, Pull: boolPtr(true),
		PullFn: func(_ context.Context, ref string, lg func(string)) int {
			return runStream([]string{"docker", "pull", ref}, "", lg)
		},
		Wait: func(ctx context.Context, n string, w int) (bool, string) {
			return s.upd.WaitHealthyMax(ctx, n, log, w, nil, updater.SaveMaxWait)
		},
		Diag: func(ctx context.Context, n string, _ int) (string, error) { return s.upd.Diagnostics(ctx, n), nil },
	}
}

func (s *Server) applier(name, path string) *compose.Applier {
	// dựng MỘT lần: danh sách app được đọc lại liên tục, lúc trả lại phải chạy đúng các file như lúc áp dụng (FIX-60)
	var base []string
	var baseErr error
	if path != "" {
		base, baseErr = s.apps.ComposeCmd(path, name)
	}
	a := &compose.Applier{
		DataDir:  s.cfg.DataDir,
		Shared:   &s.applyState,
		TryLock:  updater.TryLock,
		Held:     updater.Held,
		Validate: validateSet(path)(base, baseErr),
		Window:   s.healthWindow,
		Up: func(name, _, dir string, extra []string) (int, string) {
			if err := cmp.Or(baseErr, apps.CheckComposeFiles(base, name)); err != nil {
				return 1, "[ERROR] " + err.Error()
			}
			cmd := append(slices.Clone(base), "up", "-d", "--remove-orphans")
			cmd = append(cmd, extra...)
			return runCapture(cmd, dir)
		},
		Probe: func(name string) (compose.Probe, error) {
			p, err := updater.ProbeContainer(context.Background(), s.docker, name)
			if err != nil {
				return compose.Probe{}, err
			}
			return compose.Probe{ID: p.ID, Status: p.Status, Health: p.Health, Restarting: p.Restarting, RestartCount: p.RestartCount, ExitCode: p.ExitCode, HCLimit: p.HCLimit}, nil
		},
		Diag: func(name string) string { return s.upd.Diagnostics(context.Background(), name) },
		History: func(name, title, version, status, message string) {
			_ = s.db.AddUpdateHistory(name, title, version, version, "config", status, message)
		},
		AutoRollback: func() bool { return strings.ToLower(s.db.GetSetting("auto_rollback", "true")) == "true" },
	}
	a.Wait = func(name string, log func(string), window int, base *compose.Probe) (bool, string) {
		var b *updater.Probe
		if base != nil {
			b = &updater.Probe{ID: base.ID, Status: base.Status, Health: base.Health, Restarting: base.Restarting, RestartCount: base.RestartCount, ExitCode: base.ExitCode}
		}
		ctx := updater.WithHealthProgress(context.Background(), func(waited, total int, hc bool) {
			a.SetState(a.ProgressName(), "phase", "check", "waited", waited, "total", total, "hc", hc)
		})
		return s.upd.WaitHealthyMax(ctx, name, log, window, b, updater.SaveMaxWait)
	}
	a.Recreate = func(name, image, yaml string, window int, rollback bool, log func(string)) (bool, bool, string) {
		res := runmgr.Recreate(context.Background(), s.runRequest(name, image, yaml, window, &rollback, log), log)
		return res.OK, res.RolledBack, res.Reason
	}
	a.Self = func(name, path, title, version, rollback, _ string) error {
		attrs, err := s.docker.InspectContainer(context.Background(), name)
		if err != nil {
			return err
		}
		orig := rollback
		t := title
		if t == "" {
			t = "AppManager Pro"
		}
		return s.upd.TriggerRecreate(context.Background(), name, path, "manual", version, "compose edit", t, &orig, attrs, nil)
	}
	a.SelfRun = func(yaml string) error {
		ctx := context.Background()
		name, err := ownContainerName(ctx, s.docker)
		if err != nil {
			return err
		}
		attrs, err := s.docker.InspectContainer(ctx, name)
		if err != nil {
			return err
		}
		return s.upd.TriggerRunEdit(ctx, name, yaml, "", "", attrs)
	}
	return a
}

func boolPtr(b bool) *bool { return &b }

func runCapture(cmd []string, dir string) (int, string) {
	if len(cmd) == 0 {
		return 127, "exec: no command"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		if text != "" {
			text += "\n"
		}
		return 124, text + "command timed out after 20 minutes"
	}
	rc := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			rc = ee.ExitCode()
		} else {
			rc = 127
		}
	}
	return rc, text
}

func (s *Server) apiApplyStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, 200, s.applier("", "").Status(r.PathValue("container_name")))
}

func (s *Server) apiApplyCompose(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "raw_yaml", kind: kStr, required: true}})
	if !ok {
		return
	}
	name := r.PathValue("container_name")
	app, err := s.apps.ByName(r.Context(), name)
	if err != nil || app == nil {
		errorJSON(w, 400, "Container not found")
		s.audit(r, user.Str("username"), "compose_apply", name, "Container not found", false)
		return
	}
	a := s.applier(name, app.ComposePath)
	var res jsonx.Ordered
	if app.Str("manage") == "run" {
		res = a.ApplyRun(name, app.Str("title"), app.Str("version"), app.Str("image"), b.str("raw_yaml"), appBool(app.Ordered, "is_self"))
	} else {
		path := app.Str("compose_path")
		if path == "" {
			res = jsonx.Ordered{{Key: "ok", Val: false}, {Key: "error", Val: "No docker-compose.yml found"}}
		} else {
			res = a.Apply(name, app.Str("title"), app.Str("version"), app.Str("service"), path, b.str("raw_yaml"), appBool(app.Ordered, "is_self"))
		}
	}
	s.audit(r, user.Str("username"), "compose_apply", name, res.Str("error"), truthy(res, "ok"))
	if !truthy(res, "ok") {
		writeJSON(w, 400, jsonx.Ordered{{Key: "detail", Val: orStr(res.Str("error"), "Apply failed")}, {Key: "logs", Val: res.Str("logs")}})
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) apiRollbackCompose(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "filename", kind: kStr, required: true}})
	if !ok {
		return
	}
	name := r.PathValue("container_name")
	text, err := compose.ReadBackup(s.cfg.DataDir, name, b.str("filename"))
	if err != nil {
		errorJSON(w, 400, "Backup file not found")
		s.audit(r, user.Str("username"), "compose_rollback", name, b.str("filename"), false)
		return
	}
	r2 := r.Clone(r.Context())
	_ = r2
	app, aerr := s.apps.ByName(r.Context(), name)
	if aerr != nil || app == nil {
		errorJSON(w, 400, "Container not found")
		return
	}
	res := s.applier(name, app.ComposePath).Apply(name, app.Str("title"), app.Str("version"), app.Str("service"), app.Str("compose_path"), text, appBool(app.Ordered, "is_self"))
	s.audit(r, user.Str("username"), "compose_rollback", name, b.str("filename"), truthy(res, "ok"))
	if !truthy(res, "ok") {
		errorJSON(w, 400, orStr(res.Str("error"), "Rollback failed"))
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) apiDeployGenerate(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	raw, err := readRaw(r)
	if err != nil {
		errorJSON(w, 400, "Cannot read request body")
		return
	}
	form, ok := decodeObject(w, raw)
	if !ok {
		return
	}
	if _, present := form["image"]; !present {
		validationError(w, []any{verr("missing", []any{"body", "image"}, "Field required", nil)})
		return
	}
	yamlText, id, err := compose.GenerateDeployYAML(form)
	if err != nil {
		errorJSON(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "raw_yaml", Val: yamlText}, {Key: "app_id", Val: id}})
}

func (s *Server) apiDeployValidate(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "raw_yaml", kind: kStr, required: true}})
	if !ok {
		return
	}
	good, msg := compose.ValidateCompose(b.str("raw_yaml"), s.cfg.DataDir)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: good}, {Key: "message", Val: msg}, {Key: "problems", Val: s.problems(b.str("raw_yaml"), good, msg)}})
}

func (s *Server) apiValidateCompose(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "raw_yaml", kind: kStr, required: true}})
	if !ok {
		return
	}
	name := r.PathValue("container_name")
	app, err := s.apps.ByName(r.Context(), name)
	text := b.str("raw_yaml")
	if err == nil && app != nil && app.Str("manage") == "run" {
		msg, ok := s.validateRunYAML(r.Context(), name, text)
		if ok {
			writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "message", Val: msg}})
			return
		}
		writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: false}, {Key: "message", Val: cut(msg, 300)}, {Key: "problems", Val: s.problems(text, false, msg)}})
		return
	}
	if err != nil || app == nil || app.Str("compose_path") == "" {
		errorJSON(w, 404, "Compose file not found")
		return
	}
	good, msg := validateSet(app.ComposePath)(s.apps.ComposeCmd(app.ComposePath, name))(text, dirOf(app.ComposePath))
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: good}, {Key: "message", Val: msg}, {Key: "problems", Val: s.problems(text, good, msg)}})
}

func (s *Server) problems(text string, ok bool, msg string) []any {
	if ok {
		return []any{}
	}
	found := compose.Lint(text)
	var errs int
	out := make([]any, 0, len(found))
	for _, p := range found {
		out = append(out, p)
		if p.Str("sev") == "error" {
			errs++
		}
	}
	if errs > 0 {
		return out
	}
	for _, p := range compose.LocateComposeError(text, msg) {
		out = append(out, p)
	}
	return out
}

func (s *Server) validateRunYAML(ctx context.Context, name, text string) (string, bool) {
	attrs, err := s.docker.InspectContainer(ctx, name)
	if err != nil {
		return err.Error(), false
	}
	imgCfg := map[string]any{}
	if img, err := s.docker.InspectImage(ctx, docker.S(attrs, "Image")); err == nil {
		imgCfg = docker.M(img, "Config")
	}
	if _, err := runmgr.BodyFromYAML(attrs, imgCfg, text, name); err != nil {
		return err.Error(), false
	}
	return "OK", true
}

func (s *Server) uninstaller() *compose.Uninstaller {
	return &compose.Uninstaller{
		CasaDir: s.cfg.CasaOSAppsDir, AppDataDir: s.cfg.AppDataDir,
		Lookup: func(name string) (compose.AppInfo, bool) {
			app, err := s.apps.ByName(context.Background(), name)
			if err != nil || app == nil {
				return compose.AppInfo{}, false
			}
			var binds []string
			if attrs, err := s.docker.InspectContainer(context.Background(), app.Str("name")); err == nil {
				mounts, _ := attrs["Mounts"].([]any)
				for _, x := range mounts {
					if m, _ := x.(map[string]any); m["Type"] == "bind" {
						src, _ := m["Source"].(string)
						binds = append(binds, src)
					}
				}
			}
			return compose.AppInfo{
				Binds: binds,
				Name:  app.Str("name"), Title: app.Str("title"), Image: app.Str("image"), ImageID: app.Str("image_id"),
				Project: app.Str("project"), Service: app.Str("service"), ComposePath: app.Str("compose_path"),
				AppData: app.Str("appdata_path"), Manage: app.Str("manage"), IsSelf: appBool(app.Ordered, "is_self"),
			}, true
		},
		ImageUsers: func(id, except string) []compose.ImageUserInfo {
			xs, err := s.docker.ImageUsers(context.Background(), id, except)
			if err != nil {
				return nil
			}
			out := make([]compose.ImageUserInfo, len(xs))
			for i, x := range xs {
				out[i] = compose.ImageUserInfo{Name: x.Name, Status: x.Status, IsSelf: x.IsSelf}
			}
			return out
		},
		FolderUsers: func(path, except string) ([]string, error) {
			return s.docker.FolderUsers(context.Background(), path, s.cfg.AppDataDir, except)
		},
		StackNames: func(project, except string) []string {
			list, err := s.docker.Containers(context.Background(), true)
			if err != nil {
				return nil
			}
			var names []string
			for _, o := range list {
				if docker.Labels(docker.M(docker.M(o, "Config"), "Labels"))["com.docker.compose.project"] == project && docker.Name(o) != except {
					names = append(names, docker.Name(o))
				}
			}
			return names
		},
		ComposeCmd: s.apps.ComposeCmd,
		Released: func(n string) string {
			return runmgr.ReleaseUninstalled(context.Background(), runmgr.DockerEngine{C: s.docker}, s.cfg.DataDir, n)
		},
		Run: func(cmd []string, cwd string) (int, string) { return runCapture(cmd, cwd) },
		StopRemove: func(name string, removeImage bool, imageID string) error {
			ctx := context.Background()
			_ = s.docker.StopWait(ctx, name, 15)
			if err := s.docker.RemoveContainerOpts(ctx, name, true, false); err != nil {
				return err
			}
			if removeImage && imageID != "" {
				_ = s.docker.RemoveImage(ctx, imageID)
			}
			return nil
		},
		RemoveImage: func(id string) (string, error) {
			if err := s.docker.RemoveImage(context.Background(), id); err != nil {
				return "", err
			}
			return "Removed image.", nil
		},
	}
}

func (s *Server) apiUninstallCheck(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	res := s.uninstaller().Check(r.PathValue("container_name"))
	if res["ok"] != true {
		errorJSON(w, 404, fmt.Sprint(orAny(res["error"], "Not found")))
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) apiUninstall(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{
		{name: "remove_compose", kind: kBool, def: true},
		{name: "remove_images", kind: kBool, def: false},
		{name: "remove_appdata", kind: kBool, def: false},
		{name: "confirm_name", kind: kStr, def: ""},
		{name: "remove_image_users", kind: kStrList, def: []any{}},
	})
	if !ok {
		return
	}
	name := r.PathValue("container_name")
	var users []string
	if xs, ok := b["remove_image_users"].([]any); ok {
		for _, x := range xs {
			if s, ok := x.(string); ok {
				users = append(users, s)
			}
		}
	}
	res := s.uninstaller().Uninstall(name, b.boolean("remove_compose"), b.boolean("remove_images"), b.boolean("remove_appdata"), b.str("confirm_name"), users)
	s.audit(r, user.Str("username"), "uninstall", name,
		fmt.Sprintf("compose=%v images=%v appdata=%v also=%s", b.boolean("remove_compose"), b.boolean("remove_images"), b.boolean("remove_appdata"), cut(strings.Join(users, ","), 200)),
		res["ok"] == true)
	if res["ok"] != true {
		errorJSON(w, 400, fmt.Sprint(orAny(res["error"], "Uninstall failed")))
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) apiConvertPreview(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	name := r.PathValue("container_name")
	attrs, err := s.docker.InspectContainer(r.Context(), name)
	if err != nil {
		errorJSON(w, 404, "Cannot read the container: "+cut(err.Error(), 200))
		return
	}
	imgCfg := map[string]any{}
	if img, err := s.docker.InspectImage(r.Context(), docker.S(attrs, "Image")); err == nil {
		imgCfg = docker.M(img, "Config")
	}
	res, err := compose.GenerateCompose(docker.Name(attrs), attrs, imgCfg, s.cfg.AppDataDir)
	if err != nil {
		errorJSON(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) apiConvert(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "folder", kind: kStr, required: true}, {name: "yaml", kind: kStr, required: true}})
	if !ok {
		return
	}
	name := r.PathValue("container_name")
	app, err := s.apps.ByName(r.Context(), name)
	if err != nil || app == nil {
		errorJSON(w, 404, "App not found")
		return
	}
	if appBool(app.Ordered, "is_self") {
		errorJSON(w, 400, "AppManager itself cannot be converted here")
		return
	}
	if len(b.str("yaml")) > 200000 {
		errorJSON(w, 400, "docker-compose.yml is too large")
		return
	}
	var chunks []string
	c := &compose.Converter{
		Inspect: func(n string) (map[string]any, error) { return s.docker.InspectContainer(context.Background(), n) },
		Stop:    func(n string) error { return s.docker.StopWait(context.Background(), n, 20) },
		Rename:  func(a, b string) error { return s.docker.Rename(context.Background(), a, b) },
		Start:   func(n string) error { return s.docker.Action(context.Background(), n, "start") },
		Work:    runmgr.Work,
		Stale: func(n string) (string, error) {
			p := runmgr.LoadPending(s.cfg.DataDir, n)
			if p == nil {
				return "", nil
			}
			return runmgr.ClearStale(context.Background(), runmgr.DockerEngine{C: s.docker}, s.cfg.DataDir, n, p.Leftover)
		},
		Finish: func(n, leftover, id string, wasRunning bool) string {
			return runmgr.FinishOld(context.Background(), runmgr.DockerEngine{C: s.docker}, s.cfg.DataDir, n, leftover, id, wasRunning)
		},
		Hold: func(n, leftover, id string, wasRunning bool) error {
			return runmgr.SavePending(s.cfg.DataDir, runmgr.Pending{Name: n, Leftover: leftover, OldID: id, WasRunning: wasRunning})
		},
		Release: func(n string) { runmgr.ClearPending(s.cfg.DataDir, n) },
		Run: func(cmd []string, cwd string, log func(string)) int {
			rc, out := runCapture(cmd, cwd)
			if out != "" {
				log(out + "\n")
			}
			return rc
		},
		Wait: func(n string, log func(string)) (bool, string) {
			return s.upd.WaitHealthy(context.Background(), n, log, 30, nil)
		},
		Diag: func(n string) string { return s.upd.Diagnostics(context.Background(), n) },
	}
	res := c.Convert(name, strings.TrimSpace(b.str("folder")), b.str("yaml"), func(t string) { chunks = append(chunks, t) })
	detail := fmt.Sprint(orAny(res["error"], res["compose_path"]))
	s.audit(r, user.Str("username"), "compose_convert", name, detail, res["ok"] == true)
	log := strings.Join(chunks, "")
	if len(log) > 20000 {
		log = log[len(log)-20000:]
	}
	res["log"] = log
	writeJSON(w, 200, res)
}

func (s *Server) apiGetCompose(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	name := r.PathValue("container_name")
	app, err := s.apps.ByName(r.Context(), name)
	if err != nil {
		errorJSON(w, 400, err.Error())
		return
	}
	if app == nil {
		errorJSON(w, 404, "Container not found")
		return
	}
	if app.Str("manage") == "run" {
		attrs, err := s.docker.InspectContainer(r.Context(), name)
		if err != nil {
			errorJSON(w, 400, err.Error())
			return
		}
		imgCfg := map[string]any{}
		if img, err := s.docker.InspectImage(r.Context(), docker.S(attrs, "Image")); err == nil {
			imgCfg = docker.M(img, "Config")
		}
		gen, err := compose.GenerateCompose(docker.Name(attrs), attrs, imgCfg, s.cfg.AppDataDir)
		if err != nil {
			errorJSON(w, 400, err.Error())
			return
		}
		yamlText, _ := gen["yaml"].(string)
		ui, err := compose.ParseYAMLToUI(yamlText, "")
		if err != nil {
			errorJSON(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, jsonx.Ordered{
			{Key: "app", Val: app.Ordered}, {Key: "compose_path", Val: ""}, {Key: "run_mode", Val: true},
			{Key: "raw_yaml", Val: yamlText}, {Key: "ui", Val: ui}, {Key: "backups", Val: []any{}},
			{Key: "other_compose_files", Val: []any{}}, {Key: "skipped_compose_files", Val: []any{}},
		})
		return
	}
	path := app.Str("compose_path")
	st, sterr := os.Stat(path)
	if path == "" || sterr != nil || st.IsDir() {
		errorJSON(w, 404, "No docker-compose.yml found for this container")
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		errorJSON(w, 400, err.Error())
		return
	}
	pref := r.URL.Query().Get("service")
	if pref == "" {
		pref = app.Str("service")
	}
	ui, err := compose.ParseYAMLToUI(string(raw), pref)
	if err != nil {
		errorJSON(w, 400, err.Error())
		return
	}
	names := []string{app.Str("project"), name, dirBase(path)}
	get := func(k string) string { return s.db.GetSetting(k, "") }
	visible := compose.VisibleDuplicates(name, path, names, s.cfg.CasaOSAppsDir, s.cfg.AppDataDir, get, s.apps.ComposeFiles(name)...)
	var skipped []string
	if len(visible) == 0 {
		skipped = compose.FindOtherComposeFiles(path, names, s.cfg.CasaOSAppsDir, s.cfg.AppDataDir, s.apps.ComposeFiles(name)...)
	}
	writeJSON(w, 200, jsonx.Ordered{
		{Key: "app", Val: app.Ordered}, {Key: "compose_path", Val: path}, {Key: "raw_yaml", Val: string(raw)},
		{Key: "ui", Val: ui}, {Key: "backups", Val: compose.ListBackups(s.cfg.DataDir, name)},
		{Key: "other_compose_files", Val: strSlice(visible)}, {Key: "skipped_compose_files", Val: strSlice(skipped)},
	})
}

func (s *Server) apiComposeToYAML(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "base_yaml", kind: kStr, required: true}, {name: "ui", kind: kODict, required: true}})
	if !ok {
		return
	}
	out, err := compose.MergeUIIntoYAML(b.str("base_yaml"), b["ui"])
	if err != nil {
		errorJSON(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "raw_yaml", Val: out}})
}

func (s *Server) apiComposeToUI(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "raw_yaml", kind: kStr, required: true}, {name: "selected_service", kind: kStr}})
	if !ok {
		return
	}
	ui, err := compose.ParseYAMLToUI(b.str("raw_yaml"), b.str("selected_service"))
	if err != nil {
		errorJSON(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "ui", Val: ui}})
}

func (s *Server) apiComposeDuplicates(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "action", kind: kStr, required: true}})
	if !ok {
		return
	}
	name := r.PathValue("container_name")
	app, err := s.apps.ByName(r.Context(), name)
	in := compose.DupInput{
		Name: name, Action: b.str("action"), Found: err == nil && app != nil,
		CasaDir: s.cfg.CasaOSAppsDir, AppDataDir: s.cfg.AppDataDir, DataDir: s.cfg.DataDir,
		Get:     func(k string) string { return s.db.GetSetting(k, "") },
		Set:     func(k, v string) { _ = s.db.SetSetting(k, v) },
		GetGood: s.snap.GetGood,
		SaveGood: func(n, path, text string) {
			t := text
			s.snap.SaveGood(n, path, &t)
		},
		Backup: func(n, content string) error { return compose.SaveComposeCopy(s.cfg.DataDir, n, content) },
	}
	if app != nil {
		in.Project = app.Str("project")
		in.ComposePath = app.ComposePath
		in.Own = s.apps.ComposeFiles(name)
		in.Validate = validateSet(app.ComposePath)(s.apps.ComposeCmd(app.ComposePath, name))
	}
	if err == nil && app != nil && s.docker != nil {
		p, perr := updater.ProbeContainer(r.Context(), s.docker, name)
		in.Status, in.Health, in.Restarting, in.ProbeErr = p.Status, p.Health, p.Restarting, perr
		if attrs, aerr := s.docker.InspectContainer(r.Context(), name); aerr == nil {
			in.Attrs = attrs
		}
	} else if err != nil {
		in.ProbeErr = err
		in.Found = false
	}
	res := compose.ResolveDuplicates(in)
	s.audit(r, user.Str("username"), "compose_dup_"+b.str("action"), name, res.Str("error"), truthy(res, "ok"))
	if !truthy(res, "ok") {
		errorJSON(w, 400, orStr(res.Str("error"), "Failed"))
		return
	}
	writeJSON(w, 200, res)
}

func dirBase(path string) string { return filepath.Base(filepath.Dir(path)) }

func strSlice(ss []string) []any {
	if ss == nil {
		return []any{}
	}
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func (s *Server) apiRunCommand(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	name := r.PathValue("container_name")
	attrs, err := s.docker.InspectContainer(r.Context(), name)
	if err != nil {
		errorJSON(w, 404, "Cannot read the container: "+cut(err.Error(), 200))
		return
	}
	imgCfg := map[string]any{}
	if img, err := s.docker.InspectImage(r.Context(), docker.S(attrs, "Image")); err == nil {
		imgCfg = docker.M(img, "Config")
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "command", Val: runmgr.DockerRunCommand(attrs, imgCfg)}})
}

func (s *Server) wsDeploy(w http.ResponseWriter, r *http.Request) {
	conn, user := s.wsAccept(w, r)
	if conn == nil {
		return
	}
	defer conn.CloseNow()
	ctx := context.Background()
	_, msg, err := conn.Read(ctx)
	if err != nil {
		return
	}
	send := func(text string) { _ = conn.Write(ctx, websocket.MessageText, []byte(text)) }
	obj, err := jsonx.Loads(msg)
	if err != nil {
		send("[ERROR] " + err.Error() + "\n")
		return
	}
	o, _ := obj.(jsonx.Ordered)
	d := &compose.Deployer{
		CasaDir: s.cfg.CasaOSAppsDir, AppDataDir: s.cfg.AppDataDir, DataDir: s.cfg.DataDir,
		CasaExists: func() bool { return isDir(s.cfg.CasaOSAppsDir) },
		DataExists: func() bool { return isDir(s.cfg.AppDataDir) },
		Validate:   compose.ValidateCompose,
		Run: func(cmd []string, cwd string, log func(string)) int {
			return runStream(cmd, cwd, log)
		},
	}
	res := d.Deploy(o.Str("app_id"), o.Str("raw_yaml"), send)
	s.audit(r, user, "deploy", o.Str("app_id"), "", res["ok"] == true)
	if res["ok"] == true {
		send("__DEPLOY_OK__\n")
	}
}

func runStream(cmd []string, cwd string, log func(string)) int {
	if len(cmd) == 0 {
		return 127
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
	c.Dir = cwd
	out, err := c.CombinedOutput()
	if len(out) > 0 {
		log(string(out))
	}
	if ctx.Err() == context.DeadlineExceeded {
		log("\n[ERROR] command timed out after 20 minutes\n")
		return 124
	}
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	return 127
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func readRaw(r *http.Request) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r.Body, maxBody+1))
}

func decodeObject(w http.ResponseWriter, raw []byte) (map[string]any, bool) {
	if len(raw) == 0 {
		validationError(w, []any{verr("missing", []any{"body"}, "Field required", nil)})
		return nil, false
	}
	var form map[string]any
	if err := json.Unmarshal(raw, &form); err != nil {
		validationError(w, []any{verr("json_invalid", []any{"body", 0}, "JSON decode error", map[string]any{})})
		return nil, false
	}
	if form == nil {
		validationError(w, []any{verr("model_attributes_type", []any{"body"}, "Input should be a valid dictionary or object to extract fields from", nil)})
		return nil, false
	}
	return form, true
}

func truthy(o jsonx.Ordered, k string) bool {
	v, ok := o.Get(k)
	b, _ := v.(bool)
	return ok && b
}

func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func orAny(v any, def any) any {
	if v == nil || v == "" {
		return def
	}
	return v
}

func cut(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func dirOf(p string) string {
	i := strings.LastIndex(p, "/")
	if i <= 0 {
		return "."
	}
	return p[:i]
}
