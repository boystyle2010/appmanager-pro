package selfupdate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// World là Docker + lệnh của container phụ. Test gán hàm giả.
type World struct {
	DataDir     string
	Now         func() time.Time
	Sleep       func(time.Duration)
	Run         func(cmd []string, cwd string) int
	Healthy     func(name string, window int) (bool, string)
	Diag        func(name string)
	Exists      func(name string) bool
	Stop        func(name string) error
	Start       func(name string) error
	Rename      func(from, to string) error
	Remove      func(name string, force bool) error
	Tag         func(imageID, repo, tag string) error
	ImageOf     func(name string) string
	IDOf        func(name string) string // ID đầy đủ; "" = không có / không hỏi được
	HasImage    func(ref string) bool
	RemoveImage func(id string) error
	Create      func(name string, body map[string]any, extra map[string]map[string]any) (string, error)
	Running     func(name string) bool // nil = không kiểm status (chỉ Exists)
	lines       []string
}

func (w *World) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *World) sleep(d time.Duration) {
	if w.Sleep != nil {
		w.Sleep(d)
	}
}

func (w *World) log(msg string) {
	w.lines = append(w.lines, fmt.Sprintf("[%s] %s", w.now().Format("15:04:05"), msg))
}

func (w *World) run(cmd []string, cwd string) int {
	w.log("$ " + strings.Join(cmd, " "))
	if w.Run == nil {
		w.log("[ERROR] no command runner")
		return 1
	}
	return w.Run(cmd, cwd)
}

// Run = main() của helper (không gồm finish()). 0 = xong hoặc đã ghi kết quả.
func (w *World) RunJob() int {
	raw, err := os.ReadFile(JobPath(w.DataDir))
	if err != nil {
		fmt.Printf("[ERROR] Cannot read %s: %v\n", JobPath(w.DataDir), err)
		return 1
	}
	obj, err := jsonx.Loads(raw)
	if err != nil {
		fmt.Printf("[ERROR] Cannot read %s: %v\n", JobPath(w.DataDir), err)
		return 1
	}
	job, _ := obj.(jsonx.Ordered)
	if st, err := os.Stat(ProgressPath(w.DataDir)); err == nil && !st.IsDir() {
		w.recover(job)
		return 0
	}
	_ = os.WriteFile(ProgressPath(w.DataDir), []byte(fmt.Sprintf(`{"started": %d}`, w.now().Unix())), 0o644)
	if _, ok := job.Get("run_body"); ok {
		w.sleep(2 * time.Second)
		return w.runMode(job)
	}
	w.sleep(2 * time.Second)
	return w.composeMode(job)
}

func (w *World) writeResult(job jsonx.Ordered, status, message string) {
	res := jsonx.Ordered{
		{Key: "container", Val: job.Str("container")},
		{Key: "title", Val: job.Str("title")},
		{Key: "from_version", Val: job.Str("from_version")},
		{Key: "to_version", Val: job.Str("to_version")},
		{Key: "mode", Val: job.Str("mode")},
		{Key: "history_mode", Val: job.Str("history_mode")},
		{Key: "status", Val: status},
		{Key: "message", Val: message},
		{Key: "finished", Val: int(w.now().Unix())},
		{Key: "log", Val: strings.Join(w.lines, "\n")},
	}
	js, err := jsonx.Dumps(res, jsonx.PyDefault)
	if err != nil {
		return
	}
	tmp := strings.TrimSuffix(ResultPath(w.DataDir), ".json") + ".tmp"
	if err := os.WriteFile(tmp, []byte(js), 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, ResultPath(w.DataDir))
}

// restoreCompose ghi lại compose_original. true = nội dung file thực sự đổi.
func (w *World) restoreCompose(job jsonx.Ordered) bool {
	v, ok := job.Get("compose_original")
	if !ok || v == nil {
		return false
	}
	text, _ := v.(string)
	path := job.Str("compose_path")
	if cur, err := os.ReadFile(path); err == nil && string(cur) == text {
		return false
	}
	if err := pyx.WriteText(path, text); err != nil {
		w.log("[ERROR] Cannot restore docker-compose.yml: " + err.Error())
		return false
	}
	w.log("==> docker-compose.yml restored to the previous content")
	return true
}

