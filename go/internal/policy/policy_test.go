package policy

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

func TestMatchesPython(t *testing.T) {
	type tc struct {
		Raw      string `json:"raw"`
		Cur      string `json:"cur"`
		New      string `json:"new"`
		First    string `json:"first"`
		GlobalT  string `json:"global"`
		LastAuto string `json:"last"`
	}
	raws := []string{"", "{}", `{"level":"minor"}`, `{"level":"patch","min_age_days":3}`, `{"level":"x"}`, `{"min_age_days":91}`,
		`{"min_age_days":"5"}`, `{"min_age_days":"a"}`, `{"min_age_days":2.7}`, `{"min_age_days":true}`, `{"days":[6,0,0,3]}`,
		`{"days":[0,1,2,3,4,5,6]}`, `{"days":[7]}`, `{"days":["2"]}`, `{"time":" 07:05 "}`, `{"time":"24:00"}`, `{"time":"7:05"}`,
		`{"level":"","time":"","days":[]}`, `{"level":"patch","min_age_days":1,"days":[2],"time":"23:59"}`, "not json"}
	vers := [][2]string{{"1.2.3", "1.2.4"}, {"1.2.3", "1.3.0"}, {"1.2.3", "2.0.0"}, {"v1.2", "1.2.0"}, {"latest", "1.0"}, {"1.27-alpine", "1.28-alpine"},
		{"2024.10.1", "2024.11.1"}, {"", ""}, {"abc", "abc"}, {"1.2.3-ls45", "1.2.3-ls46"}, {"V3", "v4"}}
	firsts := []string{"", "2026-12-19T08:00:00+00:00", "2026-12-10T08:00:00Z", "2026-12-18 08:00:00", "bogus"}
	var cases []tc
	for _, r := range raws {
		for i, v := range vers {
			cases = append(cases, tc{Raw: r, Cur: v[0], New: v[1], First: firsts[i%len(firsts)], GlobalT: []string{"", "05:00", "x"}[i%3],
				LastAuto: []string{"", "2026-12-19"}[i%2]})
		}
	}
	var want []map[string]any
	pyref.Run(t, `from datetime import datetime, timezone
from app.core import update_policy as up
now = datetime(2026, 12, 19, 10, 30, tzinfo=timezone.utc)
local = datetime(2026, 12, 19, 10, 30)
out = []
for c in json.load(sys.stdin):
    try:
        p = up.parse(c["raw"]); err = ""
    except Exception as e:
        p, err = dict(up.DEFAULT), str(e)
    out.append({"p": p, "err": err, "ch": up.change_level(c["cur"], c["new"]),
                "hold": up.hold_reason(p, c["cur"], c["new"], c["first"], now),
                "due": up.due_today(p, c["global"], c["last"], local)})
print(json.dumps(out))`, cases, &want)
	now := time.Date(2026, 12, 19, 10, 30, 0, 0, time.UTC)
	local := time.Date(2026, 12, 19, 10, 30, 0, 0, time.Local)
	for i, c := range cases {
		p, err := Parse(c.Raw)
		gotErr := ""
		if err != nil {
			gotErr, p = err.Error(), Default()
		}
		w := want[i]
		if gotErr != w["err"] {
			t.Errorf("%q: err %q, python %q", c.Raw, gotErr, w["err"])
		}
		if b, _ := json.Marshal(p.JSON()); !jsonEq(b, w["p"]) {
			t.Errorf("%q: policy %s, python %v", c.Raw, b, w["p"])
		}
		if ch := ChangeLevel(c.Cur, c.New); ch != w["ch"] {
			t.Errorf("change_level(%q,%q) = %s, python %v", c.Cur, c.New, ch, w["ch"])
		}
		h := HoldReason(p, c.Cur, c.New, c.First, now)
		var hv any
		if h != nil {
			hv = h
		}
		if b, _ := json.Marshal(hv); !jsonEq(b, w["hold"]) {
			t.Errorf("hold(%q,%q,%q,%q) = %s, python %v", c.Raw, c.Cur, c.New, c.First, b, w["hold"])
		}
		if d := DueToday(p, c.GlobalT, c.LastAuto, local); d != w["due"] {
			t.Errorf("due(%q,%q,%q) = %v, python %v", c.Raw, c.GlobalT, c.LastAuto, d, w["due"])
		}
	}
}

func jsonEq(b []byte, v any) bool {
	var x any
	json.Unmarshal(b, &x)
	b1, _ := json.Marshal(x)
	b2, _ := json.Marshal(v)
	return string(b1) == string(b2)
}
