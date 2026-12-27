package updater

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
)

// HealthMaxWait = HEALTH_MAX_WAIT: app có start_period dài thì chờ đúng theo healthcheck của nó (FIX-53).
// SaveMaxWait: lưu / sửa cấu hình — trình duyệt đang chờ câu trả lời; compose còn được theo dõi tiếp ở nền.
const (
	HealthMaxWait = 600
	SaveMaxWait   = 120
)

// Probe = kết quả _probe_container_sync().
type Probe struct {
	ID           string
	Status       string
	Restarting   bool
	ExitCode     int
	RestartCount int
	Health       string
	HCLimit      int
}

var digitRe = regexp.MustCompile(`\d`)

// FinalVersion = _final_version(): phiên bản ghi vào Lịch sử. Tag kênh (beta, latest…) không có số
// thì dùng phiên bản thật đã tra trên registry.
func FinalVersion(running, target, tag string) string {
	v := strings.TrimSpace(running)
	generic := apps.GenericVersions[strings.ToLower(v)] || (tag != "" && strings.EqualFold(v, tag)) || !digitRe.MatchString(v)
	if generic && target != "" && digitRe.MatchString(target) {
		return target
	}
	if v != "" {
		return v
	}
	return target
}

// SplitImageRef = _split_image_ref(): 'ghcr.io/a/b:tag' → (repo, tag); không tag → latest; digest → ("", "").
func SplitImageRef(ref string) (string, string) {
	if ref == "" || strings.Contains(ref, "@") {
		return "", ""
	}
	last := ref[strings.LastIndex(ref, "/")+1:]
	if i := strings.LastIndex(last, ":"); i >= 0 {
		repo, tag := ref[:len(ref)-len(last)+i], last[i+1:]
		return repo, tag
	}
	return ref, "latest"
}

func num(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return 0
	}
}

// HealthLimit = thời gian tối đa (giây) để healthcheck kịp báo: start_period + (retries+1)×interval + 5, kẹp 10…600.
// FIX-22: bản Python dùng `Retries or 3` nên Retries = 0 bị coi là thiếu và chờ như 3 lần. 0 là giá trị hợp lệ
// (hỏng ngay lần đầu). Thiếu khoá vẫn là mặc định Docker = 3. Interval 0 / thiếu = 30 s (mặc định Docker).
func HealthLimit(hc map[string]any) int {
	const ns = 1_000_000_000.0
	interval := num(hc["Interval"])
	if _, ok := hc["Interval"]; !ok || interval == 0 {
		interval = 30 * ns
	}
	start := num(hc["StartPeriod"])
	retries := 3.0
	if v, ok := hc["Retries"]; ok {
		retries = num(v)
	}
	sec := start/ns + (interval/ns)*(retries+1) + 5
	n := int(sec)
	if n < 10 {
		n = 10
	}
	if n > HealthMaxWait {
		n = HealthMaxWait
	}
	return n
}

// hasHealthcheck = Test không rỗng và phần tử đầu khác "NONE".
func hasHealthcheck(hc map[string]any) bool {
	test, _ := hc["Test"].([]any)
	if len(test) == 0 {
		return false
	}
	s, _ := test[0].(string)
	return s != "NONE"
}

// ProbeContainer = _probe_container_sync().
func ProbeContainer(ctx context.Context, c *docker.Client, name string) (Probe, error) {
	o, err := c.InspectContainer(ctx, name)
	if err != nil {
		return Probe{}, err
	}
	st := docker.M(o, "State")
	health := docker.S(docker.M(st, "Health"), "Status")
	hc := docker.M(docker.M(o, "Config"), "Healthcheck")
	p := Probe{
		ID: docker.S(o, "Id"), Status: docker.S(st, "Status"), Restarting: truth(st["Restarting"]),
		ExitCode: int(num(st["ExitCode"])), RestartCount: int(num(o["RestartCount"])), Health: health,
	}
	if hasHealthcheck(hc) {
		p.HCLimit = HealthLimit(hc)
	}
	return p, nil
}

func truth(v any) bool {
	b, _ := v.(bool)
	return b
}