// jobWindow: khoá window thiếu → 120. FIX-33: 0 là 0 (bản Python `int(x or 120)` coi 0 như thiếu).
func jobWindow(job jsonx.Ordered) int {
	v, ok := job.Get("window")
	if !ok || v == nil {
		return 120
	}
	n := int(job.Float("window"))
	if n < 0 {
		return 120
	}
	return n
}

// composeCmd = docker compose [-p project] [--env-file stack.env] -f file ….
// FIX-34: helper Python không truyền -p nên stack Portainer bị tạo lại sai project.
func composeCmd(job jsonx.Ordered, compose string, args ...string) []string {
	if v, _ := job.Get("compose_cmd"); v != nil { // AppManager chạy từ nhiều file: lệnh gốc dựng sẵn, đủ mọi -f
		if xs, ok := v.([]any); ok && len(xs) > 0 {
			var cmd []string
			for _, x := range xs {
				cmd = append(cmd, pyx.Str(x))
			}
			return append(cmd, args...)
		}
	}
	cmd := []string{"docker", "compose"}
	if p := strings.TrimSpace(job.Str("compose_project")); p != "" {
		cmd = append(cmd, "-p", p)
		env := filepath.Join(filepath.Dir(compose), "stack.env")
		if st, err := os.Stat(env); err == nil && !st.IsDir() {
			cmd = append(cmd, "--env-file", env)
		}
	}
	cmd = append(cmd, "-f", compose)
	return append(cmd, args...)
}

func (w *World) composeMode(job jsonx.Ordered) int {
	if hasEdit(job) {
		var err error
		job, err = applyEdit(w, job)
		if err != nil {
			w.log("[ERROR] Cannot edit docker-compose.yml: " + err.Error())
			w.restoreCompose(job)
			w.writeResult(job, "failed", "Cannot edit docker-compose.yml: "+err.Error())
			return 1
		}
	}
	name := job.Str("container")
	compose := job.Str("compose_path")
	cwd := filepath.Dir(compose)
	window := jobWindow(job)
	var svc []string
	if s := job.Str("service"); s != "" {
		svc = []string{s}
	}
	if job.Str("mode") == "update" {
		cmd := composeCmd(job, compose, append([]string{"pull"}, svc...)...)
		if w.run(cmd, cwd) != 0 {
			w.restoreCompose(job)
			w.writeResult(job, "failed", "docker compose pull failed; nothing was changed")
			return 1
		}
	}
	up := composeCmd(job, compose, append([]string{"up", "-d", "--force-recreate", "--no-deps"}, svc...)...)
	rc := w.run(up, cwd)
	var ok bool
	var reason string
	if rc == 0 {
		w.log(fmt.Sprintf("==> Checking the new container for up to %ds...", window))
		ok, reason = w.healthy(name, window)
	} else {
		ok, reason = false, fmt.Sprintf("docker compose up failed (exit %d)", rc)
	}
	w.log("==> " + reason)
	if ok {
		w.maybePrune(job, name)
		msg := "Recreated"
		if job.Str("mode") == "update" {
			msg = "Updated"
		}
		w.writeResult(job, "success", msg)
		return 0
	}
	if w.Diag != nil {
		w.Diag(name)
	}
	w.log("==> Rolling back to the previous version (database is kept)...")
	changed := w.restoreCompose(job)
	if upOK, why := w.retagPrevious(job, changed); !upOK {
		w.writeResult(job, "failed", reason+"; Cannot restore previous image: "+why)
		return 1
	}
	rbOK, rbReason := w.recreate(up, cwd, name, window)
	w.log("==> Rollback: " + rbReason)
	if !rbOK && job.Str("db_backup") != "" {
		if w.Diag != nil {
			w.Diag(name)
		}
		w.log("==> Previous version does not start with the current database; restoring the database backup...")
		w.restoreDB(job)
		rbOK, rbReason = w.recreate(up, cwd, name, window)
		w.log("==> Rollback with restored database: " + rbReason)
	}
	if rbOK {
		w.writeResult(job, "rolled_back", reason+"; previous version restored")
		return 1
	}
	if w.Diag != nil {
		w.Diag(name)
	}
	w.writeResult(job, "failed", reason+"; rollback failed: "+rbReason)
	return 1
}

