package selfupdate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// HelperMain = `amp self-update-helper`. Compose đi qua `docker` trên PATH.
// Kiểm tra /login dùng Docker API + `python -c` trong container mới (giống helper Python).
// Image Go có `python` giả (scripts/python-shim.sh) chỉ trả lời đúng câu probe này.
func HelperMain() int {
	data := os.Getenv("APP_DATA_DIR")
	if data == "" {
		data = "/app/data"
	}
	w := &World{DataDir: data}
	wireDocker(w)
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				w.log(fmt.Sprintf("[ERROR] Helper crashed: %v", rec))
				if raw, err := os.ReadFile(JobPath(data)); err == nil {
					if obj, err := jsonx.Loads(raw); err == nil {
						if job, ok := obj.(jsonx.Ordered); ok {
							w.writeResult(job, "failed", fmt.Sprintf("Helper crashed: %v", rec))
						}
					}
				}
			}
		}()
		w.RunJob()
	}()
	return w.Finish()
}

func wireDocker(w *World) {
	cli := docker.New()
	ctx := context.Background()
	w.Run = func(cmd []string, cwd string) int { return runCmd(w, cmd, cwd) }
	w.Healthy = func(name string, window int) (bool, string) {
		return WaitHealthy(window, nil, nil, func() (ProbeView, error) {
			return dockerProbe(ctx, cli, name)
		})
	}
	w.Exists = func(name string) bool {
		_, err := cli.InspectContainer(ctx, name)
		return err == nil
	}
	w.Running = func(name string) bool {
		o, err := cli.InspectContainer(ctx, name)
		return err == nil && docker.S(docker.M(o, "State"), "Status") == "running"
	}
	w.Start = func(name string) error { return cli.Action(ctx, name, "start") }
	w.Stop = func(name string) error { return cli.StopWait(ctx, name, 20) }
	w.Rename = func(from, to string) error { return cli.Rename(ctx, from, to) }
	w.Remove = func(name string, force bool) error { return cli.RemoveContainerOpts(ctx, name, force, false) }
	w.Tag = func(imageID, repo, tag string) error { return cli.TagImage(ctx, imageID, repo, tag) }
	w.ImageOf = func(name string) string {
		o, err := cli.InspectContainer(ctx, name)
		if err != nil {
			return ""
		}
		return docker.S(o, "Image")
	}
	w.IDOf = func(name string) string {
		o, err := cli.InspectContainer(ctx, name)
		if err != nil {
			return ""
		}
		return docker.S(o, "Id")
	}
	w.RefOf = func(name string) string {
		o, err := cli.InspectContainer(ctx, name)
		if err != nil {
			return ""
		}
		return docker.S(docker.M(o, "Config"), "Image")
	}
	w.HasImage = func(ref string) bool { return cli.ImageID(ctx, ref) != "" }
	w.RemoveImage = func(id string) error { return cli.RemoveImage(ctx, id) }
	w.Create = func(name string, body map[string]any, extra map[string]map[string]any) (string, error) {
		id, err := cli.CreateContainerBody(ctx, name, body)
		if err != nil {
			return "", err
		}
		for net, ep := range extra {
			if err := cli.ConnectNetwork(ctx, net, id, ep); err != nil {
				return id, err
			}
		}
		if err := cli.Action(ctx, id, "start"); err != nil {
			return id, err
		}
		return id, nil
	}
	w.Diag = func(name string) { diagDocker(w, cli, name) }
}

func dockerProbe(ctx context.Context, cli *docker.Client, name string) (ProbeView, error) {
	o, err := cli.InspectContainer(ctx, name)
	if err != nil {
		return ProbeView{}, err
	}
	st := docker.M(o, "State")
	restarts := numAny(o["RestartCount"])
	exit := numAny(st["ExitCode"])
	restarting, _ := st["Restarting"].(bool)
	view := ProbeView{
		Status: docker.S(st, "Status"), Health: docker.S(docker.M(st, "Health"), "Status"),
		Restarting: restarting, Restarts: restarts, ExitCode: exit, Probe: 1,
	}
	if view.Status == "running" && !restarting && restarts == 0 && view.Health != "unhealthy" {
		code, err := cli.ExecCode(ctx, name, []string{"python", "-c", probePy})
		if err != nil {
			view.Probe = 1
		} else {
			view.Probe = code
		}
	}
	return view, nil
}

func numAny(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	default:
		return 0
	}
}

func diagDocker(w *World, cli *docker.Client, name string) {
	o, err := cli.InspectContainer(context.Background(), name)
	if err != nil {
		w.log("--- Cannot collect diagnostics: " + err.Error())
		return
	}
	st := docker.M(o, "State")
	errS := docker.S(st, "Error")
	if errS == "" {
		errS = "-"
	}
	w.log(fmt.Sprintf("--- State: status=%s exit_code=%d error=%s", docker.S(st, "Status"), numAny(st["ExitCode"]), errS))
}

func runCmd(w *World, cmd []string, cwd string) int {
	if len(cmd) == 0 {
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
	c.Dir = cwd
	out, err := c.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if len(s) > 4000 {
		s = s[len(s)-4000:]
	}
	if s != "" {
		w.log(s)
	}
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		if ee.ExitCode() > 0 {
			return ee.ExitCode()
		}
	}
	w.log("[ERROR] " + err.Error())
	return 1
}
