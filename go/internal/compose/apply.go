package compose

import (
	"fmt"
	"github.com/boystyle2010/appmanager-pro/go/internal/yamlx"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

const (
	QuickCheckSeconds = 10
	WatchTotalSeconds = 120
)

// Probe = kết quả _probe_container_sync mà apply cần.
type Probe struct {
	ID, Status, Health string
	Restarting         bool
	HCLimit            int // giây để healthcheck kịp kết luận (0 = không có healthcheck)
	RestartCount       int
	ExitCode           int
}

// Applier = save_and_apply_compose. Hàm nil thì bước đó bỏ qua (test gán đủ).
type Applier struct {
	DataDir string
	TryLock func(name string) (unlock func(), ok bool)
	// Held = lock.locked() (không chiếm). nil = không ai giữ.
	Held         func(name string) bool
	Validate     func(yaml, dir string) (bool, string)
	Up           func(name, composePath, dir string, extra []string) (int, string)
	Probe        func(name string) (Probe, error)
	Wait         func(name string, log func(string), window int, base *Probe) (bool, string)
	Diag         func(name string) string
	SaveGood     func(name, path, yaml string)
	RollbackText func(name, path, current string) (string, string)
	Window       func() int
	Self         func(name, path, title, from, rollback, backupFile string) error
	History      func(name, title, version, status, message string)
	// ApplyRun (docker run)
	Recreate     func(name, image, yaml string, window int, rollback bool, log func(string)) (ok, rolled bool, reason string)
	AutoRollback func() bool
	SelfRun      func(yaml string) error
	Now          func() time.Time
	Mono         func() float64
	Sleep        func(time.Duration)
	// SyncWatch: test chạy theo dõi trong cùng goroutine.
	SyncWatch bool

	// Shared: tiến trình + số lần sửa của mọi app. Máy chủ dựng một Applier cho mỗi request nên phải dùng CHUNG
	// (FIX-56): không thì /compose/apply-status luôn trống và lần lưu mới không huỷ được theo dõi của lần trước.
	Shared *ApplyState

	who string
}

// ApplyState = _APPLY_STATE + _WATCH_TASKS.
type ApplyState struct {
	mu    sync.Mutex
	state map[string]jsonx.Ordered
	gen   map[string]int
}

func (a *Applier) shared() *ApplyState {
	if a.Shared == nil {
		a.Shared = &ApplyState{}
	}
	return a.Shared
}

func (a *Applier) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Applier) mono() float64 {
	if a.Mono != nil {
		return a.Mono()
	}
	return float64(time.Now().UnixNano()) / 1e9
}

