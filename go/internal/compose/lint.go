package compose

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// Kiểm tra compose khi gõ (= app/core/compose_lint.py): cú pháp YAML + lỗi Compose hay gặp, có số dòng. Không gọi Docker.
// Một lỗi: {line, col, len (gốc 1, tính theo ký tự), sev: error|warning, code, params, msg (tiếng Anh), fix?};
// fix = {line, col, len, text}: thay `len` ký tự ở line:col bằng `text`.

// MaxProblems = MAX_PROBLEMS.
const MaxProblems = 50

func keySet(xs ...string) []string { sort.Strings(xs); return xs }

// Khoá hợp lệ (thêm khoá Compose mới → thêm ở đây VÀ ở compose_lint.py).
var (
	TopKeys     = keySet("version", "name", "services", "networks", "volumes", "configs", "secrets", "include", "models")
	ServiceKeys = keySet("annotations", "attach", "build", "blkio_config", "cap_add", "cap_drop", "cgroup", "cgroup_parent", "command",
		"configs", "container_name", "cpu_count", "cpu_percent", "cpu_shares", "cpu_period", "cpu_quota",
		"cpu_rt_runtime", "cpu_rt_period", "cpus", "cpuset", "credential_spec", "depends_on", "deploy", "develop",
		"device_cgroup_rules", "devices", "dns", "dns_opt", "dns_search", "domainname", "entrypoint", "env_file",
		"environment", "expose", "extends", "external_links", "extra_hosts", "gpus", "group_add", "healthcheck",
		"hostname", "image", "init", "ipc", "isolation", "labels", "label_file", "links", "logging", "mac_address",
		"mem_limit", "mem_reservation", "mem_swappiness", "memswap_limit", "models", "network_mode", "networks",
		"oom_kill_disable", "oom_score_adj", "pid", "pids_limit", "platform", "ports", "post_start", "pre_stop",
		"privileged", "profiles", "provider", "pull_policy", "pull_refresh_after", "read_only", "restart", "runtime",
		"scale", "secrets", "security_opt", "shm_size", "stdin_open", "stop_grace_period", "stop_signal",
		"storage_opt", "sysctls", "tmpfs", "tty", "ulimits", "use_api_socket", "user", "userns_mode", "uts",
		"volumes", "volumes_from", "working_dir")
	PortKeys    = keySet("target", "published", "host_ip", "protocol", "app_protocol", "mode", "name")
	VolumeKeys  = keySet("type", "source", "target", "read_only", "consistency", "bind", "volume", "tmpfs", "image")
	HealthKeys  = keySet("test", "interval", "timeout", "retries", "start_period", "start_interval", "disable")
	LoggingKeys = keySet("driver", "options")
	DependsKeys = keySet("condition", "restart", "required")
	SvcNetKeys  = keySet("aliases", "ipv4_address", "ipv6_address", "link_local_ips", "mac_address", "driver_opts",
		"priority", "gw_priority", "interface_name")
	BuildKeys = keySet("context", "dockerfile", "dockerfile_inline", "args", "ssh", "cache_from", "cache_to",
		"additional_contexts", "entitlements", "extra_hosts", "isolation", "labels", "network", "no_cache",
		"platforms", "privileged", "pull", "secrets", "shm_size", "tags", "target", "ulimits")
	DeployKeys = keySet("endpoint_mode", "labels", "mode", "placement", "replicas", "resources", "restart_policy",
		"rollback_config", "update_config")
	NetworkKeys = keySet("driver", "driver_opts", "attachable", "enable_ipv4", "enable_ipv6", "external", "internal",
		"ipam", "labels", "name")
	VolumeTopKeys = keySet("driver", "driver_opts", "external", "labels", "name")
	RestartValues = []string{"no", "always", "on-failure", "unless-stopped"}
	Protocols     = []string{"tcp", "udp", "sctp"}
	PullPolicies  = []string{"always", "never", "missing", "build", "if_not_present", "daily", "weekly"}
	Conditions    = []string{"service_started", "service_healthy", "service_completed_successfully"}
)

