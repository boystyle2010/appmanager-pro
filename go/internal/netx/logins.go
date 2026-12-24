package netx

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// Login là một tài khoản registry (setting registry_logins).
type Login struct {
	Registry, Username, Token string
}

// Logins = registry_logins(): chỉ mục đủ registry / username / token.
func (n *Net) Logins() []Login {
	var raw []any
	if json.Unmarshal([]byte(n.DB.GetSetting("registry_logins", "[]")), &raw) != nil {
		return nil
	}
	var out []Login
	for _, it := range raw {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		r, _ := m["registry"].(string)
		u, _ := m["username"].(string)
		t, _ := m["token"].(string)
		if r != "" && u != "" && t != "" {
			out = append(out, Login{r, u, t})
		}
	}
	return out
}

// LoginFor = _login_for_registry().
func (n *Net) LoginFor(registry string) *Login {
	registry = strings.ToLower(registry)
	switch registry {
	case "auth.docker.io", "registry-1.docker.io", "index.docker.io", "hub.docker.com", "docker.io":
		registry = "docker.io"
	}
	for _, l := range n.Logins() {
		if strings.ToLower(l.Registry) == registry {
			l := l
			return &l
		}
	}
	return nil
}

// hubJWTToken = _hub_jwt_token(): đăng nhập API Docker Hub (không qua bộ đệm / giới hạn).
func (c *Client) hubJWTToken(ctx context.Context) string {
	n := c.n
	lg := n.LoginFor("docker.io")
	if lg == nil {
		return ""
	}
	n.mu.Lock()
	if n.hubJWT.token != "" && n.hubJWT.exp > n.now() && n.hubJWT.user == lg.Username {
		t := n.hubJWT.token
		n.mu.Unlock()
		return t
	}
	n.mu.Unlock()
	body, _ := json.Marshal(map[string]string{"username": lg.Username, "password": lg.Token})
	h := http.Header{"Content-Type": {"application/json"}, "Accept": {"*/*"}}
	r, err := c.raw(ctx, &Request{Method: "POST", URL: "https://hub.docker.com/v2/users/login", Header: h, Body: body})
	n.mu.Lock()
	defer n.mu.Unlock()
	if err != nil {
		n.st("dockerhub").lastError = fmt.Sprintf("Docker Hub login failed (%v)", err)
		return ""
	}
	if r.Status == 200 {
		var d map[string]any
		if json.Unmarshal(r.Body, &d) == nil {
			if t, _ := d["token"].(string); t != "" {
				n.hubJWT.token, n.hubJWT.exp, n.hubJWT.user = t, n.now()+50*60, lg.Username
				return t
			}
		}
	}
	n.st("dockerhub").lastError = fmt.Sprintf("Docker Hub login failed (HTTP %d)", r.Status)
	return ""
}

func (n *Net) resetHubJWT() {
	n.mu.Lock()
	n.hubJWT.token, n.hubJWT.exp = "", 0
	n.mu.Unlock()
}

// ---- đăng nhập registry cho docker CLI (pull image riêng tư)

const dockerHubAuthKey = "https://index.docker.io/v1/"

// DockerConfigDir = docker_config_dir().
func (n *Net) DockerConfigDir() string { return filepath.Join(n.DataDir, "docker-config") }

// ApplyDockerLogins = apply_docker_logins(): ghi <data>/docker-config/config.json (gộp ~/.docker/config.json) và đặt
// DOCKER_CONFIG cho mọi lệnh docker pull / compose pull.
func (n *Net) ApplyDockerLogins() error {
	logins := n.Logins()
	dir := n.DockerConfigDir()
	cfg := filepath.Join(dir, "config.json")
	if len(logins) == 0 {
		if _, err := os.Stat(cfg); err == nil {
			_ = os.Remove(cfg)
		}
		return os.Unsetenv("DOCKER_CONFIG")
	}
	data := jsonx.Ordered{}
	if home, err := os.UserHomeDir(); err == nil {
		if b, err := os.ReadFile(filepath.Join(home, ".docker", "config.json")); err == nil {
			if v, err := jsonx.Loads(b); err == nil {
				if o, ok := v.(jsonx.Ordered); ok {
					data = o
				}
			}
		}
	}
	auths, _ := func() (jsonx.Ordered, bool) { v, ok := data.Get("auths"); o, _ := v.(jsonx.Ordered); return o, ok }()
	if auths == nil {
		auths = jsonx.Ordered{}
	}
	for _, lg := range logins {
		key := lg.Registry
		switch strings.ToLower(lg.Registry) {
		case "docker.io", "index.docker.io", "registry-1.docker.io":
			key = dockerHubAuthKey
		}
		auths = auths.Set(key, jsonx.Ordered{{Key: "auth", Val: base64.StdEncoding.EncodeToString([]byte(lg.Username + ":" + lg.Token))}})
	}
	data = data.Set("auths", auths)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	s, err := jsonx.Dumps(data, jsonx.PyDefault)
	if err != nil {
		return err
	}
	tmp := cfg + ".tmp"
	if err := os.WriteFile(tmp, []byte(s), 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, cfg); err != nil {
		return err
	}
	return os.Setenv("DOCKER_CONFIG", dir)
}

