package runmgr

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/yamlx"
	"go.yaml.in/yaml/v4"
)

// BodyFromYAML = body_from_yaml(): cấu hình tạo container từ YAML (đúng 1 service).
func BodyFromYAML(attrs, oldImageCfg map[string]any, yamlText, name string) (Built, error) {
	var doc map[string]any
	if err := yamlx.UnmarshalMap([]byte(yamlText), &doc); err != nil {
		return Built{}, err
	}
	svcs, _ := doc["services"].(map[string]any)
	if len(svcs) != 1 {
		return Built{}, fmt.Errorf("The configuration must contain exactly one service")
	}
	var svc map[string]any
	for _, v := range svcs {
		svc, _ = v.(map[string]any)
	}
	if svc == nil {
		return Built{}, fmt.Errorf("Invalid service definition")
	}
	if cn := strings.TrimSpace(strAny(svc["container_name"])); cn != "" && cn != name {
		return Built{}, fmt.Errorf("Renaming a docker run container is not supported here")
	}
	image := strings.TrimSpace(strAny(svc["image"]))
	if image == "" {
		return Built{}, fmt.Errorf("'image' is required")
	}
	if oldImageCfg == nil {
		oldImageCfg = map[string]any{}
	}
	built := BuildCreateConfig(attrs, oldImageCfg, image)
	body, host := built.Body, m(built.Body, "HostConfig")

	env := svc["environment"]
	if em, ok := env.(map[string]any); ok {
		var list []any
		for k, v := range em {
			s := ""
			if v != nil {
				s = fmt.Sprint(v)
			}
			list = append(list, k+"="+s)
		}
		env = list
	}
	delete(body, "Env")
	if env != nil {
		xs, err := asList(env, "environment")
		if err != nil {
			return Built{}, err
		}
		if len(xs) > 0 {
			out := make([]any, len(xs))
			for i, x := range xs {
				out[i] = fmt.Sprint(x)
			}
			body["Env"] = out
		}
	}
	for _, pair := range [][2]string{{"command", "Cmd"}, {"entrypoint", "Entrypoint"}} {
		delete(body, pair[1])
		if svc[pair[0]] != nil && fmt.Sprint(svc[pair[0]]) != "" {
			switch v := svc[pair[0]].(type) {
			case string:
				parts, err := splitWords(v)
				if err != nil {
					return Built{}, err
				}
				body[pair[1]] = parts
			default:
				xs, err := asList(v, pair[0])
				if err != nil {
					return Built{}, err
				}
				out := make([]any, len(xs))
				for i, x := range xs {
					out[i] = fmt.Sprint(x)
				}
				body[pair[1]] = out
			}
		}
	}
	portsRaw, err := asList(svc["ports"], "ports")
	if err != nil {
		return Built{}, err
	}
	bindings, exposed, err := parsePorts(portsRaw)
	if err != nil {
		return Built{}, err
	}
	if len(bindings) == 0 {
		host["PortBindings"] = nil
	} else {
		host["PortBindings"] = bindings
	}
	imgPorts := map[string]any{}
	for k := range m(oldImageCfg, "ExposedPorts") {
		imgPorts[k] = map[string]any{}
	}
	for k := range exposed {
		imgPorts[k] = map[string]any{}
	}
	if len(imgPorts) == 0 {
		delete(body, "ExposedPorts")
	} else {
		body["ExposedPorts"] = imgPorts
	}
	volRaw, err := asList(svc["volumes"], "volumes")
	if err != nil {
		return Built{}, err
	}
	vols, err := parseVolumes(volRaw)
	if err != nil {
		return Built{}, err
	}
	if len(vols) == 0 {
		host["Binds"] = nil
	} else {
		host["Binds"] = vols
	}
	host["Mounts"] = nil
	tmp, err := asList(svc["tmpfs"], "tmpfs")
	if err != nil {
		return Built{}, err
	}
	if len(tmp) == 0 {
		host["Tmpfs"] = nil
	} else {
		tf := map[string]any{}
		for _, p := range tmp {
			tf[fmt.Sprint(p)] = ""
		}
		host["Tmpfs"] = tf
	}
	rp := strAny(svc["restart"])
	if rp == "" {
		rp = "no"
	}
	namePol, count, _ := strings.Cut(rp, ":")
	if namePol != "no" && namePol != "always" && namePol != "unless-stopped" && namePol != "on-failure" {
		return Built{}, fmt.Errorf("Invalid restart policy: %s", rp)
	}
	ncount, _ := strconv.Atoi(count)
	host["RestartPolicy"] = map[string]any{"Name": namePol, "MaximumRetryCount": ncount}
	host["Privileged"] = truthy(svc["privileged"])
	host["ReadonlyRootfs"] = truthy(svc["read_only"])
	if truthy(svc["init"]) {
		host["Init"] = true
	} else {
		host["Init"] = nil
	}
	for _, pair := range [][2]string{{"cap_add", "CapAdd"}, {"cap_drop", "CapDrop"}, {"dns", "Dns"}, {"dns_search", "DnsSearch"},
		{"extra_hosts", "ExtraHosts"}, {"security_opt", "SecurityOpt"}, {"group_add", "GroupAdd"}} {
		xs, err := asList(svc[pair[0]], pair[0])
		if err != nil {
			return Built{}, err
		}
		if len(xs) == 0 {
			host[pair[1]] = nil
		} else {
			out := make([]any, len(xs))
			for i, x := range xs {
				out[i] = fmt.Sprint(x)
			}
			host[pair[1]] = out
		}
	}
	devs, err := asList(svc["devices"], "devices")
	if err != nil {
		return Built{}, err
	}
	var devices []any
	for _, d := range devs {
		parts := strings.Split(fmt.Sprint(d), ":")
		in := parts[0]
		if len(parts) > 1 {
			in = parts[1]
		}
		perm := "rwm"
		if len(parts) > 2 {
			perm = parts[2]
		}
		devices = append(devices, map[string]any{"PathOnHost": parts[0], "PathInContainer": in, "CgroupPermissions": perm})
	}
	if len(devices) == 0 {
		host["Devices"] = nil
	} else {
		host["Devices"] = devices
	}
	if sc, ok := svc["sysctls"].(map[string]any); ok && len(sc) > 0 {
		out := map[string]any{}
		for k, v := range sc {
			out[k] = fmt.Sprint(v)
		}
		host["Sysctls"] = out
	} else {
		host["Sysctls"] = nil
	}
	shm, err := parseBytes(svc["shm_size"])
	if err != nil {
		return Built{}, err
	}
	if shm == 0 {
		shm = 67108864
	}
	host["ShmSize"] = shm
	mem, err := parseBytes(svc["mem_limit"])
	if err != nil {
		return Built{}, err
	}
	host["Memory"] = mem
	cpus, _ := strconv.ParseFloat(strAny(svc["cpus"]), 64)
	if svc["cpus"] != nil {
		switch n := svc["cpus"].(type) {
		case int:
			cpus = float64(n)
		case float64:
			cpus = n
		}
	}
	host["NanoCpus"] = int(cpus * 1e9)
	host["PidMode"] = strAny(svc["pid"])
	if strAny(svc["ipc"]) != "" {
		host["IpcMode"] = strAny(svc["ipc"])
	} else if strAny(host["IpcMode"]) == "host" {
		host["IpcMode"] = "private"
	}
	if lg, ok := svc["logging"].(map[string]any); ok {
		opts := map[string]any{}
		if o, ok := lg["options"].(map[string]any); ok {
			for k, v := range o {
				opts[fmt.Sprint(k)] = fmt.Sprint(v)
			}
		}
		driver := strAny(lg["driver"])
		if driver == "" {
			driver = "json-file"
		}
		host["LogConfig"] = map[string]any{"Type": driver, "Config": opts}
	} else {
		host["LogConfig"] = map[string]any{"Type": "json-file", "Config": map[string]any{}}
	}
	labels := map[string]any{}
	switch lb := svc["labels"].(type) {
	case map[string]any:
		for k, v := range lb {
			labels[k] = fmt.Sprint(v)
		}
	case []any:
		for _, x := range lb {
			s := fmt.Sprint(x)
			k, v, ok := strings.Cut(s, "=")
			if !ok {
				v = ""
			}
			labels[k] = v
		}
	}
	imgLabels := m(oldImageCfg, "Labels")
	for k, v := range m(m(attrs, "Config"), "Labels") {
		if strings.HasPrefix(k, "com.docker.") && !same(imgLabels[k], v) {
			labels[k] = v
		}
	}
	body["Labels"] = labels
	for _, pair := range [][2]string{{"hostname", "Hostname"}, {"user", "User"}, {"working_dir", "WorkingDir"}} {
		delete(body, pair[1])
		if strAny(svc[pair[0]]) != "" {
			body[pair[1]] = strAny(svc[pair[0]])
		}
	}
	body["Tty"] = truthy(svc["tty"])
	body["OpenStdin"] = truthy(svc["stdin_open"])

	mode := strAny(svc["network_mode"])
	curNets := m(m(attrs, "NetworkSettings"), "Networks")
	cid := str(attrs, "Id")
	if mode != "" {
		host["NetworkMode"] = mode
		delete(body, "NetworkingConfig")
		built.ExtraNetworks = map[string]map[string]any{}
		if mode != "bridge" && mode != "default" && !strings.HasPrefix(mode, "container:") && mode != "host" && mode != "none" {
			body["NetworkingConfig"] = map[string]any{"EndpointsConfig": map[string]any{mode: endpoint(m(curNets, mode), cid)}}
		}
	} else {
		names, err := netNames(yamlText)
		if err != nil {
			return Built{}, err
		}
		if len(names) == 0 {
			names = []string{"bridge"}
		}
		host["NetworkMode"] = names[0]
		body["NetworkingConfig"] = map[string]any{"EndpointsConfig": map[string]any{names[0]: endpoint(m(curNets, names[0]), cid)}}
		extra := map[string]map[string]any{}
		for _, n := range names[1:] {
			extra[n] = endpoint(m(curNets, n), cid)
		}
		built.ExtraNetworks = extra
	}
	nm := str(host, "NetworkMode")
	if strings.HasPrefix(nm, "container:") || nm == "host" || nm == "none" {
		if nm != "host" {
			delete(body, "Hostname")
			delete(body, "Domainname")
		}
		delete(body, "NetworkingConfig")
		if nm != "host" && nm != "none" {
			for _, k := range []string{"PortBindings", "Dns", "DnsSearch", "ExtraHosts", "Links"} {
				delete(host, k)
			}
			delete(body, "ExposedPorts")
		}
		if nm == "host" || nm == "none" {
			host["PortBindings"] = nil
		}
		built.ExtraNetworks = map[string]map[string]any{}
	}
	body["HostConfig"] = host
	built.Body = body
	return built, nil
}