var (
	shortPortRe = regexp.MustCompile(`^(?:(?:\[[0-9a-fA-F:.]+\]|\d{1,3}(?:\.\d{1,3}){3}):)?(?:(\d+)(?:-(\d+))?:)?(\d+)(?:-(\d+))?(?:/(\w+))?\n?$`)
	onFailureRe = regexp.MustCompile(`^on-failure:\d+\n?$`)
	portNumRe   = regexp.MustCompile(`^(\d+)(?:-(\d+))?\n?$`)
)

type linter struct {
	lines    [][]rune
	problems []jsonx.Ordered
	seen     map[[2]int][]string
}

func newLinter(text string) *linter {
	l := &linter{seen: map[[2]int][]string{}}
	for _, s := range strings.Split(text, "\n") {
		l.lines = append(l.lines, []rune(s))
	}
	return l
}

func (l *linter) line(n int) []rune {
	if n > 0 && n <= len(l.lines) {
		return l.lines[n-1]
	}
	return nil
}

func fixOf(line, col, length int, text string) jsonx.Ordered {
	return jsonx.Ordered{{Key: "line", Val: line}, {Key: "col", Val: col}, {Key: "len", Val: length}, {Key: "text", Val: text}}
}

func (l *linter) add(line, col, length int, code, msg, sev string, params, fix jsonx.Ordered) {
	if len(l.problems) >= MaxProblems {
		return
	}
	for _, c := range l.seen[[2]int{line, col}] {
		if c == code {
			return
		}
	}
	l.seen[[2]int{line, col}] = append(l.seen[[2]int{line, col}], code)
	if sev == "" {
		sev = "error"
	}
	if params == nil {
		params = jsonx.Ordered{}
	}
	p := jsonx.Ordered{{Key: "line", Val: line}, {Key: "col", Val: col}, {Key: "len", Val: max(1, length)}, {Key: "sev", Val: sev},
		{Key: "code", Val: code}, {Key: "params", Val: params}, {Key: "msg", Val: msg}}
	if fix != nil {
		p = append(p, jsonx.KV{Key: "fix", Val: fix})
	}
	l.problems = append(l.problems, p)
}

// keyPos = node.lc.key(k); khoá gộp (không có vị trí riêng) → vị trí của map.
func keyPos(m *yaml.Node, e entry) (int, int) {
	if e.merged || e.k == nil {
		return pos(m)
	}
	return e.k.Line, e.k.Column
}

func entryOf(m *yaml.Node, key string) (entry, bool) {
	for _, e := range entries(m) {
		if e.key == key {
			return e, true
		}
	}
	return entry{}, false
}

// valuePos = node.lc.value(k) (map) — khoá gộp: vị trí của map.
func valuePos(m *yaml.Node, key string) (int, int) {
	e, ok := entryOf(m, key)
	if !ok || e.merged {
		return pos(m)
	}
	return pos(e.v)
}

// valueLen = value_len(): độ dài giá trị trên dòng (chuỗi có ngoặc → tới ngoặc đóng; không thì tới trước " #" / cuối dòng).
func (l *linter) valueLen(line, col int, value string) int {
	text := l.line(line)
	var rest []rune
	if col-1 <= len(text) && col >= 1 {
		rest = text[col-1:]
	}
	if len(rest) > 0 && (rest[0] == '\'' || rest[0] == '"') {
		for i := 1; i < len(rest); i++ {
			if rest[i] == rest[0] {
				return i + 1
			}
		}
		return len(rest)
	}
	if k := lazyValueEnd(rest); k > 0 {
		return k
	}
	return runeLen(value)
}