func (a *Applier) sleep(d time.Duration) {
	if a.Sleep != nil {
		a.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (a *Applier) ProgressName() string            { return a.who }
func (a *Applier) SetState(name string, kv ...any) { a.set(name, kv...) }

func (a *Applier) set(name string, kv ...any) {
	sh := a.shared()
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.state == nil {
		sh.state = map[string]jsonx.Ordered{}
	}
	st := sh.state[name]
	for i := 0; i+1 < len(kv); i += 2 {
		st = st.Set(kv[i].(string), kv[i+1])
	}
	st = st.Set("at", jsonx.PyFloat(float64(a.now().UnixNano())/1e9))
	sh.state[name] = st
}

func (a *Applier) nextGen(name string) int {
	sh := a.shared()
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.gen == nil {
		sh.gen = map[string]int{}
	}
	sh.gen[name]++
	return sh.gen[name]
}

func (a *Applier) generation(name string) int {
	sh := a.shared()
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return sh.gen[name]
}

// Status = apply_status(). Thứ tự khoá = thứ tự đã ghi (until bị bỏ; remaining thêm cuối khi phase watch).
func (a *Applier) Status(name string) jsonx.Ordered {
	sh := a.shared()
	sh.mu.Lock()
	defer sh.mu.Unlock()
	st := append(jsonx.Ordered(nil), sh.state[name]...)
	if len(st) == 0 {
		return jsonx.Ordered{{Key: "phase", Val: ""}}
	}
	if st.Str("phase") == "watch" {
		until := st.Float("until")
		rem := int(until - float64(a.now().UnixNano())/1e9 + 0.5)
		if rem < 0 {
			rem = 0
		}
		st = st.Set("remaining", rem)
	}
	out := jsonx.Ordered{}
	for _, kv := range st {
		if kv.Key != "until" {
			out = append(out, kv)
		}
	}
	return out
}

// Apply = save_and_apply_compose cho app compose (nhánh docker run do caller tách).
// service = app_info["service"] (tên container sau khi sửa lấy từ đúng service đó).
func (a *Applier) Apply(name, title, version, service, composePath, raw string, isSelf bool) jsonx.Ordered {
	var unlock func()
	if a.TryLock != nil {
		var ok bool
		unlock, ok = a.TryLock(name)
		if !ok {
			return failApply("This app is being updated or changed right now. Please wait for it to finish.")
		}
	}
	g := a.nextGen(name) // lần sửa mới huỷ theo dõi cũ (theo dõi cũ thấy generation lệch thì dừng, không trả compose)
	a.who = name
	sh := a.shared()
	sh.mu.Lock()
	if sh.state != nil {
		delete(sh.state, name)
	}
	sh.mu.Unlock()
	a.set(name, "phase", "apply", "waited", 0, "total", 0, "hc", false)
	res, after := a.locked(name, title, version, service, composePath, raw, isSelf)
	if unlock != nil {
		unlock() // nhả trước khi theo dõi nền (Python: task chạy sau khi ra khỏi async with)
	}
	if _, ok := res.Get("watching"); !ok {
		phase := "failed"
		if truth(res, "ok") {
			phase = "ok"
		}
		a.set(name, "phase", phase, "message", res.Str("error"))
	}
	if after != nil {
		run := func() { after(g) }
		if a.SyncWatch {
			run()
		} else {
			go run()
		}
	}
	return res
}

func (a *Applier) locked(name, title, version, service, composePath, raw string, isSelf bool) (jsonx.Ordered, func(int)) {
	dir := filepath.Dir(composePath)
	if a.Validate != nil {
		ok, msg := a.Validate(raw, dir)
		if !ok {
			return failApply(msg), nil
		}
	}
	original, err := os.ReadFile(composePath)
	if err != nil {
		return failApply("No docker-compose.yml found"), nil
	}
	rollback := string(original)
	if a.RollbackText != nil {
		rollback, _ = a.RollbackText(name, composePath, rollback)
	}
	backup, err := a.backup(name, string(original))
	if err != nil {
		return failApply(noBackup(err)), nil
	}
	backs := a.listBackups(name)
	if err := pyx.WriteText(composePath, raw); err != nil {
		return failApply(err.Error()), nil
	}
	if isSelf {
		if a.Self != nil {
			if err := a.Self(name, composePath, title, version, rollback, backup); err != nil {
				msg := "Self-recreate failed: " + err.Error()
				if werr := pyx.WriteText(composePath, string(original)); werr != nil {
					msg += "; docker-compose.yml could not be restored: " + werr.Error()
				}
				return failApply(msg), nil
			}
		}
		return jsonx.Ordered{
			{Key: "ok", Val: true}, {Key: "self_update", Val: true}, {Key: "backup", Val: backup},
			{Key: "logs", Val: fmt.Sprintf("Saved backup %s. Recreating AppManager Pro via helper (it is checked and rolled back automatically if it does not start)...", backup)},
		}, nil
	}
	var lines []string
	window := 25
	if a.Window != nil {
		window = a.Window()
	}
	var base *Probe
	if a.Probe != nil {
		if p, err := a.Probe(name); err == nil {
			base = &p
		}
	}
	rc, upLogs := 1, ""
	if a.Up != nil {
		rc, upLogs = a.Up(name, composePath, dir, nil)
	}
	started := a.mono()
	lines = append(lines, upLogs)
	newName := nameAfter(raw, service, name)
	unchanged := ""
	if rc == 0 && base != nil && newName == name && a.Probe != nil {
		if now, err := a.Probe(name); err == nil && now.ID == base.ID && now.Status == "running" && !now.Restarting && now.Health != "unhealthy" {
			unchanged = "Container was not recreated (no change for this app); it is still running"
		}
	}
	healthy, reason := false, ""
	if unchanged != "" {
		healthy, reason = true, unchanged
	} else if rc == 0 {
		quick := QuickCheckSeconds
		if window < quick {
			quick = window
		}
		lines = append(lines, fmt.Sprintf("==> Checking the app for %ds (then watching it in the background)...", quick))
		if a.Wait != nil {
			healthy, reason = a.Wait(newName, func(string) {}, quick, base)
		}
	} else {
		healthy, reason = false, fmt.Sprintf("docker compose up failed (exit %d)", rc)
	}
	lines = append(lines, "==> "+reason)
	if healthy {
		remaining := 0
		if unchanged == "" && a.Probe != nil {
			if now, err := a.Probe(newName); err == nil && now.Status == "running" {
				total := WatchTotalSeconds
				if now.Health == "starting" { // healthcheck chưa kết luận: theo dõi tới khi nó kịp báo (FIX-53)
					total = max(total, now.HCLimit)
				}
				remaining = int(float64(total) - (a.mono() - started))
			}
		}
		res := jsonx.Ordered{{Key: "ok", Val: true}, {Key: "backup", Val: backup}, {Key: "backups", Val: backs}}
		var after func(int)
		if remaining >= 5 {
			lines = append(lines, fmt.Sprintf("==> Watching the app for %ds more in the background; if it crashes, the previous docker-compose.yml is restored automatically.", remaining))
			res = res.Set("watching", remaining)
			a.set(name, "phase", "watch", "until", float64(a.now().UnixNano())/1e9+float64(remaining), "total", remaining, "message", "", "logs", "")
			after = func(g int) {
				a.watch(g, name, newName, title, version, composePath, raw, rollback, window, remaining)
			}
		} else if a.SaveGood != nil {
			a.SaveGood(newName, composePath, raw)
		}
		res = res.Set("logs", joinLines(lines))
		return res, after
	}
	if rc == 0 && a.Diag != nil {
		if d := a.Diag(newName); d != "" {
			lines = append(lines, d)
		}
	}
	rbOK, rbReason := a.restore(name, composePath, rollback, window, &lines)
	msg := fmt.Sprintf("The app did not start with the new compose (%s). The previous docker-compose.yml was restored and the app is running again.", reason)
	if strings.HasPrefix(rbReason, errNotRestored) {
		msg = fmt.Sprintf("The app did not start with the new compose (%s). %s.", reason, rbReason)
	} else if !rbOK {
		msg = fmt.Sprintf("The app did not start with the new compose (%s). The previous docker-compose.yml was restored, but the app still does not start (%s). Check the logs.", reason, rbReason)
	}
	return jsonx.Ordered{
		{Key: "ok", Val: false}, {Key: "error", Val: msg}, {Key: "logs", Val: joinLines(lines)},
		{Key: "backup", Val: backup}, {Key: "backups", Val: backs},
	}, nil
}

func (a *Applier) restore(name, path, rollback string, window int, lines *[]string) (bool, string) {
	if err := pyx.WriteText(path, rollback); err != nil {
		reason := errNotRestored + err.Error()
		*lines = append(*lines, "[ERROR] "+reason)
		return false, reason
	}
	*lines = append(*lines, "==> The app did not start correctly with the new compose. Restoring the previous docker-compose.yml...")
	rc, logs := 1, ""
	if a.Up != nil {
		rc, logs = a.Up(name, path, filepath.Dir(path), []string{"--force-recreate"})
	}
	if logs != "" {
		*lines = append(*lines, logs)
	}
	ok, reason := false, fmt.Sprintf("docker compose up failed (exit %d)", rc)
	if rc == 0 && a.Wait != nil {
		ok, reason = a.Wait(name, func(string) {}, window, nil)
	}
	*lines = append(*lines, "==> Previous compose: "+reason)
	return ok, reason
}

func (a *Applier) watch(g int, name, newName, title, version, path, raw, rollback string, window, seconds int) {
	defer func() {
		if rec := recover(); rec != nil {
			if a.generation(name) == g {
				a.set(name, "phase", "ok", "message", fmt.Sprintf("Background check stopped: %v", rec))
			}
		}
	}()
	if a.generation(name) != g || a.Probe == nil {
		return
	}
	base, err := a.Probe(newName)
	if err != nil || a.generation(name) != g {
		if a.generation(name) == g {
			a.drop(name)
		}
		return
	}
	end := a.mono() + float64(seconds)
	fail := ""
	for a.mono() < end {
		if a.generation(name) != g {
			return
		}
		left := end - a.mono()
		step := 3.0
		if left < step {
			step = left
		}
		if step < 0.2 {
			step = 0.2
		}
		a.sleep(time.Duration(step * float64(time.Second)))
		if a.generation(name) != g {
			return
		}
		info, err := a.Probe(newName)
		if err != nil || a.generation(name) != g {
			if a.generation(name) == g {
				a.drop(name)
			}
			return
		}
		if info.ID != base.ID {
			a.drop(name)
			return
		}
		if info.Health == "unhealthy" {
			fail = "Healthcheck reports unhealthy"
			break
		}
		if info.Restarting || info.RestartCount > base.RestartCount {
			fail = fmt.Sprintf("Container keeps restarting (count=%d)", info.RestartCount)
			break
		}
		if info.Status == "exited" || info.Status == "dead" {
			if info.ExitCode == 0 {
				break
			}
			fail = fmt.Sprintf("Container exited with code %d", info.ExitCode)
			break
		}
	}
	if a.generation(name) != g {
		return
	}
	if fail == "" {
		if a.SaveGood != nil {
			a.SaveGood(newName, path, raw)
		}
		a.set(name, "phase", "ok", "message", "")
		return
	}
	cur := ""
	if b, err := os.ReadFile(path); err == nil {
		cur = string(b)
	}
	busy := a.Held != nil && a.Held(name)
	lines := []string{"==> The app crashed after the change: " + fail}
	if a.Diag != nil {
		if d := a.Diag(newName); d != "" {
			lines = append(lines, d)
		}
	}
	var status, msg string
	if busy || cur != raw {
		msg = fmt.Sprintf("The app crashed after the compose change (%s). docker-compose.yml was changed again or the app is being updated, so it was not restored automatically.", fail)
		status = "failed"
	} else {
		a.set(name, "phase", "restoring", "message", fail)
		var unlock func()
		if a.TryLock != nil {
			var ok bool
			unlock, ok = a.TryLock(name)
			if !ok {
				busy = true
			}
		}
		if busy {
			msg = fmt.Sprintf("The app crashed after the compose change (%s). docker-compose.yml was changed again or the app is being updated, so it was not restored automatically.", fail)
			status = "failed"
		} else {
			if unlock != nil {
				defer unlock()
			}
			rbOK, rbReason := a.restore(name, path, rollback, window, &lines)
			if rbOK {
				status = "rolled_back"
				msg = fmt.Sprintf("The app crashed after the compose change (%s). The previous docker-compose.yml was restored and the app is running again.", fail)
			} else if strings.HasPrefix(rbReason, errNotRestored) {
				status = "failed"
				msg = fmt.Sprintf("The app crashed after the compose change (%s). %s.", fail, rbReason)
			} else {
				status = "failed"
				msg = fmt.Sprintf("The app crashed after the compose change (%s). The previous docker-compose.yml was restored, but the app still does not start (%s). Check the logs.", fail, rbReason)
			}
		}
	}
	if a.generation(name) != g {
		return
	}
	if a.History != nil {
		a.History(name, orTitle(title, name), version, status, cut300(msg))
	}
	a.set(name, "phase", status, "message", msg, "reason", fail, "logs", joinLines(lines))
}

func (a *Applier) drop(name string) {
	sh := a.shared()
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.state != nil {
		delete(sh.state, name)
	}
}

// errNotRestored mở đầu lý do của restore() khi KHÔNG ghi lại được file (không được báo là đã trả lại).
const errNotRestored = "The previous docker-compose.yml could not be written back: "

func noBackup(err error) string {
	return "Cannot save a backup of docker-compose.yml, so nothing was changed: " + err.Error()
}

func (a *Applier) backup(name, content string) (string, error) {
	safe := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_.", r) {
			return r
		}
		return '_'
	}, name)
	dir := filepath.Join(a.DataDir, "backups", safe)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	ts := a.now().UTC().Format("20060102_150405")
	fn := "compose_" + ts + ".yml"
	if err := pyx.WriteOver(filepath.Join(dir, fn), content); err != nil {
		return "", err
	}
	a.pruneBackups(dir)
	return fn, nil
}