// retagPrevious gắn image cũ vào tag. FIX-27 / FIX-28: gắn tag lỗi, hoặc image là digest (không gắn được),
// mà file compose không đổi → không compose up (tag / digest vẫn trỏ vào bản hỏng).
func (w *World) retagPrevious(job jsonx.Ordered, composeChanged bool) (bool, string) {
	old := job.Str("old_image_id")
	if old == "" {
		return true, ""
	}
	ref := job.Str("image_ref")
	repo, tag := splitRef(ref)
	if repo == "" {
		if strings.Contains(ref, "@") {
			msg := "image is pinned by digest"
			w.log("[ERROR] Cannot re-tag previous image: " + msg)
			if !composeChanged {
				return false, msg
			}
		}
		return true, ""
	}
	if w.Tag == nil {
		return true, ""
	}
	if err := w.Tag(old, repo, tag); err != nil {
		w.log("[ERROR] Cannot re-tag previous image: " + err.Error())
		if !composeChanged {
			return false, err.Error()
		}
		return true, ""
	}
	w.log(fmt.Sprintf("==> Previous image %s re-tagged as %s:%s", cut19(old), repo, tag))
	return true, ""
}

func (w *World) recreate(up []string, cwd, name string, window int) (bool, string) {
	if rc := w.run(up, cwd); rc != 0 {
		return false, fmt.Sprintf("docker compose up failed (exit %d)", rc)
	}
	return w.healthy(name, window)
}

func (w *World) healthy(name string, window int) (bool, string) {
	if w.Healthy == nil {
		return false, "no health check"
	}
	return w.Healthy(name, window)
}

func (w *World) maybePrune(job jsonx.Ordered, name string) {
	old := job.Str("old_image_id")
	if !truth(job, "prune_old_image") || old == "" || w.ImageOf == nil || w.RemoveImage == nil {
		return
	}
	cur := w.ImageOf(name)
	// inspect lỗi (chuỗi rỗng) hoặc vẫn đang dùng image cũ → không xoá (Python nuốt exception).
	if cur == "" || cur == old {
		return
	}
	if err := w.RemoveImage(old); err != nil {
		return
	}
	w.log("==> Removed old image " + cut19(old))
}

func (w *World) restoreDB(job jsonx.Ordered) {
	bak := filepath.Join(w.DataDir, job.Str("db_backup"))
	db := filepath.Join(w.DataDir, job.Str("db_name"))
	if job.Str("db_backup") == "" || job.Str("db_name") == "" {
		return
	}
	if w.Stop != nil {
		_ = w.Stop(job.Str("container"))
	}
	b, err := os.ReadFile(bak)
	if err != nil {
		w.log("[ERROR] Cannot restore the database: " + err.Error())
		return
	}
	_ = os.Remove(db + "-wal")
	_ = os.Remove(db + "-shm")
	tmp := db + ".restore"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		w.log("[ERROR] Cannot restore the database: " + err.Error())
		return
	}
	if err := os.Rename(tmp, db); err != nil {
		w.log("[ERROR] Cannot restore the database: " + err.Error())
		return
	}
	w.log("==> AppManager database restored to the copy taken before the update")
}