var wwwParamRe = regexp.MustCompile(`(\w+)="([^"]*)"`)

// ParseWWWAuthenticate = _parse_www_authenticate().
func ParseWWWAuthenticate(v string) map[string]string {
	out := map[string]string{}
	for _, m := range wwwParamRe.FindAllStringSubmatch(v, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// TestLogin = test_login(): xin token pull của registry bằng tài khoản này (không tải gì).
func (n *Net) TestLogin(ctx context.Context, registry, username, token string) (bool, string) {
	reg := strings.ToLower(strings.TrimSpace(registry))
	c := &Client{n: n, Follow: true, Timeout: 15 * time.Second, hc: &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}}
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte(username+":"+token))
	get := func(u string, auth bool, trust string) (*Response, error) {
		h := http.Header{"Accept": {"*/*"}}
		if auth {
			h.Set("Authorization", basic)
		}
		return c.raw(ctx, &Request{Method: "GET", URL: u, Header: h, TrustHost: trust})
	}
	var r *Response
	var err error
	switch reg {
	case "docker.io", "index.docker.io", "registry-1.docker.io":
		r, err = get(WithParams("https://auth.docker.io/token", [][2]string{{"service", "registry.docker.io"}, {"scope", "repository:library/alpine:pull"}}), true, "")
	default:
		scheme := "https"
		if h := strings.SplitN(reg, ":", 2)[0]; h == "localhost" || h == "127.0.0.1" {
			scheme = "http"
		}
		base := scheme + "://" + reg + "/v2/"
		var ping *Response
		if ping, err = get(base, false, ""); err == nil {
			if ping.Status == 200 {
				return true, "Registry does not require a login"
			}
			www := ping.Header.Get("Www-Authenticate")
			p := ParseWWWAuthenticate(www)
			if strings.HasPrefix(strings.ToLower(www), "basic") || p["realm"] == "" {
				r, err = get(base, true, "")
			} else if err = CheckRealm(p["realm"], reg); err != nil {
				return false, "Registry auth URL is not allowed"
			} else {
				svc := p["service"]
				if _, ok := p["service"]; !ok {
					svc = reg
				}
				r, err = get(WithParams(p["realm"], [][2]string{{"service", svc}}), true, reg)
			}
		}
	}
	if err != nil {
		return false, fmt.Sprintf("Cannot reach %s: %s", reg, pyCut(err.Error(), 150))
	}
	switch {
	case r.Status == 200:
		return true, "Login OK"
	case r.Status == 401 || r.Status == 403:
		return false, "Wrong username or token"
	}
	return false, fmt.Sprintf("HTTP %d", r.Status)
}

func (n *Net) saveLogins(items []Login) error {
	o := make([]any, 0, len(items))
	for _, l := range items {
		o = append(o, jsonx.Ordered{{Key: "registry", Val: l.Registry}, {Key: "username", Val: l.Username}, {Key: "token", Val: l.Token}})
	}
	s, err := jsonx.Dumps(o, jsonx.PyDefault)
	if err != nil {
		return err
	}
	return n.DB.SetSetting("registry_logins", s)
}

// SaveLogin = save_login().
func (n *Net) SaveLogin(registry, username, token string) error {
	reg := strings.ToLower(strings.TrimSpace(registry))
	var items []Login
	for _, l := range n.Logins() {
		if strings.ToLower(l.Registry) != reg {
			items = append(items, l)
		}
	}
	items = append(items, Login{reg, strings.TrimSpace(username), strings.TrimSpace(token)})
	if err := n.saveLogins(items); err != nil {
		return err
	}
	n.resetHubJWT()
	return n.ApplyDockerLogins()
}

// DeleteLogin = delete_login().
func (n *Net) DeleteLogin(registry string) error {
	reg := strings.ToLower(strings.TrimSpace(registry))
	var items []Login
	for _, l := range n.Logins() {
		if strings.ToLower(l.Registry) != reg {
			items = append(items, l)
		}
	}
	if err := n.saveLogins(items); err != nil {
		return err
	}
	n.resetHubJWT()
	return n.ApplyDockerLogins()
}