func (a *Applier) pruneBackups(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type item struct {
		name string
		mt   int64
	}
	var ys []item
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yml") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		ys = append(ys, item{e.Name(), info.ModTime().UnixNano()})
	}
	sort.Slice(ys, func(i, j int) bool { return ys[i].mt > ys[j].mt })
	if len(ys) > 20 {
		for _, old := range ys[20:] {
			_ = os.Remove(filepath.Join(dir, old.name))
		}
	}
}

func (a *Applier) listBackups(name string) []any {
	dir := filepath.Join(a.DataDir, "backups", safeName(name))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []any{}
	}
	type item struct {
		name string
		size int64
		mt   time.Time
	}
	var ys []item
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yml") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		ys = append(ys, item{e.Name(), info.Size(), info.ModTime()})
	}
	sort.Slice(ys, func(i, j int) bool { return ys[i].mt.After(ys[j].mt) })
	if len(ys) > 20 {
		ys = ys[:20]
	}
	out := make([]any, len(ys))
	for i, y := range ys {
		out[i] = jsonx.Ordered{
			{Key: "filename", Val: y.name},
			{Key: "size", Val: y.size},
			{Key: "created_at", Val: y.mt.UTC().Format("2006-01-02 15:04:05 UTC")},
		}
	}
	return out
}