// Judge = _judge(): kết luận ngay, hoặc decided=false khi chưa đủ.
func Judge(info Probe, baseCount int) (ok bool, reason string, decided bool) {
	if info.Health == "unhealthy" {
		return false, "Healthcheck reports unhealthy", true
	}
	if info.Restarting || info.RestartCount > baseCount {
		return false, fmt.Sprintf("Container keeps restarting (count=%d)", info.RestartCount), true
	}
	if info.Status == "exited" || info.Status == "dead" {
		if info.ExitCode == 0 {
			return true, "Container finished with exit code 0", true
		}
		return false, fmt.Sprintf("Container exited with code %d", info.ExitCode), true
	}
	return false, "", false
}

// HealthProgress = callback(waited, total, waiting_healthcheck) — HEALTH_PROGRESS của Python.
type HealthProgress func(waited, total int, waitingHC bool)

type healthKey struct{}

// WithHealthProgress gắn callback vào context (compose apply ở bước 4.5 dùng chung WaitHealthy).
func WithHealthProgress(ctx context.Context, fn HealthProgress) context.Context {
	return context.WithValue(ctx, healthKey{}, fn)
}

func progressOf(ctx context.Context) HealthProgress {
	fn, _ := ctx.Value(healthKey{}).(HealthProgress)
	return fn
}

// WaitHealthy = _wait_healthy(). Sleep / Probe của Service được test thay.
func (u *Service) WaitHealthy(ctx context.Context, name string, log func(string), window int, baseline *Probe) (bool, string) {
	return u.WaitHealthyMax(ctx, name, log, window, baseline, HealthMaxWait)
}

// WaitHealthyMax: chờ healthcheck tối đa maxWait giây.
func (u *Service) WaitHealthyMax(ctx context.Context, name string, log func(string), window int, baseline *Probe, maxWait int) (bool, string) {
	prog := progressOf(ctx)
	waited := 0
	last := ""
	limit := window
	var info Probe
	for {
		var err error
		info, err = u.probe(ctx, name)
		if err != nil {
			return false, fmt.Sprintf("Container not found after update (%s)", err.Error())
		}
		last = info.Status
		base := 0
		if baseline != nil && baseline.ID == info.ID {
			base = baseline.RestartCount
		}
		if ok, reason, decided := Judge(info, base); decided {
			return ok, reason
		}
		if info.Health == "healthy" {
			return true, "Healthcheck is healthy"
		}
		waiting := info.Health == "starting" && info.HCLimit > 0
		if waiting {
			// đúng _wait_healthy: limit = max(window, hc_limit), không giữ limit đã nới nếu lần đo sau nhỏ hơn
			limit = window
			if hc := min(info.HCLimit, maxWait); hc > limit {
				limit = hc
			}
		}
		if prog != nil {
			func() {
				defer func() { _ = recover() }()
				prog(waited, limit, waiting)
			}()
		}
		if waited >= limit {
			break
		}
		step := 3
		if limit-waited < step {
			step = limit - waited
		}
		u.sleep(time.Duration(step) * time.Second)
		waited += step
	}
	if last == "running" && info.Health == "starting" {
		return true, fmt.Sprintf("Running after %ds (healthcheck has not reported yet)", waited)
	}
	return last == "running", fmt.Sprintf("Status after %ds: %s", waited, last)
}

// Diagnostics = _diagnostics_sync() + bọc lỗi như _send_diagnostics (luôn có newline cuối).
func (u *Service) Diagnostics(ctx context.Context, name string) string {
	text, err := u.diagnostics(ctx, name)
	if err != nil {
		return fmt.Sprintf("--- Cannot collect diagnostics: %s\n", err.Error())
	}
	return "\n" + text
}

func (u *Service) diagnostics(ctx context.Context, name string) (string, error) {
	return u.diagnosticsTail(ctx, name, 60)
}

