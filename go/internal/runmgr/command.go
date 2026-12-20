package runmgr

import (
	"sort"
	"strings"
	"unicode"
)

// DockerRunCommand = docker_run_command(): lệnh để xem / chép. shlex.quote giống Python.
func DockerRunCommand(attrs, oldImageCfg map[string]any) string {
	image := str(m(attrs, "Config"), "Image")
	built := BuildCreateConfig(attrs, oldImageCfg, image)
	host := m(built.Body, "HostConfig")
	name := strings.TrimLeft(str(attrs, "Name"), "/")
	parts := []string{"docker", "run", "-d", "--name", name}
	rp := m(host, "RestartPolicy")
	if rn := str(rp, "Name"); rn != "" && rn != "no" {
		pol := rn
		if n := num(rp["MaximumRetryCount"]); n > 0 {
			pol += ":" + itoa(int(n))
		}
		parts = append(parts, "--restart", pol)
	}
	mode := str(host, "NetworkMode")
	if mode != "" && mode != "default" && mode != "bridge" {
		parts = append(parts, "--network", mode)
	}
	pb, _ := host["PortBindings"].(map[string]any)
	var keys []string
	for k := range pb {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, cport := range keys {
		num, proto, _ := strings.Cut(cport, "/")
		binds := anySlice(pb[cport])
		for _, raw := range binds {
			b, _ := raw.(map[string]any)
			hip, hp := str(b, "HostIp"), str(b, "HostPort")
			spec := ""
			if hip != "" && hip != "0.0.0.0" && hip != "::" {
				spec = hip + ":"
			}
			if hp != "" {
				spec += hp + ":"
			}
			spec += num
			if proto != "" && proto != "tcp" {
				spec += "/" + proto
			}
			parts = append(parts, "-p", spec)
		}
	}
	for _, b := range anySlice(host["Binds"]) {
		parts = append(parts, "-v", fmtStr(b))
	}
	for _, e := range anySlice(built.Body["Env"]) {
		parts = append(parts, "-e", fmtStr(e))
	}
	for _, raw := range anySlice(host["Devices"]) {
		d, _ := raw.(map[string]any)
		parts = append(parts, "--device", str(d, "PathOnHost")+":"+str(d, "PathInContainer"))
	}
	if truthy(host["Privileged"]) {
		parts = append(parts, "--privileged")
	}
	for _, c := range anySlice(host["CapAdd"]) {
		parts = append(parts, "--cap-add", fmtStr(c))
	}
	if labels, ok := built.Body["Labels"].(map[string]any); ok {
		var lk []string
		for k := range labels {
			lk = append(lk, k)
		}
		sort.Strings(lk) // map Go không giữ thứ tự dict Python — ALLOWED_DIFF nếu nhiều nhãn
		for _, k := range lk {
			parts = append(parts, "-l", k+"="+fmtStr(labels[k]))
		}
	}
	if h := str(built.Body, "Hostname"); h != "" {
		parts = append(parts, "--hostname", h)
	}
	if ep := anySlice(built.Body["Entrypoint"]); len(ep) > 0 {
		ss := make([]string, len(ep))
		for i, x := range ep {
			ss[i] = fmtStr(x)
		}
		parts = append(parts, "--entrypoint", strings.Join(ss, " "))
	}
	parts = append(parts, str(built.Body, "Image"))
	for _, c := range anySlice(built.Body["Cmd"]) {
		parts = append(parts, fmtStr(c))
	}
	quoted := make([]string, len(parts))
	for i, p := range parts {
		quoted[i] = shlexQuote(p)
	}
	return strings.Join(quoted, " ")
}

func shlexQuote(s string) string {
	if s == "" {
		return "''"
	}
	for _, r := range s {
		if r > 127 || !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("@%+=:,./-_", r)) {
			return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
		}
	}
	return s
}

func fmtStr(v any) string {
	s, ok := v.(string)
	if ok {
		return s
	}
	return strAny(v)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