// lazyValueEnd = độ dài khớp của re.match(r"[^#]*?(?=\s+#|\s*$)", rest) (-1 = không khớp).
func lazyValueEnd(rest []rune) int {
	for k := 0; k <= len(rest); k++ {
		// (?=\s+#)
		j := k
		for j < len(rest) && pyx.IsSpace(rest[j]) {
			j++
		}
		if j > k && j < len(rest) && rest[j] == '#' {
			return k
		}
		// (?=\s*$): chỉ còn khoảng trắng (hoặc khoảng trắng rồi "\n" cuối)
		if j == len(rest) {
			return k
		}
		if k < len(rest) && rest[k] == '#' {
			return -1
		}
	}
	return -1
}

func runeLen(s string) int { return len([]rune(s)) }

// keys = _Linter.keys(): khoá lạ trong map (gần giống khoá hợp lệ → lỗi + gợi ý sửa; không → cảnh báo).
func (l *linter) keys(node *yaml.Node, allowed []string, where string) {
	if !isMap(node) {
		return
	}
	for _, e := range entries(node) {
		key := e.key
		if contains(allowed, key) || strings.HasPrefix(key, "x-") {
			continue
		}
		line, col := keyPos(node, e)
		if near := pyx.GetCloseMatches(key, allowed, 1, 0.75); len(near) > 0 {
			l.add(line, col, runeLen(key), "unknown_key_fix", "Unknown key '"+key+"' in "+where+". Did you mean '"+near[0]+"'?", "",
				jsonx.Ordered{{Key: "key", Val: key}, {Key: "where", Val: where}, {Key: "fix", Val: near[0]}}, fixOf(line, col, runeLen(key), near[0]))
		} else {
			l.add(line, col, runeLen(key), "unknown_key", "'"+key+"' is not a known key in "+where+"; docker compose may refuse it.", "warning",
				jsonx.Ordered{{Key: "key", Val: key}, {Key: "where", Val: where}}, nil)
		}
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// choice = _Linter.choice(): giá trị phải thuộc danh sách (có biến $ thì bỏ qua).
func (l *linter) choice(node *yaml.Node, key string, options []string) {
	val, ok := get(node, key)
	if !ok || isNull(val) || isBool(val) {
		return
	}
	sval := pyStr(val)
	if contains(options, sval) || strings.Contains(sval, "$") {
		return
	}
	line, col := valuePos(node, key)
	length := l.valueLen(line, col, sval)
	opts := strings.Join(options, ", ")
	params := jsonx.Ordered{{Key: "key", Val: key}, {Key: "value", Val: sval}, {Key: "options", Val: opts}}
	if near := pyx.GetCloseMatches(sval, options, 1, 0.6); len(near) > 0 {
		params = append(params, jsonx.KV{Key: "fix", Val: near[0]})
		text := l.line(line)
		quote := ""
		if col >= 1 && col-1 < len(text) && (text[col-1] == '\'' || text[col-1] == '"') {
			quote = string(text[col-1])
		}
		l.add(line, col, length, "bad_value_fix", "'"+sval+"' is not a valid value for "+key+". Did you mean '"+near[0]+"'?", "", params,
			fixOf(line, col, length, quote+near[0]+quote))
	} else {
		l.add(line, col, length, "bad_value", "'"+sval+"' is not a valid value for "+key+" ("+opts+").", "", params, nil)
	}
}

func portOK(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n >= 1 && n <= 65535
}

// portNumber = _Linter.port_number().
func (l *linter) portNumber(node *yaml.Node, key string) {
	val, ok := get(node, key)
	if !ok || isNull(val) {
		return
	}
	sval := pyx.Strip(pyStr(val))
	if strings.Contains(sval, "$") {
		return
	}
	m := portNumRe.FindStringSubmatch(sval)
	good := m != nil
	if good {
		for _, x := range m[1:] {
			if x != "" && !portOK(x) {
				good = false
			}
		}
	}
	if key == "published" && sval == "" {
		good = true
	}
	if !good {
		line, col := valuePos(node, key)
		l.add(line, col, l.valueLen(line, col, sval), "bad_port", "'"+sval+"' is not a valid port number (1-65535).", "",
			jsonx.Ordered{{Key: "value", Val: sval}}, nil)
	}
}
