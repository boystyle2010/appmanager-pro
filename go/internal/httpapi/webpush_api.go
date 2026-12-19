package httpapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/notify"
	"github.com/boystyle2010/appmanager-pro/go/internal/webpush"
)

// ---- Web Push (app/main.py: /api/notify/webpush*; gửi qua kênh thông báo "webpush")

var webpushSubSpec = []fieldSpec{{name: "subscription", kind: kODict, required: true}, {name: "name", kind: kStr, def: ""}}

var webpushIDSpec = []fieldSpec{{name: "id", kind: kStr, def: ""}}

func (s *Server) webpushRoutes() {
	m := s.mux
	m.HandleFunc("GET /api/notify/webpush", s.apiWebpushGet)
	m.HandleFunc("POST /api/notify/webpush/subscribe", s.apiWebpushSubscribe)
	m.HandleFunc("POST /api/notify/webpush/delete", s.apiWebpushDelete)
	m.HandleFunc("POST /api/notify/webpush/test", s.apiWebpushTest)
	s.notify.Email = notify.SendEmail
	s.notify.WebPush = func(title, body string, urgent bool, tag, url string, badge any) (bool, string) {
		var b *int64
		if badge != nil {
			n, err := jsonInt(badge)
			if err != nil {
				return false, err.Error()
			}
			b = &n
		}
		return s.webpush.SendAll(context.Background(), title, body, url, tag, urgent, "", b)
	}
}

// jsonInt = int(x) cho giá trị JSON (số nguyên, số thực cắt phần lẻ, chuỗi số, bool).
func jsonInt(v any) (int64, error) {
	switch x := v.(type) {
	case bool:
		if x {
			return 1, nil
		}
		return 0, nil
	case int64:
		return x, nil
	case int:
		return int64(x), nil
	case float64:
		return int64(math.Trunc(x)), nil
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n, nil
		}
		if f, err := x.Float64(); err == nil {
			return int64(math.Trunc(f)), nil
		}
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(strings.ReplaceAll(x, "_", "")), 10, 64); err == nil {
			return n, nil
		}
		return 0, &pyErr{"invalid literal for int() with base 10: '" + x + "'"}
	}
	return 0, &pyErr{"int() argument must be a string, a bytes-like object or a real number"}
}

type pyErr struct{ s string }

func (e *pyErr) Error() string { return e.s }

func (s *Server) hasWebpushChannel() bool {
	for _, c := range s.notify.Channels() {
		if c.Str("type") == "webpush" {
			return true
		}
	}
	return false
}

// GET /api/notify/webpush — khoá VAPID công khai + thiết bị đã bật.
func (s *Server) apiWebpushGet(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	pub, err := s.webpush.PublicKey()
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	devs := []any{}
	for _, x := range s.webpush.Subscriptions() {
		devs = append(devs, webpush.PublicSub(x))
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "public_key", Val: pub}, {Key: "devices", Val: devs},
		{Key: "channel", Val: s.hasWebpushChannel()}})
}

// POST /api/notify/webpush/subscribe
func (s *Server) apiWebpushSubscribe(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, webpushSubSpec)
	if !ok {
		return
	}
	sub, _ := b["subscription"].(jsonx.Ordered)
	uname := user.Str("username")
	rec, err := s.webpush.Add(sub, b.str("name"), uname)
	if err != nil {
		errorJSON(w, 400, err.Error())
		return
	}
	if !s.hasWebpushChannel() {
		_, _ = s.notify.Upsert(jsonx.Ordered{{Key: "type", Val: "webpush"}, {Key: "name", Val: "Web Push"},
			{Key: "events", Val: anyList(notify.Events)}, {Key: "config", Val: jsonx.Ordered{}}})
	}
	pub := webpush.PublicSub(rec)
	s.audit(r, uname, "webpush_subscribe", rec.Str("name"), pub.Str("service"), true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "device", Val: pub}})
}

// POST /api/notify/webpush/delete
func (s *Server) apiWebpushDelete(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, webpushIDSpec)
	if !ok {
		return
	}
	rec := s.webpush.Remove(b.str("id"))
	if rec == nil {
		errorJSON(w, 404, "Device not found")
		return
	}
	s.audit(r, user.Str("username"), "webpush_delete", rec.Str("name"), "", true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}})
}

// POST /api/notify/webpush/test — gửi thử tới một (hoặc mọi) thiết bị.
func (s *Server) apiWebpushTest(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	b, ok := readBody(w, r, webpushIDSpec)
	if !ok {
		return
	}
	title, body := s.notify.Native("test", "", "", jsonx.Ordered{})
	okk, msg := s.webpush.SendAll(r.Context(), title, body, "/", "test", false, b.str("id"), nil)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: okk}, {Key: "message", Val: msg}})
}
