package servers

import (
	"context"
	"fmt"
	"math"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// downMap = _down_map(): {id: thời điểm bắt đầu mất kết nối} — nhớ qua khi khởi động lại.
func (s *Service) downMap() jsonx.Ordered {
	v, err := jsonx.Loads([]byte(s.DB.GetSetting(WatchSetting, "{}")))
	if o, ok := v.(jsonx.Ordered); ok && err == nil {
		return o
	}
	return jsonx.Ordered{}
}

// FmtDuration = _fmt_duration(sec).
func FmtDuration(sec float64) string {
	m := int64(math.Floor(sec / 60))
	if m >= 60 {
		return fmt.Sprintf("%d h %d min", m/60, m%60)
	}
	return fmt.Sprintf("%d min", max(m, 1))
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case jsonx.PyFloat:
		return float64(x), true
	case float64:
		return x, true
	case string:
		return 0, false
	}
	if n, ok := v.(interface{ Float64() (float64, error) }); ok {
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

func del(o jsonx.Ordered, k string) (jsonx.Ordered, any, bool) {
	for i, kv := range o {
		if kv.Key == k {
			return append(o[:i:i], o[i+1:]...), kv.Val, true
		}
	}
	return o, nil, false
}

// WatchOnce = watch_once(): kiểm tra mọi máy phụ; báo khi mất kết nối (2 lần liền) và khi kết nối lại.
// Trả các sự kiện đã báo ("offline:<tên>" / "online:<tên>").
func (s *Service) WatchOnce(ctx context.Context) []string {
	if !s.wmu.TryLock() { // max_instances=1
		return nil
	}
	defer s.wmu.Unlock()
	items := s.load()
	sent := []string{}
	if len(items) == 0 {
		return sent
	}
	results := s.probeMany(ctx, items)
	down := s.downMap()
	tr := s.Tr
	if tr == nil {
		tr = func(k string) string { return k }
	}
	notify := s.Notify
	if notify == nil {
		notify = func(string, string, string, jsonx.Ordered) {}
	}
	for i, sv := range items {
		st := results[i]
		okv, _ := st.Get("ok")
		if okv == true {
			s.smu.Lock()
			delete(s.fails, sv.ID)
			s.smu.Unlock()
			var since any
			var was bool
			if down, since, was = del(down, sv.ID); was {
				t, good := toFloat(since)
				if !good || t == 0 {
					t = s.now() // float(down.pop(sid) or time.time())
				}
				notify("server_offline", tr("server_online")+": "+sv.Name,
					sv.URL+" · "+tr("down_for")+" "+FmtDuration(s.now()-t),
					jsonx.Ordered{{Key: "server", Val: sv.Name}, {Key: "url", Val: sv.URL}, {Key: "online", Val: true}})
				sent = append(sent, "online:"+sv.Name)
			}
			continue
		}
		s.smu.Lock()
		s.fails[sv.ID]++
		n := s.fails[sv.ID]
		s.smu.Unlock()
		if _, already := down.Get(sv.ID); n >= FailsBeforeAlert && !already {
			down = append(down, jsonx.KV{Key: sv.ID, Val: jsonx.PyFloat(s.now() - 180*(FailsBeforeAlert-1))})
			errText := ""
			if e, _ := st.Get("error"); pyx.Truthy(e) {
				errText = pyx.Str(e)
			}
			notify("server_offline", tr("server_offline")+": "+sv.Name, pyx.Strip(sv.URL+"\n"+errText),
				jsonx.Ordered{{Key: "server", Val: sv.Name}, {Key: "url", Val: sv.URL}, {Key: "online", Val: false}, {Key: "error", Val: errText}})
			sent = append(sent, "offline:"+sv.Name)
		}
	}
	ids := map[string]bool{}
	for _, sv := range items {
		ids[sv.ID] = true
	}
	keep := jsonx.Ordered{}
	for _, kv := range down {
		if ids[kv.Key] {
			keep = append(keep, kv)
		}
	}
	txt, _ := jsonx.Dumps(keep, jsonx.Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "})
	_ = s.DB.SetSetting(WatchSetting, txt)
	return sent
}
