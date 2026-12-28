package compose

import (
	"fmt"
	"github.com/boystyle2010/appmanager-pro/go/internal/yamlx"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
	"go.yaml.in/yaml/v4"
)

var nonSlug = regexp.MustCompile(`[^a-z0-9_-]+`)

// SanitizeAppID = sanitize_app_id().
func SanitizeAppID(raw string) string {
	s := nonSlug.ReplaceAllString(strings.ToLower(strings.TrimSpace(raw)), "-")
	return strings.Trim(s, "-_")
}

// GenerateDeployYAML = generate_deploy_yaml(). Trả (yaml, app_id).
// Byte dump không khớp ruamel (ALLOWED_DIFF); cấu trúc thì khớp.
func GenerateDeployYAML(form map[string]any) (string, string, error) {
	appID := SanitizeAppID(strForm(form, "app_id"))
	if appID == "" {
		appID = SanitizeAppID(strForm(form, "title"))
	}
	if appID == "" {
		appID = "my-app"
	}
	title := strings.TrimSpace(strForm(form, "title"))
	if title == "" {
		title = appID
	}
	image := strings.TrimSpace(strForm(form, "image"))
	if image == "" {
		return "", "", fmt.Errorf("Docker image is required (e.g. nginx:latest)")
	}
	restart := strings.TrimSpace(strForm(form, "restart"))
	if restart == "" {
		restart = "unless-stopped"
	}
	svc := map[string]any{"image": image, "container_name": appID, "restart": restart}
	if net := strings.TrimSpace(strForm(form, "network_mode")); net != "" {
		svc["network_mode"] = net
	}
	if truthForm(form["privileged"]) {
		svc["privileged"] = true
	}
	var ports []any
	firstHost := ""
	for _, p := range anyList(form["ports"]) {
		m, _ := p.(map[string]any)
		cPort := strings.TrimSpace(fmt.Sprint(orEmpty(m["container"])))
		if cPort == "" || cPort == "<nil>" {
			continue
		}
		hPort := strings.TrimSpace(fmt.Sprint(orEmpty(m["host"])))
		if hPort == "<nil>" {
			hPort = ""
		}
		proto := strings.ToLower(strings.TrimSpace(fmt.Sprint(orEmpty(m["protocol"]))))
		if proto == "" || proto == "<nil>" {
			proto = "tcp"
		}
		if firstHost == "" && hPort != "" {
			firstHost = hPort
		}
		if digitsOnly(cPort) && !strings.Contains(hPort, ":") {
			item := map[string]any{"target": atoi(cPort), "protocol": proto}
			if hPort != "" {
				item["published"] = hPort
			}
			ports = append(ports, item)
		} else {
			base := cPort
			if hPort != "" {
				base = hPort + ":" + cPort
			}
			if proto != "tcp" {
				base += "/" + proto
			}
			ports = append(ports, base)
		}
	}
	if len(ports) > 0 {
		svc["ports"] = ports
	}
	var vols []any
	for _, v := range anyList(form["volumes"]) {
		m, _ := v.(map[string]any)
		src := strings.TrimSpace(fmt.Sprint(orEmpty(m["source"])))
		dst := strings.TrimSpace(fmt.Sprint(orEmpty(m["target"])))
		if src == "<nil>" {
			src = ""
		}
		if dst == "" || dst == "<nil>" {
			continue
		}
		val := dst
		if src != "" {
			val = src + ":" + dst
		}
		if truthForm(m["read_only"]) {
			val += ":ro"
		}
		vols = append(vols, val)
	}
	if len(vols) > 0 {
		svc["volumes"] = vols
	}
	var envs []any
	for _, e := range anyList(form["environment"]) {
		m, _ := e.(map[string]any)
		k := strings.TrimSpace(fmt.Sprint(orEmpty(m["key"])))
		if k == "" || k == "<nil>" {
			continue
		}
		val := fmt.Sprint(orEmpty(m["value"]))
		if val == "<nil>" {
			val = ""
		}
		envs = append(envs, k+"="+val)
	}
	if len(envs) > 0 {
		svc["environment"] = envs
	}
	portMap := strings.TrimSpace(strForm(form, "port_map"))
	if portMap == "" {
		portMap = firstHost
	}
	doc := map[string]any{
		"name":     appID,
		"services": map[string]any{appID: svc},
		"x-casaos": map[string]any{
			"architectures": []any{"amd64", "arm64"},
			"main":          appID,
			"category":      orDefault(strings.TrimSpace(strForm(form, "category")), "Utilities"),
			"icon":          strings.TrimSpace(strForm(form, "icon")),
			"index":         "/",
			"port_map":      portMap,
			"scheme":        "http",
			"title":         map[string]any{"en_US": title},
		},
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return "", "", err
	}
	return string(out), appID, nil
}

