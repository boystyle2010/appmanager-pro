package compose

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
	"go.yaml.in/yaml/v4"
)

// GenerateCompose = generate_compose() khi đã có inspect. Byte YAML không khớp ruamel (ALLOWED_DIFF).
func GenerateCompose(name string, attrs, imgCfg map[string]any, appDataDir string) (map[string]any, error) {
	cfg, _ := attrs["Config"].(map[string]any)
	host, _ := attrs["HostConfig"].(map[string]any)
	if cfg == nil {
		cfg = map[string]any{}
	}
	if host == nil {
		host = map[string]any{}
	}
	labels, _ := cfg["Labels"].(map[string]any)
	if labels["com.docker.compose.project"] != nil && fmt.Sprint(labels["com.docker.compose.project"]) != "" {
		return nil, fmt.Errorf("This container is already managed by Docker Compose")
	}
	if imgCfg == nil {
		imgCfg = map[string]any{}
	}
	service := strings.Trim(regexp.MustCompile(`[^a-z0-9_-]`).ReplaceAllString(strings.ToLower(name), "-"), "-")
	if service == "" {
		service = "app"
	}
	var notes []string
	svc := map[string]any{"image": cfg["Image"], "container_name": name}
	if rp, _ := host["RestartPolicy"].(map[string]any); rp != nil {
		rn, _ := rp["Name"].(string)
		if rn != "" && rn != "no" {
			restart := rn
			if rn == "on-failure" {
				if n, ok := asInt(rp["MaximumRetryCount"]); ok && n > 0 {
					restart = fmt.Sprintf("%s:%d", rn, n)
				}
			}
			svc["restart"] = restart
		}
	}
	id, _ := attrs["Id"].(string)
	if h, _ := cfg["Hostname"].(string); h != "" && !strings.HasPrefix(id, h) {
		svc["hostname"] = h
	}
	if u, _ := cfg["User"].(string); u != "" && u != strAny(imgCfg["User"]) {
		svc["user"] = u
	}
	if wd, _ := cfg["WorkingDir"].(string); wd != "" && wd != strAny(imgCfg["WorkingDir"]) {
		svc["working_dir"] = wd
	}
	if ep := strList(cfg["Entrypoint"]); len(ep) > 0 && !sameList(ep, strList(imgCfg["Entrypoint"])) {
		svc["entrypoint"] = toAny(ep)
	}
	if cmd := strList(cfg["Cmd"]); len(cmd) > 0 && !sameList(cmd, strList(imgCfg["Cmd"])) {
		svc["command"] = toAny(cmd)
	}
	if truthForm(cfg["Tty"]) {
		svc["tty"] = true
	}
	if truthForm(cfg["OpenStdin"]) {
		svc["stdin_open"] = true
	}
	imgEnv := map[string]bool{}
	for _, e := range strList(imgCfg["Env"]) {
		imgEnv[e] = true
	}
	var env []any
	for _, e := range strList(cfg["Env"]) {
		if !imgEnv[e] {
			env = append(env, e)
		}
	}
	if len(env) > 0 {
		svc["environment"] = env
	}
	netMode := strAny(host["NetworkMode"])
	netsMap, _ := nested(attrs, "NetworkSettings", "Networks").(map[string]any)
	var networks []string
	for n := range netsMap {
		networks = append(networks, n)
	}
	sort.Strings(networks) // map Go không giữ thứ tự JSON của Docker — ALLOWED_DIFF
	var extNets []string
	if netMode == "host" || netMode == "none" || strings.HasPrefix(netMode, "container:") {
		if strings.HasPrefix(netMode, "container:") {
			notes = append(notes, "network_mode uses another container; check that it still exists")
		}
		svc["network_mode"] = netMode
	} else {
		if ports := portsOf(host); len(ports) > 0 {
			svc["ports"] = toAny(ports)
		}
		var custom []string
		for _, n := range networks {
			if n != "bridge" && n != "default" && n != "" {
				custom = append(custom, n)
			}
		}
		if len(custom) > 0 {
			svc["networks"] = toAny(custom)
			extNets = custom
		}
	}
	var vols, extVols []string
	for _, raw := range anyList(attrs["Mounts"]) {
		m, _ := raw.(map[string]any)
		dst := strAny(m["Destination"])
		ro := ""
		if rw, ok := m["RW"].(bool); ok && !rw {
			ro = ":ro"
		} else if m["RW"] == nil {
			ro = ""
		}
		switch strAny(m["Type"]) {
		case "bind":
			vols = append(vols, strAny(m["Source"])+":"+dst+ro)
		case "volume":
			if strAny(m["Name"]) != "" {
				vols = append(vols, strAny(m["Name"])+":"+dst+ro)
				extVols = append(extVols, strAny(m["Name"]))
			}
		case "tmpfs":
			svc["tmpfs"] = append(anyList(svc["tmpfs"]), dst)
		}
	}
	if len(vols) > 0 {
		svc["volumes"] = toAny(vols)
	}
	if tf, _ := host["Tmpfs"].(map[string]any); tf != nil {
		var keys []string
		for p := range tf {
			keys = append(keys, p)
		}
		sort.Strings(keys)
		have := map[string]bool{}
		for _, x := range anyList(svc["tmpfs"]) {
			have[fmt.Sprint(x)] = true
		}
		for _, p := range keys {
			if !have[p] {
				svc["tmpfs"] = append(anyList(svc["tmpfs"]), p)
			}
		}
	}
	for _, pair := range [][2]string{{"privileged", "Privileged"}, {"read_only", "ReadonlyRootfs"}, {"init", "Init"}} {
		if truthForm(host[pair[1]]) {
			svc[pair[0]] = true
		}
	}
	doc := map[string]any{"name": service, "services": map[string]any{service: svc}}
	if len(extVols) > 0 {
		vm := map[string]any{}
		for _, v := range extVols {
			vm[v] = map[string]any{"external": true}
		}
		doc["volumes"] = vm
	}
	if len(extNets) > 0 {
		nm := map[string]any{}
		for _, n := range extNets {
			nm[n] = map[string]any{"external": true}
		}
		doc["networks"] = nm
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if notes == nil {
		notes = []string{}
	}
	return map[string]any{"yaml": string(out), "service": service, "notes": notes, "folder": filepath.Join(appDataDir, service), "name": name}, nil
}

// Converter = convert_stream().
type Converter struct {
	Now     func() time.Time
	Inspect func(name string) (map[string]any, error)
	Stop    func(name string) error
	Rename  func(from, to string) error
	Start   func(name string) error
	// Hold ghi dấu (FIX-43) trước khi đổi tên container cũ thành leftover; Release xoá dấu. nil = bỏ qua.
	Hold    func(name, leftover, id string, wasRunning bool) error
	Release func(name string)
	// Work giữ app trong lúc đổi container; Stale dọn container giữ tạm của lần trước; Finish xoá container cũ, hoặc giữ
	// lại tới khi healthcheck của bản mới báo (FIX-52, FIX-53). nil = bỏ qua.
	Work   func(name string) (release func(), ok bool)
	Stale  func(name string) (note string, err error)
	Finish func(name, leftover, id string, wasRunning bool) string
	Run    func(cmd []string, cwd string, log func(string)) int
	Wait   func(name string, log func(string)) (bool, string)
	Diag   func(name string) string
}

// Convert = convert_stream().
func (c *Converter) Convert(name, folder, yamlText string, log func(string)) map[string]any {
	if log == nil {
		log = func(string) {}
	}
	if ok, msg := folderOK(folder); !ok {
		log("[ERROR] " + msg + "\n")
		return map[string]any{"ok": false, "error": msg}
	}
	target := filepath.Join(folder, "docker-compose.yml")
	if _, err := os.Stat(target); err == nil {
		msg := fmt.Sprintf("%s already exists; choose another folder", target)
		log("[ERROR] " + msg + "\n")
		return map[string]any{"ok": false, "error": msg}
	}
	if c.Work != nil {
		release, ok := c.Work(name)
		if !ok {
			msg := "This app is being changed or recovered right now, try again in a moment; nothing was changed"
			log("[ERROR] " + msg + "\n")
			return map[string]any{"ok": false, "error": msg}
		}
		defer release()
	}
	attrs, err := c.Inspect(name)
	if err != nil {
		log(fmt.Sprintf("[ERROR] Container not found: %s\n", err.Error()))
		return map[string]any{"ok": false, "error": "Container not found"}
	}
	cfg, _ := attrs["Config"].(map[string]any)
	labels, _ := cfg["Labels"].(map[string]any)
	if strAny(labels["com.docker.compose.project"]) != "" {
		return map[string]any{"ok": false, "error": "Already managed by Docker Compose"}
	}
	host, _ := attrs["HostConfig"].(map[string]any)
	if truthForm(host["AutoRemove"]) {
		msg := "The container was started with --rm (Docker deletes it when it stops); it cannot be converted safely"
		log("[ERROR] " + msg + "\n")
		return map[string]any{"ok": false, "error": msg}
	}
	state, _ := attrs["State"].(map[string]any)
	wasRunning := strAny(state["Status"]) == "running"
	if err := os.MkdirAll(folder, 0o755); err != nil {
		log("[ERROR] " + err.Error() + "\n")
		return map[string]any{"ok": false, "error": err.Error()}
	}
	if err := pyx.WriteText(target, yamlText); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	log(fmt.Sprintf("==> Wrote %s\n", target))
	failed := strings.TrimSuffix(target, filepath.Ext(target)) + ".yml.failed"
	if c.run([]string{"docker", "compose", "-f", target, "config", "-q"}, folder, log) != 0 {
		_ = os.Rename(target, failed)
		return map[string]any{"ok": false, "error": "The generated docker-compose.yml is not valid"}
	}
	ts := time.Now().Unix()
	if c.Now != nil {
		ts = c.Now().Unix()
	}
	backup := fmt.Sprintf("%s-pre-compose-%d", name, ts)
	if c.Hold != nil {
		if c.Stale != nil { // còn container giữ tạm của lần trước
			if note, err := c.Stale(name); err != nil {
				log("[ERROR] " + err.Error() + "\n")
				_ = os.Rename(target, failed)
				return map[string]any{"ok": false, "error": err.Error()}
			} else if note != "" {
				log(note)
			}
		}
		if err := c.Hold(name, backup, strAny(attrs["Id"]), wasRunning); err != nil {
			msg := "Cannot record the change in the data folder: " + err.Error()
			log("[ERROR] " + msg + "\n")
			_ = os.Rename(target, failed)
			return map[string]any{"ok": false, "error": msg}
		}
	}
	release := func() {
		if c.Release != nil {
			c.Release(name)
		}
	}
	log(fmt.Sprintf("==> Stopping the old container and keeping it as %s\n", backup))
	if err := c.stop(name); err != nil {
		log("[ERROR] " + err.Error() + "\n")
		_ = os.Rename(target, failed)
		if wasRunning {
			_ = c.start(name)
		}
		release()
		return map[string]any{"ok": false, "error": err.Error()}
	}
	if err := c.rename(name, backup); err != nil {
		log("[ERROR] " + err.Error() + "\n")
		_ = os.Rename(target, failed)
		if wasRunning {
			_ = c.start(name)
		}
		release()
		return map[string]any{"ok": false, "error": err.Error()}
	}
	rc := c.run([]string{"docker", "compose", "-f", target, "up", "-d"}, folder, log)
	healthy, reason := false, fmt.Sprintf("docker compose up failed (exit %d)", rc)
	if rc == 0 {
		log("==> Checking the new container...\n")
		if c.Wait != nil {
			healthy, reason = c.Wait(name, log)
		}
	}
	log("==> " + reason + "\n")
	if healthy {
		if c.Finish != nil {
			log(c.Finish(name, backup, strAny(attrs["Id"]), wasRunning))
		}
		log(fmt.Sprintf("\n✅ %s is now managed by %s\n", name, target))
		return map[string]any{"ok": true, "compose_path": target}
	}
	if c.Diag != nil {
		log(c.Diag(name))
	}
	log("==> Rolling back to the original container...\n")
	c.run([]string{"docker", "compose", "-f", target, "down"}, folder, log)
	if err := c.rename(backup, name); err != nil {
		log(fmt.Sprintf("[ERROR] Could not restore the original container: %s\n", err.Error()))
	} else {
		release()
		if wasRunning {
			_ = c.start(name)
		}
		log("==> Original container restored\n")
	}
	_ = os.Rename(target, failed)
	return map[string]any{"ok": false, "error": reason}
}

func (c *Converter) run(cmd []string, cwd string, log func(string)) int {
	log("$ " + strings.Join(cmd, " ") + "\n")
	if c.Run == nil {
		return 1
	}
	return c.Run(cmd, cwd, log)
}

func (c *Converter) stop(name string) error {
	if c.Stop == nil {
		return nil
	}
	return c.Stop(name)
}
func (c *Converter) rename(a, b string) error {
	if c.Rename == nil {
		return nil
	}
	return c.Rename(a, b)
}
func (c *Converter) start(name string) error {
	if c.Start == nil {
		return nil
	}
	return c.Start(name)
}

func folderOK(folder string) (bool, string) {
	if !strings.HasPrefix(folder, "/") || strings.Contains("/"+folder+"/", "/../") {
		return false, "Enter an absolute folder path"
	}
	parent := filepath.Dir(folder)
	st, err := os.Stat(parent)
	if err != nil || !st.IsDir() {
		return false, fmt.Sprintf("%s is not accessible inside AppManager (mount it first)", parent)
	}
	return true, ""
}

func portsOf(host map[string]any) []string {
	pb, _ := host["PortBindings"].(map[string]any)
	var keys []string
	for k := range pb {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	seen := map[string]bool{}
	for _, cport := range keys {
		num, proto, _ := strings.Cut(cport, "/")
		suffix := ""
		if proto != "" && proto != "tcp" {
			suffix = "/" + proto
		}
		binds, _ := pb[cport].([]any)
		for _, raw := range binds {
			b, _ := raw.(map[string]any)
			hp, hip := strAny(b["HostPort"]), strAny(b["HostIp"])
			var item string
			if hp == "" {
				item = num + suffix
			} else if hip != "" && hip != "0.0.0.0" && hip != "::" {
				item = hip + ":" + hp + ":" + num + suffix
			} else {
				item = hp + ":" + num + suffix
			}
			if !seen[item] {
				seen[item] = true
				out = append(out, item)
			}
		}
	}
	return out
}

func nested(m map[string]any, a, b string) any {
	x, _ := m[a].(map[string]any)
	if x == nil {
		return nil
	}
	return x[b]
}

func strAny(v any) string {
	s, _ := v.(string)
	return s
}

func strList(v any) []string {
	switch xs := v.(type) {
	case []any:
		out := make([]string, 0, len(xs))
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

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}
