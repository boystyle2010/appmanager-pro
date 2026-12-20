package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/config"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

var aboutStarted = time.Now()

// GET /api/about — trang Giới thiệu. Không đưa vào OpenAPI (include_in_schema=False bên Python).
func (s *Server) apiAbout(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, 200, aboutPayload(r.Context(), s.docker, s.cfg.Version))
}

func aboutPayload(ctx context.Context, dc *docker.Client, version string) jsonx.Ordered {
	if version == "" {
		version = config.Version
	}
	host, _ := os.Hostname()
	dockerOK, image := selfImage(ctx, dc, host)
	return jsonx.Ordered{
		{Key: "version", Val: version},
		{Key: "build", Val: strings.TrimSpace(config.Commit)},
		{Key: "built", Val: strings.TrimSpace(config.Built)},
		{Key: "image", Val: image},
		{Key: "runtime", Val: "go"},
		{Key: "runtime_version", Val: strings.TrimPrefix(runtime.Version(), "go")},
		{Key: "hostname", Val: host},
		{Key: "os", Val: runtime.GOOS},
		{Key: "arch", Val: runtime.GOARCH},
		{Key: "kernel", Val: readTrim("/proc/sys/kernel/osrelease")},
		{Key: "cpus", Val: runtime.NumCPU()},
		{Key: "docker", Val: dockerOK},
		{Key: "lan_ip", Val: lanIP()},
		{Key: "host_seconds", Val: hostSeconds()},
		{Key: "app_seconds", Val: int(time.Since(aboutStarted).Seconds())},
	}
}

func readTrim(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func hostSeconds() int {
	f := strings.Fields(readTrim("/proc/uptime"))
	if len(f) == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(f[0], 64)
	if err != nil || v < 0 {
		return 0
	}
	return int(v)
}

func lanIP() string {
	if v := strings.TrimSpace(os.Getenv("AMP_LAN_IP")); v != "" {
		return v
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var fallback string
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := ifc.Name
		if strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "veth") {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil || ip.IsLoopback() {
				continue
			}
			s := ip.String()
			if ip.IsPrivate() {
				return s
			}
			if fallback == "" {
				fallback = s
			}
		}
	}
	return fallback
}

func selfImage(ctx context.Context, dc *docker.Client, host string) (bool, string) {
	if dc == nil {
		return false, ""
	}
	saw := false
	for _, name := range []string{host, "appmanager-pro"} {
		if name == "" {
			continue
		}
		o, err := dc.InspectContainer(ctx, name)
		if err == nil {
			return true, docker.S(docker.M(o, "Config"), "Image")
		}
		if errors.Is(err, docker.ErrNotFound) {
			saw = true
			continue
		}
		return false, ""
	}
	return saw, ""
}
