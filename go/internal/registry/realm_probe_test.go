package registry

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
)

func TestRealmSSRFProbe(t *testing.T) {
	var leaked string
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer from-internal" {
			leaked = r.Header.Get("Authorization")
			w.WriteHeader(200)
			io.WriteString(w, `{}`)
			return
		}
		w.Header().Set("Www-Authenticate", `Bearer realm="http://169.254.169.254/latest/meta-data/",service="svc",scope="repository:a:pull"`)
		w.WriteHeader(401)
	}))
	defer registry.Close()

	dir := t.TempDir()
	d, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Init(false); err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	n := netx.New(d, dir)
	c := n.Client(netx.Options{Timeout: 5 * time.Second, FollowRedirect: true})
	s := newSession(c, "evil.example", "repo")
	_, err = s.request(context.Background(), registry.URL+"/v2/repo/manifests/latest", "*/*", "GET")
	if err == nil {
		t.Fatal("realm pointing at link-local metadata was fetched")
	}
	if leaked != "" {
		t.Fatalf("token forwarded after a refused realm: %q", leaked)
	}
}