func asList(v any, key string) ([]any, error) {
	if v == nil {
		return nil, nil
	}
	switch xs := v.(type) {
	case string:
		return []any{xs}, nil
	case []any:
		return xs, nil
	default:
		return nil, fmt.Errorf("'%s' must be a list", key)
	}
}

func parsePorts(entries []any) (map[string]any, map[string]any, error) {
	bindings := map[string]any{}
	for _, e := range entries {
		var hip, hp, target, proto string
		proto = "tcp"
		switch x := e.(type) {
		case map[string]any:
			target = fmt.Sprint(x["target"])
			if x["protocol"] != nil && fmt.Sprint(x["protocol"]) != "" {
				proto = fmt.Sprint(x["protocol"])
			}
			if x["published"] != nil {
				hp = fmt.Sprint(x["published"])
			}
			hip = strAny(x["host_ip"])
		default:
			spec := fmt.Sprint(e)
			if i := strings.LastIndex(spec, "/"); i >= 0 {
				spec, proto = spec[:i], spec[i+1:]
			}
			parts := strings.Split(spec, ":")
			switch len(parts) {
			case 3:
				hip, hp, target = parts[0], parts[1], parts[2]
			case 2:
				hp, target = parts[0], parts[1]
			default:
				target = parts[0]
			}
		}
		if !allDigits(target) || (hp != "" && !allDigits(strings.Split(hp, "-")[0])) {
			return nil, nil, fmt.Errorf("Invalid port: %v", e)
		}
		key := target + "/" + proto
		bindings[key] = append(anySlice(bindings[key]), map[string]any{"HostIp": hip, "HostPort": hp})
	}
	exposed := map[string]any{}
	for k := range bindings {
		exposed[k] = map[string]any{}
	}
	return bindings, exposed, nil
}

