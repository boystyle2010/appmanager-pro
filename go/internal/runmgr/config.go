// Package runmgr = app/core/run_manager.py (bước 4.3): tạo lại container docker run từ inspect.
package runmgr

import (
	"encoding/json"
	"strings"
)

// OldSuffix = OLD_SUFFIX.
const OldSuffix = "-amp-old"

// Built = kết quả build_create_config: body POST /containers/create + mạng phụ nối sau.
type Built struct {
	Body          map[string]any
	ExtraNetworks map[string]map[string]any
}

// ImageRefWithTag = image_ref_with_tag().
func ImageRefWithTag(ref, tag string) string {
	if tag == "" {
		return ref
	}
	base := strings.SplitN(ref, "@", 2)[0]
	last := base[strings.LastIndex(base, "/")+1:]
	repo := base
	if strings.Contains(last, ":") {
		repo = base[:strings.LastIndex(base, ":")]
	}
	return repo + ":" + tag
}

// BuildCreateConfig = build_create_config(): body tạo container, chỉ giữ phần người dùng tự đặt
// (khác mặc định của image cũ) để image mới dùng mặc định của nó.
func BuildCreateConfig(attrs, oldImageCfg map[string]any, imageRef string) Built {
	cfg := m(attrs, "Config")
	host := cloneMap(m(attrs, "HostConfig"))
	cid, _ := attrs["Id"].(string)
	if oldImageCfg == nil {
		oldImageCfg = map[string]any{}
	}
	body := map[string]any{"Image": imageRef}
	if h, _ := cfg["Hostname"].(string); h != "" && !strings.HasPrefix(cid, h) {
		body["Hostname"] = h
	}
	for _, key := range []string{"Domainname", "Tty", "OpenStdin", "StdinOnce", "StopTimeout"} {
		if truthy(cfg[key]) {
			body[key] = cfg[key]
		}
	}
	for _, key := range []string{"User", "WorkingDir", "StopSignal"} {
		if truthy(cfg[key]) && !same(cfg[key], oldImageCfg[key]) {
			body[key] = cfg[key]
		}
	}
	imgEnv := map[string]bool{}
	for _, e := range strs(oldImageCfg["Env"]) {
		imgEnv[e] = true
	}
	var env []any
	for _, e := range strs(cfg["Env"]) {
		if !imgEnv[e] {
			env = append(env, e)
		}
	}
	if len(env) > 0 {
		body["Env"] = env
	}
	for _, key := range []string{"Cmd", "Entrypoint"} {
		if val := userList(cfg[key], oldImageCfg[key]); val != nil {
			body[key] = val
		}
	}
	if hc, ok := cfg["Healthcheck"].(map[string]any); ok && len(hc) > 0 && !same(hc, oldImageCfg["Healthcheck"]) {
		body["Healthcheck"] = hc
	}
	imgLabels := m(oldImageCfg, "Labels")
	labels := map[string]any{}
	for k, v := range m(cfg, "Labels") {
		if !same(imgLabels[k], v) {
			labels[k] = v
		}
	}
	if len(labels) > 0 {
		body["Labels"] = labels
	}
	imgPorts := map[string]bool{}
	for k := range m(oldImageCfg, "ExposedPorts") {
		imgPorts[k] = true
	}
	exposed := map[string]any{}
	for p := range m(cfg, "ExposedPorts") {
		if !imgPorts[p] {
			exposed[p] = map[string]any{}
		}
	}
	for p := range m(host, "PortBindings") {
		exposed[p] = map[string]any{}
	}
	if len(exposed) > 0 {
		body["ExposedPorts"] = exposed
	}
	binds := anySlice(host["Binds"])
	bound := map[string]bool{}
	for _, b := range binds {
		s, _ := b.(string)
		if strings.Count(s, ":") >= 1 {
			parts := strings.Split(s, ":")
			if len(parts) >= 2 {
				bound[parts[1]] = true
			}
		}
	}
	for _, raw := range anySlice(host["Mounts"]) {
		if mm, ok := raw.(map[string]any); ok {
			if t, _ := mm["Target"].(string); t != "" {
				bound[t] = true
			}
		}
	}
	for _, raw := range anySlice(attrs["Mounts"]) {
		mm, ok := raw.(map[string]any)
		if !ok || mm["Type"] != "volume" {
			continue
		}
		name, _ := mm["Name"].(string)
		dest, _ := mm["Destination"].(string)
		if name == "" || dest == "" || bound[dest] {
			continue
		}
		line := name + ":" + dest
		if rw, ok := mm["RW"].(bool); ok && !rw {
			line += ":ro"
		}
		binds = append(binds, line)
	}
	if len(binds) == 0 {
		host["Binds"] = nil
	} else {
		host["Binds"] = binds
	}
	host["Links"] = fixLinks(host["Links"])
	body["HostConfig"] = host

	nets := m(m(attrs, "NetworkSettings"), "Networks")
	mode, _ := host["NetworkMode"].(string)
	if mode == "" {
		mode = "default"
	}
	primary := ""
	if _, ok := nets[mode]; ok {
		primary = mode
	} else if len(nets) > 0 && !strings.HasPrefix(mode, "container:") {
		// Python lấy mạng đầu tiên theo thứ tự JSON của Docker. Sau khi giải map, thứ tự đó mất —
		// chọn tên nhỏ nhất (xem ALLOWED_DIFF).
		for name := range nets {
			if primary == "" || name < primary {
				primary = name
			}
		}
	}
	endpoints := map[string]map[string]any{}
	for name, raw := range nets {
		ep, _ := raw.(map[string]any)
		endpoints[name] = endpoint(ep, cid)
	}
	extra := map[string]map[string]any{}
	if !strings.HasPrefix(mode, "container:") && mode != "host" && mode != "none" {
		if primary != "" {
			body["NetworkingConfig"] = map[string]any{"EndpointsConfig": map[string]any{primary: endpoints[primary]}}
		}
		for n, e := range endpoints {
			if n != primary {
				extra[n] = e
			}
		}
	}
	if strings.HasPrefix(str(m(body, "HostConfig"), "NetworkMode"), "container:") {
		stripSharedNet(body)
		extra = anyMap()
	}
	return Built{Body: body, ExtraNetworks: extra}
}