func (w *World) runMode(job jsonx.Ordered) int {
	name := job.Str("container")
	window := jobWindow(job)
	ref := job.Str("run_image_ref")
	if job.Str("mode") == "update" && ref != "" {
		if w.run([]string{"docker", "pull", ref}, "/") != 0 {
			if w.HasImage != nil && w.HasImage(ref) {
				w.log("[WARN] docker pull failed; using the image already on this host")
			} else {
				w.writeResult(job, "failed", "docker pull failed; nothing was changed")
				return 1
			}
		}
	}
	backup := name + "-amp-old"
	if msg := w.clearStale(backup); msg != "" {
		w.writeResult(job, "failed", msg)
		return 1
	}
	if w.IDOf != nil {
		mark, _ := json.Marshal(leftover{backup, w.IDOf(name)})
		if err := pyx.WriteOver(leftoverPath(w.DataDir), string(mark)); err != nil {
			w.writeResult(job, "failed", "Cannot record the update in the data folder: "+err.Error()+"; nothing was changed")
			return 1
		}
	}
	w.log(fmt.Sprintf("==> Stopping %s and keeping it as %s", name, backup))
	if w.Stop != nil {
		if err := w.Stop(name); err != nil {
			if w.Start != nil {
				_ = w.Start(name)
			}
			w.writeResult(job, "failed", "Cannot stop / rename AppManager: "+err.Error())
			return 1
		}
	}
	if w.Rename != nil {
		if err := w.Rename(name, backup); err != nil {
			if w.Start != nil {
				_ = w.Start(name)
			}
			w.writeResult(job, "failed", "Cannot stop / rename AppManager: "+err.Error())
			return 1
		}
	}
	body := map[string]any{}
	if v, ok := job.Get("run_body"); ok {
		body = asMap(v)
	}
	extra := map[string]map[string]any{}
	if v, ok := job.Get("run_extra_networks"); ok {
		if m, ok := v.(jsonx.Ordered); ok {
			for _, kv := range m {
				extra[kv.Key] = asMap(kv.Val)
			}
		}
	}
	id := ""
	var err error
	if w.Create == nil {
		err = fmt.Errorf("docker create is not available")
	} else {
		id, err = w.Create(name, body, extra)
	}
	ok := false
	reason := ""
	if err != nil {
		ok, reason = false, "Cannot create/start the new container: "+cut300(err.Error())
	} else {
		w.log(fmt.Sprintf("==> Checking the new container for up to %ds...", window))
		ok, reason = w.healthy(name, window)
	}
	w.log("==> " + reason)
	if ok {
		if w.Remove != nil {
			if err := w.Remove(backup, false); err != nil {
				w.log(fmt.Sprintf("[WARN] Could not remove %s: %s", backup, err.Error()))
			} else {
				_ = os.Remove(leftoverPath(w.DataDir))
				w.log(fmt.Sprintf("==> Removed %s (volumes and data kept)", backup))
			}
		}
		w.maybePrune(job, name)
		msg := "Recreated"
		if job.Str("mode") == "update" {
			msg = "Updated"
		}
		w.writeResult(job, "success", msg)
		return 0
	}
	if id != "" {
		if w.Diag != nil {
			w.Diag(name)
		}
		if w.Remove != nil {
			_ = w.Remove(name, true)
		}
	}
	w.log("==> Rolling back to the previous AppManager container (database is kept)...")
	if w.Rename != nil {
		_ = w.Rename(backup, name)
	}
	rbOK := false
	rbReason := ""
	if w.Start != nil {
		if err := w.Start(name); err != nil {
			rbOK, rbReason = false, "Cannot start the previous container: "+err.Error()
		}
	}
	if rbReason == "" {
		rbOK, rbReason = w.healthy(name, window)
	}
	w.log("==> Rollback: " + rbReason)
	if !rbOK && job.Str("db_backup") != "" {
		w.log("==> Previous version does not start with the current database; restoring the database backup...")
		w.restoreDB(job)
		if w.Start != nil {
			if err := w.Start(name); err != nil {
				rbOK, rbReason = false, err.Error()
			} else {
				rbOK, rbReason = w.healthy(name, window)
			}
		} else {
			rbOK, rbReason = w.healthy(name, window)
		}
		w.log("==> Rollback with restored database: " + rbReason)
	}
	if rbOK {
		w.writeResult(job, "rolled_back", reason+"; previous version restored")
		return 1
	}
	w.writeResult(job, "failed", reason+"; rollback failed: "+rbReason)
	return 1
}

