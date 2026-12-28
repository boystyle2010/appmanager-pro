package compose

import (
	"fmt"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// ApplyRun = apply_run_config(): tạo lại container docker run; hỏng thì chạy lại container cũ.
func (a *Applier) ApplyRun(name, title, version, image, raw string, isSelf bool) jsonx.Ordered {
	var unlock func()
	if a.TryLock != nil {
		var ok bool
		unlock, ok = a.TryLock(name)
		if !ok {
			return failApply("This app is being updated or changed right now. Please wait for it to finish.")
		}
		defer unlock()
	}
	a.who = name
	if isSelf {
		if a.SelfRun != nil {
			if err := a.SelfRun(raw); err != nil {
				return failApply(err.Error())
			}
		}
		return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "self_update", Val: true}}
	}
	sh := a.shared()
	sh.mu.Lock()
	if sh.state != nil {
		delete(sh.state, name)
	}
	sh.mu.Unlock()
	a.set(name, "phase", "apply", "waited", 0, "total", 0, "hc", false)
	window := 25
	if a.Window != nil {
		w := a.Window()
		if w < 10 {
			w = 10
		}
		if w > 120 {
			w = 120
		}
		window = w
	}
	auto := true
	if a.AutoRollback != nil {
		auto = a.AutoRollback()
	}
	var chunks []string
	ok, rolled, reason := false, false, "Apply failed"
	if a.Recreate != nil {
		ok, rolled, reason = a.Recreate(name, image, raw, window, auto, func(s string) { chunks = append(chunks, s) })
	}
	a.set(name, "phase", "done")
	logs := strings.Join(chunks, "")
	title = orTitle(title, name)
	if ok {
		if a.History != nil {
			a.History(name, title, version, "success", "Container settings changed (docker run)")
		}
		return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "logs", Val: logs}}
	}
	if rolled {
		msg := fmt.Sprintf("New settings failed (%s); previous container restored", reason)
		if a.History != nil {
			a.History(name, title, version, "rolled_back", cut300(msg))
		}
		return jsonx.Ordered{
			{Key: "ok", Val: false},
			{Key: "error", Val: fmt.Sprintf("The new settings did not work (%s); the previous container is running again.", reason)},
			{Key: "logs", Val: logs},
		}
	}
	if reason == "" {
		reason = "Apply failed"
	}
	return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "error", Val: reason}, {Key: "logs", Val: logs}}
}
