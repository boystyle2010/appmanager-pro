package servers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
)

type note struct{ ev, title, body string }

// TestWatchOnce: watch_once() — 2 lần lỗi liền mới báo mất kết nối, kết nối lại thì báo kèm thời gian mất,
// trạng thái nhớ trong setting servers_down, máy đã xoá thì bỏ khỏi danh sách.
func TestWatchOnce(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	var up atomic.Bool
	up.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer amp_secret_token_1" {
			w.WriteHeader(401)
			return
		}
		if !up.Load() {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"detail":"boom"}`))
			return
		}
		switch r.URL.Path {
		case "/api/jobs":
			_, _ = w.Write([]byte(`{"jobs":[]}`))
		case "/api/health":
			_, _ = w.Write([]byte(`{"status":"ok","version":"0.30.0","apps":{"total":3},"updates":["a"],"token_scope":"read"}`))
		}
	}))
	defer srv.Close()
	n := netx.New(d, dir)
	s := New(d, n)
	clock := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { return clock }
	var notes []note
	s.Notify = func(ev, title, body string, _ jsonx.Ordered) { notes = append(notes, note{ev, title, body}) }
	s.Tr = func(k string) string { return "<" + k + ">" }
	ctx := context.Background()
	if got := s.WatchOnce(ctx); len(got) != 0 || d.HasSetting(WatchSetting) {
		t.Fatalf("no servers: %v", got)
	}
	rec, e := s.Upsert(Input{Name: "Máy B", URL: srv.URL, Token: "amp_secret_token_1", Verify: true})
	if e != nil {
		t.Fatal(e)
	}
	if got := s.WatchOnce(ctx); len(got) != 0 {
		t.Fatalf("healthy: %v", got)
	}
	st := s.Status(rec.ID)
	if ok, _ := st.Get("ok"); ok != true {
		t.Fatalf("status %v", st)
	}
	up.Store(false)
	if got := s.WatchOnce(ctx); len(got) != 0 {
		t.Fatalf("1st failure must not alert: %v", got)
	}
	if got := s.WatchOnce(ctx); strings.Join(got, ",") != "offline:Máy B" {
		t.Fatalf("2nd failure: %v", got)
	}
	if len(notes) != 1 || notes[0].title != "<server_offline>: Máy B" || notes[0].body != srv.URL+"\nMáy B: boom" {
		t.Fatalf("offline note %+v", notes)
	}
	if got := s.WatchOnce(ctx); len(got) != 0 {
		t.Fatalf("already down: %v", got)
	}
	if !strings.Contains(d.GetSetting(WatchSetting, ""), rec.ID) {
		t.Fatal("servers_down not saved")
	}
	up.Store(true)
	clock = clock.Add(2 * time.Hour)
	if got := s.WatchOnce(ctx); strings.Join(got, ",") != "online:Máy B" {
		t.Fatalf("back online: %v", got)
	}
	// mất từ (lần lỗi thứ 2 - 180 s) -> 2 giờ + 3 phút
	if notes[1].body != srv.URL+" · <down_for> 2 h 3 min" || notes[1].title != "<server_online>: Máy B" {
		t.Fatalf("online note %+v", notes[1])
	}
	if d.GetSetting(WatchSetting, "") != "{}" {
		t.Fatalf("servers_down = %q", d.GetSetting(WatchSetting, ""))
	}
	// máy đã xoá: bỏ khỏi servers_down
	_ = d.SetSetting(WatchSetting, `{"gone": 1.5, "`+rec.ID+`": 0}`)
	s.WatchOnce(ctx)
	if got := d.GetSetting(WatchSetting, ""); got != "{}" {
		t.Fatalf("deleted server kept: %q", got)
	}
}