const (
	runsNew       = iota // container mới
	runsUnchanged        // đúng container cũ, chưa ai thay
	runsPrevious         // container tạo lại từ bản cũ (đang trả lại thì bị cắt)
)

// whatRuns: container AppManager đang chạy là bản nào, so với lúc bắt đầu việc.
func (w *World) whatRuns(job jsonx.Ordered, name string) int {
	id, img := "", ""
	if w.IDOf != nil {
		id = w.IDOf(name)
	}
	if w.ImageOf != nil {
		img = w.ImageOf(name)
	}
	oldID, oldImg := job.Str("old_container_id"), job.Str("old_image_id")
	if oldID != "" && id == oldID {
		return runsUnchanged
	}
	if job.Str("mode") == "update" {
		if oldImg == "" || img != oldImg {
			return runsNew
		}
		if oldID == "" || id == "" { // việc do bản cũ tạo (chưa ghi ID)
			return runsUnchanged
		}
		return runsPrevious
	}
	// recreate: cùng image nên so nội dung compose — đã về bản cũ thì là đang trả lại
	if v, ok := job.Get("compose_original"); ok && v != nil && job.Str("compose_path") != "" {
		text, _ := v.(string)
		if cur, err := os.ReadFile(job.Str("compose_path")); err == nil && string(cur) == text {
			return runsPrevious
		}
	}
	return runsNew
}

// leftoverPath = file ghi {"name", "id"} của container cũ mà AppManager đang giữ tạm trong lúc tự cập nhật.
func leftoverPath(dataDir string) string { return filepath.Join(dataDir, "self-update-leftover.json") }

type leftover struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// clearStale xoá container "<tên>-amp-old" còn sót của lần tự cập nhật trước: chỉ khi đúng ID đã ghi trong leftoverPath
// và nó đang dừng. Trùng tên, cùng image cũng không đủ (FIX-54) → trả câu lỗi, không đụng vào.
func (w *World) clearStale(backup string) string {
	if w.Exists == nil || !w.Exists(backup) {
		return ""
	}
	var mark leftover
	if b, err := os.ReadFile(leftoverPath(w.DataDir)); err == nil {
		_ = json.Unmarshal(b, &mark)
	}
	if w.Running != nil && w.Running(backup) || w.IDOf == nil || mark.ID == "" || mark.Name != backup || mark.ID != w.IDOf(backup) {
		return "A container named " + backup + " already exists and was not left by AppManager. Rename or remove it first; nothing was changed"
	}
	if w.Remove != nil {
		if err := w.Remove(backup, true); err != nil {
			return "Cannot remove the leftover container " + backup + ": " + err.Error() + "; nothing was changed"
		}
	}
	_ = os.Remove(leftoverPath(w.DataDir))
	return ""
}

