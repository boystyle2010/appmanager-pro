package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

const pyProgress = `
from app.core import jobs
out = []
for kind, status, log, pct in json.load(sys.stdin):
    j = {"kind": kind, "status": status, "log": log, "_pct": pct}
    out.append(jobs._progress(j))
print(json.dumps(out))
`

// TestProgressMatchesPython: bước + % đọc từ log giống jobs._progress (lúc vừa vào bước kiểm tra sức khoẻ).
func TestProgressMatchesPython(t *testing.T) {
	logs := []string{
		"", "Backing up settings\n", "Backing up settings\n  archive ok\n",
		"Backing up\n$ docker compose pull\nPulling web\nPull complete\nPull complete\nAlready exists\n",
		"$ docker pull x\n" + strings.Repeat("Download complete\n", 20),
		"Pulling x\n$ docker compose up -d\n", "==> Stopping a\n", "$ docker compose up\nPulling again\n",
		"$ docker compose up\nChecking the new container (healthcheck) for 45s\n", "Checking the new container\n",
		"Helper launched\n", "Pulling\nRolling back\n", "Rolled back to old image\nRefreshing update status\n",
		"Checking the new container for 0s\nRefreshing update status\n", "Pull complete before\n$ docker pull\nPulled\n",
	}
	var cases [][]any
	for _, l := range logs {
		for _, st := range []string{"running", "failed", "success"} {
			cases = append(cases, []any{"update", st, l, 0})
		}
	}
	cases = append(cases, []any{"update_all", "running", "Pulling", 0}, []any{"update", "running", "", 50},
		[]any{"update", "running", "Rolling back", 90})
	var py []map[string]any
	pyref.Run(t, pyProgress, cases, &py)
	s := New()
	for i, c := range cases {
		j := &Job{Kind: c[0].(string), Status: c[1].(string), Log: c[2].(string), pct: c[3].(int)}
		got := s.progress(j)
		g := map[string]any{}
		for _, kv := range got {
			g[kv.Key] = kv.Val
		}
		gb, _ := json.Marshal(g)
		pb, _ := json.Marshal(py[i])
		if string(gb) != string(pb) {
			t.Errorf("case %v: go %s py %s", c, gb, pb)
		}
	}
}

func TestStoreLifecycle(t *testing.T) {
	s := New()
	clock := time.Unix(1_800_000_000, 500_000_000)
	s.Now = func() time.Time { return clock }
	release := make(chan struct{})
	j := s.Start("update", "web", "admin", func(_ context.Context, log func(string)) (jsonx.Ordered, error) {
		log("Backing up\n")
		log("x __SELF_UPDATE_RELOAD__\n")
		<-release
		log("$ docker compose pull\n")
		return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "message", Val: "done"}, {Key: "list", Val: []any{1}}}, nil
	})
	id, _ := j.Get("id")
	b, _ := json.Marshal(j)
	want := `{"id":"` + id.(string) + `","kind":"update","target":"web","user":"admin","status":"running","started":1800000000.5,"finished":0,"result":{},"progress":{"stage":"start","percent":4}}`
	if string(b) != want {
		t.Fatalf("start:\n got %s\nwant %s", b, want)
	}
	if s.Running("update", "web") == nil || s.Running("update", "x") != nil || s.Running("update_all", "") != nil {
		t.Fatal("running")
	}
	close(release)
	s.Wait()
	g := s.Get(id.(string), true)
	b, _ = json.Marshal(g)
	if !strings.Contains(string(b), `"status":"success"`) || !strings.Contains(string(b), `"result":{"ok":true,"message":"done"}`) ||
		!strings.Contains(string(b), `"progress":{"stage":"done","percent":100}`) || !strings.HasSuffix(string(b), `"log":"Backing up\n$ docker compose pull\n"}`) {
		t.Fatalf("done: %s", b)
	}
	// lỗi của runner -> failed + result.error + dòng [ERROR] trong log
	j2 := s.Start("update_all", "", "bob", func(context.Context, func(string)) (jsonx.Ordered, error) {
		return nil, errors.New(strings.Repeat("x", 400))
	})
	s.Wait()
	id2, _ := j2.Get("id")
	g2 := s.Get(id2.(string), true)
	if st, _ := g2.Get("status"); st != "failed" {
		t.Fatalf("failed: %v", g2)
	}
	r, _ := g2.Get("result")
	if e, _ := r.(jsonx.Ordered).Get("error"); len(e.(string)) != 300 {
		t.Fatal("error not cut to 300")
	}
	if _, ok := g2.Get("progress"); ok {
		t.Fatal("update_all has no progress")
	}
	// runner trả ok=false -> failed; panic -> failed
	s.Start("update", "a", "u", func(context.Context, func(string)) (jsonx.Ordered, error) {
		return jsonx.Ordered{{Key: "ok", Val: false}}, nil
	})
	s.Start("update", "b", "u", func(context.Context, func(string)) (jsonx.Ordered, error) { panic("boom") })
	s.Wait()
	for _, x := range s.Recent(20) {
		if st, _ := x.(jsonx.Ordered).Get("status"); st == "running" || st == "" {
			t.Fatalf("still running %v", x)
		}
	}
	// giữ tối đa 50 việc: việc cũ nhất đã xong bị bỏ
	for i := 0; i < 60; i++ {
		clock = clock.Add(time.Second)
		s.Start("update", "n", "u", func(context.Context, func(string)) (jsonx.Ordered, error) { return nil, nil })
		s.Wait()
	}
	if n := len(s.jobs); n != MaxJobs {
		t.Fatalf("kept %d jobs", n)
	}
	if s.Get(id.(string), false) != nil {
		t.Fatal("oldest job not dropped")
	}
	if l := s.Recent(20); len(l) != 20 {
		t.Fatalf("recent %d", len(l))
	}
	// log giữ 200 000 ký tự cuối (theo ký tự, không cắt giữa chữ có dấu)
	j3 := s.Start("x", "", "u", func(_ context.Context, log func(string)) (jsonx.Ordered, error) {
		log(strings.Repeat("ă", MaxLog+5))
		return nil, nil
	})
	s.Wait()
	id3, _ := j3.Get("id")
	lg, _ := s.Get(id3.(string), true).Get("log")
	if len([]rune(lg.(string))) != MaxLog {
		t.Fatal("log not cut by characters")
	}
}
