package notify

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
)

// FIX-49: kênh chậm không giữ tin của kênh khác; trong một kênh tin nghiêm trọng đi trước.
func TestSlowChannelDoesNotBlockOthers(t *testing.T) {
	n := newTestNotifier(t)
	n.Net = netx.New(n.DB, t.TempDir())
	n.Sleep = func(time.Duration) {}
	var mu sync.Mutex
	var got []string
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 4096)
		k, _ := r.Body.Read(b)
		if strings.HasPrefix(r.URL.Path, "/slow") {
			<-release
		}
		mu.Lock()
		got = append(got, r.URL.Path+" "+string(b[:k]))
		mu.Unlock()
	}))
	defer srv.Close()
	slow := o("id", "s", "type", "webhook", "config", o("url", srv.URL+"/slow"))
	fast := o("id", "f", "type", "webhook", "config", o("url", srv.URL+"/fast"))
	for _, x := range []string{"one", "two", "three"} {
		n.enqueue(job{slow, x, "", "update_available", o()})
	}
	time.Sleep(50 * time.Millisecond) // "one" đang gửi
	n.enqueue(job{slow, "urgent", "", "security", o()})
	n.enqueue(job{fast, "quick", "", "security", o()})
	end := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		k := len(got)
		mu.Unlock()
		if k == 1 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("fast channel is stuck behind the slow one")
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(release)
	n.WaitIdle(5 * time.Second)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 5 {
		t.Fatal(got)
	}
	for i, w := range []string{"quick", "one", "urgent", "two", "three"} {
		if !strings.Contains(got[i], w) {
			t.Fatalf("%d: %s, want %s", i, got[i], w)
		}
	}
}

func TestQueueIsBoundedAndKeepsCritical(t *testing.T) {
	n := newTestNotifier(t)
	n.sending["c"] = true // không có luồng gửi: chỉ xem hàng đợi
	ch := o("id", "c")
	n.enqueue(job{ch, "crit", "", "security", nil})
	for i := 0; i < maxQueued+50; i++ {
		n.enqueue(job{ch, "x", "", "update_available", nil})
	}
	if q := n.queues["c"]; len(q) != maxQueued || q[0].title != "crit" || n.pending != maxQueued {
		t.Fatal(len(q), q[0].title, n.pending)
	}
}