// Deployer = deploy_new_app_stream. Run chạy một lệnh và gọi log từng dòng (đã gồm \\n).
type Deployer struct {
	CasaDir, AppDataDir, DataDir string
	CasaExists, DataExists       func() bool
	Validate                     func(yaml, dir string) (bool, string)
	Run                          func(cmd []string, cwd string, log func(string)) int
}

// Deploy = deploy_new_app_stream().
func (d *Deployer) Deploy(appIDRaw, raw string, log func(string)) map[string]any {
	if log == nil {
		log = func(string) {}
	}
	var parsed map[string]any
	if err := yamlx.UnmarshalMap([]byte(raw), &parsed); err != nil {
		log(fmt.Sprintf("[ERROR] YAML syntax error: %s\n", err.Error()))
		return map[string]any{"ok": false, "error": err.Error()}
	}
	svcs, _ := parsed["services"].(map[string]any)
	if len(svcs) == 0 {
		log("[ERROR] YAML must include a valid 'services' block.\n")
		return map[string]any{"ok": false, "error": "Invalid YAML"}
	}
	inferred := appIDRaw
	if inferred == "" {
		if n, _ := parsed["name"].(string); n != "" {
			inferred = n
		} else {
			for k := range svcs {
				inferred = k
				break
			}
		}
	}
	appID := SanitizeAppID(inferred)
	if appID == "" || len(appID) < 2 {
		log("[ERROR] Invalid App ID. Use lowercase letters, numbers, or hyphens.\n")
		return map[string]any{"ok": false, "error": "Invalid App ID"}
	}
	casaOK := d.CasaExists != nil && d.CasaExists()
	dataOK := d.DataExists != nil && d.DataExists()
	var root string
	if casaOK {
		root = d.CasaDir
	} else if dataOK {
		root = d.AppDataDir
	} else {
		msg := fmt.Sprintf("No host app folder is mounted. Mount %s (or %s) into the AppManager Pro container with the same path on the host, then deploy again.", d.AppDataDir, d.CasaDir)
		log("[ERROR] " + msg + "\n")
		return map[string]any{"ok": false, "error": msg}
	}
	target := filepath.Join(root, appID)
	composePath := filepath.Join(target, "docker-compose.yml")
	if _, err := os.Stat(composePath); err == nil {
		msg := fmt.Sprintf("App folder already exists: %s", target)
		log("[ERROR] " + msg + "\n")
		return map[string]any{"ok": false, "error": msg}
	}
	if d.Validate != nil {
		ok, msg := d.Validate(raw, d.DataDir)
		if !ok {
			log(fmt.Sprintf("[ERROR] Compose validation failed:\n%s\n", msg))
			return map[string]any{"ok": false, "error": msg}
		}
	}
	created := true
	if st, err := os.Stat(target); err == nil && st.IsDir() {
		created = false
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		log("[ERROR] " + err.Error() + "\n")
		return map[string]any{"ok": false, "error": err.Error()}
	}
	if err := pyx.WriteText(composePath, raw); err != nil {
		log("[ERROR] " + err.Error() + "\n")
		return map[string]any{"ok": false, "error": err.Error()}
	}
	log(fmt.Sprintf("==> Saved compose file: %s\n\n", composePath))
	cleanup := func() {
		if created {
			_ = os.RemoveAll(target)
		} else {
			_ = os.Remove(composePath)
		}
	}
	pull := []string{"docker", "compose", "-f", composePath, "pull"}
	if rc := d.run(pull, target, log); rc != 0 {
		cleanup()
		log(fmt.Sprintf("\n[ERROR] Pull failed (exit %d). Cleaned up compose file.\n", rc))
		return map[string]any{"ok": false, "error": fmt.Sprintf("Pull failed (exit %d)", rc)}
	}
	log("\n")
	up := []string{"docker", "compose", "-f", composePath, "up", "-d"}
	if rc := d.run(up, target, log); rc != 0 {
		cleanup()
		log(fmt.Sprintf("\n[ERROR] Deploy failed (exit %d). Cleaned up compose file.\n", rc))
		return map[string]any{"ok": false, "error": fmt.Sprintf("Up failed (exit %d)", rc)}
	}
	log(fmt.Sprintf("\n✅ App '%s' deployed successfully!\n", appID))
	return map[string]any{"ok": true, "app_id": appID, "compose_path": composePath}
}

func (d *Deployer) run(cmd []string, cwd string, log func(string)) int {
	log("$ " + strings.Join(cmd, " ") + "\n")
	if d.Run == nil {
		return 1
	}
	return d.Run(cmd, cwd, log)
}

func strForm(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	s, _ := m[k].(string)
	return s
}

func orEmpty(v any) any {
	if v == nil {
		return ""
	}
	return v
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func truthForm(v any) bool {
	b, _ := v.(bool)
	return b
}

func anyList(v any) []any {
	xs, _ := v.([]any)
	return xs
}

func digitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}