// ListBackups = list_backups() cho GET /compose.
func ListBackups(dataDir, name string) []any {
	return (&Applier{DataDir: dataDir}).listBackups(name)
}

// SaveComposeCopy = _create_backup() khi gộp file compose trùng.
func SaveComposeCopy(dataDir, name, content string) error {
	_, err := (&Applier{DataDir: dataDir}).backup(name, content)
	return err
}

// ReadBackup = rollback_compose đọc file (chặn path traversal). Lỗi = "Backup file not found".
func ReadBackup(dataDir, name, filename string) (string, error) {
	dir := filepath.Join(dataDir, "backups", safeName(name))
	target := filepath.Join(dir, filename)
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", errNotFound
	}
	abs, err := filepath.Abs(target)
	if err != nil || filepath.Dir(abs) != absDir {
		return "", errNotFound
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", errNotFound
	}
	return string(b), nil
}

var errNotFound = fmt.Errorf("Backup file not found")

func safeName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_.", r) {
			return r
		}
		return '_'
	}, name)
}

func nameAfter(raw, service, fallback string) string {
	var doc map[string]any
	if yamlx.UnmarshalMap([]byte(raw), &doc) != nil {
		return fallback
	}
	svcs, _ := doc["services"].(map[string]any)
	svc, _ := svcs[service].(map[string]any)
	if n, _ := svc["container_name"].(string); strings.TrimSpace(n) != "" {
		return strings.TrimSpace(n)
	}
	return fallback
}

func joinLines(lines []string) string {
	var keep []string
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			keep = append(keep, strings.TrimRight(l, "\n"))
		}
	}
	if len(keep) == 0 {
		return "Container recreated successfully."
	}
	return strings.Join(keep, "\n")
}

func failApply(msg string) jsonx.Ordered {
	return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "error", Val: msg}}
}

func truth(o jsonx.Ordered, k string) bool {
	v, ok := o.Get(k)
	b, _ := v.(bool)
	return ok && b
}

func orTitle(t, name string) string {
	if t == "" {
		return name
	}
	return t
}

func cut300(s string) string {
	r := []rune(s)
	if len(r) > 300 {
		return string(r[:300])
	}
	return s
}
