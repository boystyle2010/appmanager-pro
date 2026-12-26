package tokens

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func runPy(t *testing.T, code string, in any) []any {
	t.Helper()
	py := os.Getenv("AMP_PY")
	if py == "" {
		t.Skip("AMP_PY not set")
	}
	_, f, _, _ := runtime.Caller(0)
	cmd := exec.Command(py, "-c", "import sys, json\n"+code)
	cmd.Dir = filepath.Clean(filepath.Join(filepath.Dir(f), "..", "..", ".."))
	b, _ := json.Marshal(in)
	cmd.Stdin = strings.NewReader(string(b))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python: %v", err)
	}
	var res []any
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestParseIPsMatchesPython(t *testing.T) {
	cases := []string{"", "  ", "10.0.0.5", "192.168.1.7/24", "192.168.1.0/24, 10.0.0.5; 10.0.0.5", "10.0.0.0/255.255.0.0",
		"10.0.0.0/0.0.0.255", "10.0.0.0/255.0.255.0", "1.2.3.4/33", "1.2.3.4/024", "1.2.3.4/-1", "1.2.3.4/+8", "01.2.3.4",
		"::1", "2001:DB8::1/32", "::ffff:1.2.3.4", "fe80::1/64", "1:0:2:3:4:5:6:7", "1:0:0:2:0:0:0:3", "2001:db8::/129",
		"abc", "1.2.3", "1.2.3.4/", "1.2.3.4/8/9", "fe80::1%eth0", "0.0.0.0/0", "::/0", "::ffff:0:0/96",
		strings.Repeat("10.0.0.1,10.0.0.2,10.0.0.3,10.0.0.4,10.0.0.5,", 5)}
	for i := 0; i < 21; i++ {
		cases = append(cases, strings.Repeat("x", 0))
	}
	var many []string
	for i := 0; i < 21; i++ {
		many = append(many, "10.1."+strings.Repeat("1", 1)+"."+string(rune('0'+i%10))+string(rune('0'+i/10)))
	}
	cases = append(cases, strings.Join(many, " "))
	want := runPy(t, `from app.core.api_tokens import parse_ips
out = []
for s in json.load(sys.stdin):
    try: out.append({"ok": parse_ips(s)})
    except ValueError as e: out.append({"err": str(e)})
print(json.dumps(out))`, cases)
	for i, c := range cases {
		got, err := ParseIPs(c)
		w := want[i].(map[string]any)
		if e, bad := w["err"]; bad {
			if err == nil || err.Error() != e {
				t.Errorf("ParseIPs(%q) = %v, %v; python error %q", c, got, err, e)
			}
			continue
		}
		var exp []string
		for _, x := range w["ok"].([]any) {
			exp = append(exp, x.(string))
		}
		if err != nil || strings.Join(got, "|") != strings.Join(exp, "|") {
			t.Errorf("ParseIPs(%q) = %v, %v; python %v", c, got, err, exp)
		}
	}
}

func TestScopesMatchPython(t *testing.T) {
	paths := []string{"/api/auth/me", "/api/authx", "/api/tokens", "/api/tokens/delete", "/api/system/registry-logins", "/api/servers",
		"/api/servers/1/check", "/api/users", "/api/sso/test", "/api/config/export", "/api/homeos-link", "/api/apps", "/api/apps/x/update",
		"/api/apps/x/check", "/api/apps/x/start", "/api/apps/x/kill", "/api/apps/x/y/update", "/api/update-all", "/api/updates/check",
		"/api/backups/restore", "/api/vulns/scan", "/api/vulns/accept", "/api/vulns/install", "/api/settings", "/api/health", "/openapi.json",
		"/api/notify", "/api/notify/webpush", "/api/notify/test", "/api/notifyx", "/api/audit", "/api/audit/x", "/api/auditx"}
	type c struct{ S, M, P string }
	var cases []c
	for _, s := range []string{"read", "update", "full", "bogus"} {
		for _, m := range []string{"GET", "HEAD", "POST", "PUT", "DELETE", "get"} {
			for _, p := range paths {
				cases = append(cases, c{s, m, p})
			}
		}
	}
	want := runPy(t, `from app.core.api_tokens import scope_allows, min_scope
print(json.dumps([[scope_allows(x["S"], x["M"], x["P"]), min_scope(x["M"], x["P"])] for x in json.load(sys.stdin)]))`, cases)
	for i, x := range cases {
		w := want[i].([]any)
		if got := ScopeAllows(x.S, x.M, x.P); got != w[0].(bool) {
			t.Errorf("ScopeAllows(%v) = %v, python %v", x, got, w[0])
		}
		if got := MinScope(x.M, x.P); got != w[1].(string) {
			t.Errorf("MinScope(%v) = %q, python %q", x, got, w[1])
		}
	}
}