func stripSharedNet(body map[string]any) {
	for _, k := range []string{"Hostname", "Domainname", "ExposedPorts", "NetworkingConfig"} {
		delete(body, k)
	}
	host := m(body, "HostConfig")
	for _, k := range []string{"PortBindings", "Dns", "DnsOptions", "DnsSearch", "ExtraHosts", "PublishAllPorts", "Links"} {
		delete(host, k)
	}
	body["HostConfig"] = host
}

func endpoint(ep map[string]any, cid string) map[string]any {
	out := map[string]any{}
	if ipam, ok := ep["IPAMConfig"].(map[string]any); ok && len(ipam) > 0 {
		out["IPAMConfig"] = ipam
	}
	var aliases []any
	for _, a := range anySlice(ep["Aliases"]) {
		s, _ := a.(string)
		if s == "" {
			continue
		}
		if len(s) >= 12 && strings.HasPrefix(cid, s) {
			continue
		}
		aliases = append(aliases, s)
	}
	if len(aliases) > 0 {
		out["Aliases"] = aliases
	}
	if xs, ok := fixLinks(ep["Links"]).([]any); ok && len(xs) > 0 {
		out["Links"] = xs
	}
	if opts, ok := ep["DriverOpts"].(map[string]any); ok && len(opts) > 0 {
		out["DriverOpts"] = opts
	}
	if mac, _ := ep["MacAddress"].(string); mac != "" && out["IPAMConfig"] != nil {
		out["MacAddress"] = mac
	}
	return out
}

// fixLinks = _fix_links(): Docker viết link theo tên tạm /<tên>-amp-old:... -> trả về tên thật.
func fixLinks(v any) any {
	xs := anySlice(v)
	if len(xs) == 0 {
		if v == nil {
			return nil
		}
		if _, ok := v.([]any); ok {
			return xs
		}
		return v
	}
	out := make([]any, len(xs))
	for i, l := range xs {
		s := strOf(l)
		head, tail, found := strings.Cut(s, ":")
		if found && strings.HasSuffix(head, OldSuffix) {
			out[i] = strings.TrimSuffix(head, OldSuffix) + ":" + tail
		} else {
			out[i] = l
		}
	}
	return out
}

func userList(values, imageValues any) []any {
	xs := anySlice(values)
	if len(xs) == 0 {
		return nil
	}
	if same(values, imageValues) {
		return nil
	}
	out := make([]any, len(xs))
	copy(out, xs)
	return out
}

func anyMap() map[string]map[string]any { return map[string]map[string]any{} }

func m(o map[string]any, k string) map[string]any {
	if o == nil {
		return map[string]any{}
	}
	if v, ok := o[k].(map[string]any); ok && v != nil {
		return v
	}
	return map[string]any{}
}

func str(o map[string]any, k string) string {
	s, _ := o[k].(string)
	return s
}

func strs(v any) []string {
	out := []string{}
	for _, x := range anySlice(v) {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func anySlice(v any) []any {
	switch xs := v.(type) {
	case []any:
		return xs
	case []string:
		out := make([]any, len(xs))
		for i, s := range xs {
			out[i] = s
		}
		return out
	default:
		return nil
	}
}

func strOf(v any) string {
	s, _ := v.(string)
	return s
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	case int:
		return x != 0
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	default:
		return true
	}
}

func same(a, b any) bool {
	ja, ea := json.Marshal(a)
	jb, eb := json.Marshal(b)
	if ea != nil || eb != nil {
		return false
	}
	return string(ja) == string(jb)
}

func cloneMap(o map[string]any) map[string]any {
	if o == nil {
		return map[string]any{}
	}
	b, err := json.Marshal(o)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil || out == nil {
		return map[string]any{}
	}
	return out
}

// asMap đổi object JSON (map hoặc jsonx.Ordered) thành map. nil / không phải object → map rỗng.
func asMap(v any) map[string]any {
	if v == nil {
		return map[string]any{}
	}
	if o, ok := v.(map[string]any); ok {
		return o
	}
	b, err := json.Marshal(v)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil || out == nil {
		return map[string]any{}
	}
	return out
}