func parseVolumes(entries []any) ([]any, error) {
	var binds []any
	for _, e := range entries {
		var src, dst, mode string
		switch x := e.(type) {
		case map[string]any:
			src, dst = strAny(x["source"]), strAny(x["target"])
			if truthy(x["read_only"]) {
				mode = ":ro"
			}
		default:
			parts := strings.Split(fmt.Sprint(e), ":")
			if len(parts) == 1 {
				dst = parts[0]
			} else {
				src, dst = parts[0], parts[1]
				if len(parts) > 2 {
					mode = ":" + strings.Join(parts[2:], ":")
				}
			}
		}
		if !strings.HasPrefix(dst, "/") {
			return nil, fmt.Errorf("Invalid volume (container path must be absolute): %v", e)
		}
		if strings.HasPrefix(src, ".") {
			return nil, fmt.Errorf("Relative paths are not supported for docker run containers: %v", e)
		}
		if src != "" {
			binds = append(binds, src+":"+dst+mode)
		} else {
			binds = append(binds, dst)
		}
	}
	return binds, nil
}

func parseBytes(v any) (int, error) {
	if v == nil || v == "" {
		return 0, nil
	}
	switch n := v.(type) {
	case int:
		return n, nil
	case int64:
		return int(n), nil
	case float64:
		return int(n), nil
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	i := 0
	for i < len(s) && (s[i] == '.' || (s[i] >= '0' && s[i] <= '9')) {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("Invalid size: %v", v)
	}
	num, err := strconv.ParseFloat(strings.TrimSpace(s[:i]), 64)
	if err != nil {
		return 0, fmt.Errorf("Invalid size: %v", v)
	}
	unit := strings.ToLower(strings.TrimSpace(s[i:]))
	mult, ok := map[string]float64{"": 1, "b": 1, "k": 1024, "kb": 1024, "m": 1024 * 1024, "mb": 1024 * 1024, "g": 1024 * 1024 * 1024, "gb": 1024 * 1024 * 1024}[unit]
	if !ok {
		return 0, fmt.Errorf("Invalid size: %v", v)
	}
	return int(num * mult), nil
}

func netNames(yamlText string) ([]string, error) {
	var doc yaml.Node
	if err := yamlx.Unmarshal([]byte(yamlText), &doc); err != nil {
		return nil, err
	}
	svc := firstService(&doc)
	if svc == nil {
		return nil, nil
	}
	n := mapGet(svc, "networks")
	if n == nil || n.Kind == 0 {
		return nil, nil
	}
	if n.Kind == yaml.SequenceNode {
		var names []string
		for _, c := range n.Content {
			names = append(names, c.Value)
		}
		return names, nil
	}
	if n.Kind == yaml.MappingNode {
		var names []string
		for i := 0; i+1 < len(n.Content); i += 2 {
			names = append(names, n.Content[i].Value)
		}
		return names, nil
	}
	return nil, fmt.Errorf("'networks' must be a list")
}

func firstService(doc *yaml.Node) *yaml.Node {
	root := doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	svcs := mapGet(root, "services")
	if svcs == nil || svcs.Kind != yaml.MappingNode || len(svcs.Content) < 2 {
		return nil
	}
	return svcs.Content[1]
}

func mapGet(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func allDigits(s string) bool {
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

func strAny(v any) string {
	s, _ := v.(string)
	return s
}

func splitWords(s string) ([]any, error) {
	var out []any
	var cur strings.Builder
	quote := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == ' ' || c == '\t' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(c)
	}
	if quote != 0 {
		return nil, fmt.Errorf("No closing quotation")
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out, nil
}