// diagnosticsTail = _diagnostics_sync(name, tail). Không có newline đầu (recreate docker run, tail 40).
func (u *Service) diagnosticsTail(ctx context.Context, name string, tail int) (string, error) {
	if u.Docker == nil {
		return "", fmt.Errorf("docker is not connected")
	}
	o, err := u.Docker.InspectContainer(ctx, name)
	if err != nil {
		return "", err
	}
	st := docker.M(o, "State")
	var b strings.Builder
	fmt.Fprintf(&b, "--- Container state: status=%s exit_code=%s restarts=%s error=%s\n",
		pyNone(st, "Status"), pyNum(st, "ExitCode", false), pyNum(o, "RestartCount", true), errOrDash(docker.S(st, "Error")))
	logs := healthLogs(docker.M(st, "Health")["Log"])
	if n := len(logs); n > 3 {
		logs = logs[n-3:]
	}
	for _, e := range logs {
		msg := strings.TrimSpace(strOf(e["Output"]))
		if msg == "" {
			msg = "(no output)"
		}
		r := []rune(msg)
		if len(r) > 500 {
			msg = string(r[:500])
		}
		fmt.Fprintf(&b, "--- Healthcheck exit %s: %s\n", pyScalar(e["ExitCode"]), msg)
	}
	text := "(empty)"
	raw, lerr := u.containerLogs(ctx, name, o, tail)
	if lerr != nil {
		text = fmt.Sprintf("(cannot read logs: %s)", lerr.Error())
	} else if s := strings.TrimRightFunc(raw, unicode.IsSpace); s != "" {
		text = s
	}
	fmt.Fprintf(&b, "--- Last %d log lines of %s:\n%s\n", tail, name, text)
	return b.String(), nil
}

func (u *Service) containerLogs(ctx context.Context, name string, o docker.Obj, tail int) (string, error) {
	tty, _ := docker.M(o, "Config")["Tty"].(bool)
	s, err := u.Docker.Logs(ctx, name, tty, docker.LogOptions{Tail: tail})
	if err != nil {
		return "", err
	}
	defer s.Close()
	b, _, err := s.All(1 << 20)
	if err != nil && len(b) == 0 {
		return "", err
	}
	return replaceUTF8(b), nil
}

func healthLogs(v any) []map[string]any {
	xs, _ := v.([]any)
	out := make([]map[string]any, 0, len(xs))
	for _, e := range xs {
		if m, ok := e.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func pyNone(o docker.Obj, k string) string {
	v, ok := o[k]
	if !ok || v == nil {
		return "None"
	}
	return pyScalar(v)
}

// pyNum: missing → "None", trừ defaultZero (RestartCount mặc định 0 như .get(k, 0)).
func pyNum(o docker.Obj, k string, defaultZero bool) string {
	v, ok := o[k]
	if !ok || v == nil {
		if defaultZero {
			return "0"
		}
		return "None"
	}
	return pyScalar(v)
}

func pyScalar(v any) string {
	if v == nil {
		return "None"
	}
	switch n := v.(type) {
	case float64:
		if n == float64(int64(n)) {
			return fmt.Sprintf("%d", int64(n))
		}
		return fmt.Sprintf("%v", n)
	case int:
		return fmt.Sprintf("%d", n)
	case int64:
		return fmt.Sprintf("%d", n)
	case string:
		return n
	case bool:
		if n {
			return "True"
		}
		return "False"
	default:
		return fmt.Sprint(v)
	}
}

func errOrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func strOf(v any) string {
	s, _ := v.(string)
	return s
}

// replaceUTF8 = decode(errors="replace").
func replaceUTF8(b []byte) string {
	var buf strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			buf.WriteRune('\uFFFD')
			b = b[1:]
			continue
		}
		buf.WriteRune(r)
		b = b[n:]
	}
	return buf.String()
}

// cut19 = id[:19] của Python.
func cut19(id string) string {
	if len(id) > 19 {
		return id[:19]
	}
	return id
}

func (u *Service) probe(ctx context.Context, name string) (Probe, error) {
	if u.Probe != nil {
		return u.Probe(ctx, name)
	}
	if u.Docker == nil {
		return Probe{}, fmt.Errorf("docker is not connected")
	}
	return ProbeContainer(ctx, u.Docker, name)
}

func (u *Service) sleep(d time.Duration) {
	if u.Sleep != nil {
		u.Sleep(d)
		return
	}
	time.Sleep(d)
}