func (w *World) recover(job jsonx.Ordered) {
	name := job.Str("container")
	backup := name + "-amp-old"
	w.log("==> The self-update was interrupted (power loss or Docker restart); recovering AppManager...")
	cur := w.Exists != nil && w.Exists(name)
	old := w.Exists != nil && w.Exists(backup)
	oldID := job.Str("old_container_id")
	if old && oldID != "" && w.IDOf != nil && w.IDOf(backup) != oldID {
		w.log("==> " + backup + " was not created by this update; it is left alone")
		old = false
	}
	window := jobWindow(job)
	if cur {
		if w.Start != nil {
			_ = w.Start(name)
		}
		ok, reason := w.healthy(name, window)
		if ok {
			switch w.whatRuns(job, name) {
			case runsUnchanged: // FIX-44: bị cắt trước khi thay container — bản cũ vẫn chạy, không phải thành công
				w.restoreCompose(job)
				w.writeResult(job, "failed", "Interrupted before the change was applied; the previous version is still running")
				return
			case runsPrevious:
				w.writeResult(job, "rolled_back", "Interrupted; previous version restored")
				return
			}
			if old && oldID != "" && w.Remove != nil { // không biết ID thì chỉ trùng tên: không xoá
				if w.Remove(backup, false) == nil {
					_ = os.Remove(leftoverPath(w.DataDir))
				}
			}
			w.writeResult(job, "success", "Completed after an interruption")
			return
		}
		w.log("==> Current container: " + reason)
		if !old && !hasKey(job, "run_body") {
			changed := w.restoreCompose(job)
			if upOK, why := w.retagPrevious(job, changed); !upOK {
				w.writeResult(job, "failed", "Interrupted; Cannot restore previous image: "+why)
				return
			}
			compose := job.Str("compose_path")
			if compose != "" {
				svc := []string{}
				if s := job.Str("service"); s != "" {
					svc = []string{s}
				}
				cmd := composeCmd(job, compose, append([]string{"up", "-d", "--force-recreate", "--no-deps"}, svc...)...)
				_ = w.run(cmd, filepath.Dir(compose))
			}
			ok, why := w.healthy(name, window)
			msg := "Interrupted; previous version did not start: " + why
			st := "failed"
			if ok {
				msg, st = "Interrupted; previous version restored", "rolled_back"
			}
			w.writeResult(job, st, msg)
			return
		}
		if !old {
			w.writeResult(job, "failed", "Interrupted; the current AppManager container is not healthy ("+reason+") and no previous container is left")
			return
		}
		if w.Remove != nil {
			_ = w.Remove(name, true)
		}
	}
	if old {
		if w.Rename != nil {
			_ = w.Rename(backup, name)
		}
		if w.Start != nil {
			_ = w.Start(name)
		}
		ok, why := w.healthy(name, window)
		msg := "Interrupted; previous container did not start: " + why
		st := "failed"
		if ok {
			msg, st = "Interrupted; previous container restored", "rolled_back"
		}
		w.writeResult(job, st, msg)
		return
	}
	w.writeResult(job, "failed", "Interrupted and no AppManager container could be found")
}

// Finish = finish(): xoá job + progress khi container đang chạy. 1 = chưa chắc, Docker sẽ chạy lại helper.
func (w *World) Finish() int {
	if _, err := os.Stat(JobPath(w.DataDir)); err != nil {
		return 0
	}
	raw, err := os.ReadFile(JobPath(w.DataDir))
	if err != nil {
		return 1
	}
	var job map[string]any
	if json.Unmarshal(raw, &job) != nil {
		return 1
	}
	name, _ := job["container"].(string)
	if w.Exists != nil && !w.Exists(name) {
		w.log("[WARN] Cannot confirm that AppManager is running yet (not found); will retry after Docker restarts")
		return 1
	}
	if w.Running != nil && !w.Running(name) {
		if w.Start != nil {
			_ = w.Start(name)
		}
		if !w.Running(name) {
			return 1
		}
	}
	_ = os.Remove(JobPath(w.DataDir))
	_ = os.Remove(ProgressPath(w.DataDir))
	return 0
}

func splitRef(ref string) (string, string) {
	if ref == "" || strings.Contains(ref, "@") {
		return "", ""
	}
	last := ref[strings.LastIndex(ref, "/")+1:]
	if i := strings.LastIndex(last, ":"); i >= 0 {
		return ref[:len(ref)-len(last)+i], last[i+1:]
	}
	return ref, "latest"
}

func cut19(s string) string {
	if len(s) > 19 {
		return s[:19]
	}
	return s
}

func cut300(s string) string {
	if len(s) > 300 {
		return s[:300]
	}
	return s
}

func truth(o jsonx.Ordered, k string) bool {
	v, ok := o.Get(k)
	if !ok {
		return false
	}
	b, _ := v.(bool)
	return b
}

func hasKey(o jsonx.Ordered, k string) bool {
	_, ok := o.Get(k)
	return ok
}

func asMap(v any) map[string]any {
	switch m := v.(type) {
	case map[string]any:
		return m
	case jsonx.Ordered:
		out := map[string]any{}
		for _, kv := range m {
			out[kv.Key] = kv.Val
		}
		return out
	default:
		return map[string]any{}
	}
}
