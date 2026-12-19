// Package policy = update_policy.py: quy tắc tự cập nhật từng app (mức bản, đợi N ngày, ngày + giờ).
// Kết quả JSON (Policy, HoldReason) giữ đúng thứ tự khoá của bản Python.
package policy

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// Levels = LEVELS.
var Levels = []string{"all", "minor", "patch"}

// Policy = dict đã chuẩn hoá {level, min_age_days, days, time}.
type Policy struct {
	Level      string
	MinAgeDays int
	Days       []int
	Time       string
}

// Default = DEFAULT.
func Default() Policy { return Policy{Level: "all", Days: []int{}} }

// JSON theo thứ tự khoá của Python.
func (p Policy) JSON() jsonx.Ordered {
	days := make([]any, len(p.Days))
	for i, d := range p.Days {
		days[i] = d
	}
	return jsonx.Ordered{{Key: "level", Val: p.Level}, {Key: "min_age_days", Val: p.MinAgeDays}, {Key: "days", Val: days},
		{Key: "time", Val: p.Time}}
}

// IsDefault = is_default().
func (p Policy) IsDefault() bool {
	return p.Level == "all" && p.MinAgeDays == 0 && len(p.Days) == 0 && p.Time == ""
}

// Parse = parse(): chuỗi JSON (rỗng / hỏng → mặc định), lỗi giá trị → error (người gọi dùng Default()).
func Parse(raw string) (Policy, error) {
	var data map[string]any
	if raw != "" {
		var v any
		if json.Unmarshal([]byte(raw), &v) == nil {
			data, _ = v.(map[string]any) // FIX-10: JSON không phải object → mặc định (Python: lỗi 500 ở /api/apps)
		}
	}
	return Normalize(data)
}

// Of = _policy_of(): quy tắc của app, sai → mặc định.
func Of(raw string) Policy {
	p, err := Parse(raw)
	if err != nil {
		return Default()
	}
	return p
}

var timeRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

// pyIntOf = int(x) của Python cho giá trị JSON (bool → 0/1, số thực cắt phần lẻ, chuỗi số nguyên).
func pyIntOf(v any) (int, bool) {
	switch x := v.(type) {
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) {
			return 0, false
		}
		return int(x), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(strings.ReplaceAll(x, "_", "")))
		return n, err == nil
	}
	return 0, false
}

// Normalize = normalize(): chuẩn hoá + kiểm tra (câu lỗi như bản Python).
func Normalize(data map[string]any) (Policy, error) {
	out := Default()
	level := "all"
	if truthy(data["level"]) {
		level = pyStr(data["level"])
	}
	if level != "all" && level != "minor" && level != "patch" {
		return out, errors.New("level must be all, minor or patch")
	}
	out.Level = level
	age := 0
	if truthy(data["min_age_days"]) {
		n, ok := pyIntOf(data["min_age_days"])
		if !ok {
			return out, errors.New("min_age_days must be a number")
		}
		age = n
	}
	if age < 0 || age > 90 {
		return out, errors.New("min_age_days must be 0-90")
	}
	out.MinAgeDays = age
	set := map[int]bool{}
	if d, ok := data["days"].([]any); ok {
		for _, x := range d {
			n, ok := pyIntOf(x)
			if !ok {
				return out, errors.New("days must be 0 (Monday) to 6 (Sunday)")
			}
			set[n] = true
		}
	}
	days := []int{}
	for n := range set {
		if n < 0 || n > 6 {
			return out, errors.New("days must be 0 (Monday) to 6 (Sunday)")
		}
		days = append(days, n)
	}
	sort.Ints(days)
	if len(days) == 7 {
		days = []int{}
	}
	out.Days = days
	t := ""
	if truthy(data["time"]) {
		t = strings.TrimSpace(pyStr(data["time"]))
	}
	if t != "" && !timeRe.MatchString(t) {
		return out, errors.New("time must be HH:MM")
	}
	out.Time = t
	return out, nil
}

func pyStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1e16 {
			return strconv.FormatInt(int64(x), 10)
		}
		return jsonx.PyFloatRepr(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

var numRe = regexp.MustCompile(`(\d+)(?:\.(\d+))?(?:\.(\d+))?`)

// VersionParts = version_parts(): 'v1.2.3' → (1, 2, 3); không có số → ok = false.
func VersionParts(v string) ([3]int, bool) {
	m := numRe.FindStringSubmatch(strings.TrimLeft(v, "vV"))
	var out [3]int
	if m == nil {
		return out, false
	}
	for i := 0; i < 3; i++ {
		if m[i+1] != "" {
			n, err := strconv.Atoi(m[i+1])
			if err != nil { // số quá dài: Python vẫn so được; ở đây coi như rất lớn
				n = math.MaxInt
			}
			out[i] = n
		}
	}
	return out, true
}

// ChangeLevel = change_level(): same / patch / minor / major / unknown.
func ChangeLevel(current, newV string) string {
	if current != "" && newV != "" && current == newV {
		return "same"
	}
	a, ok1 := VersionParts(current)
	b, ok2 := VersionParts(newV)
	if !ok1 || !ok2 {
		return "unknown"
	}
	switch {
	case a == b:
		return "same"
	case a[0] != b[0]:
		return "major"
	case a[1] != b[1]:
		return "minor"
	}
	return "patch"
}

var isoLayouts = []string{"2006-01-02T15:04:05Z07:00", "2006-01-02T15:04:05.999999Z07:00", "2006-01-02T15:04:05",
	"2006-01-02T15:04:05.999999", "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05", "2006-01-02 15:04:05.999999", "2006-01-02"}

// ParseISO ≈ datetime.fromisoformat (không có múi giờ → UTC).
func ParseISO(s string) (time.Time, bool) {
	s = strings.Replace(s, "Z", "+00:00", 1)
	for _, l := range isoLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// HoldReason = hold_reason(): nil = được tự cập nhật; ngược lại {code, …}.
func HoldReason(p Policy, current, newV, firstSeen string, now time.Time) jsonx.Ordered {
	if p.Level != "all" {
		ch := ChangeLevel(current, newV)
		if ch == "unknown" {
			return jsonx.Ordered{{Key: "code", Val: "unknown_version"}, {Key: "from", Val: current}, {Key: "to", Val: newV}}
		}
		if ch == "major" || (ch == "minor" && p.Level == "patch") {
			return jsonx.Ordered{{Key: "code", Val: "level"}, {Key: "change", Val: ch}, {Key: "from", Val: current},
				{Key: "to", Val: newV}, {Key: "level", Val: p.Level}}
		}
	}
	if wait := p.MinAgeDays; wait != 0 {
		age, known := 0.0, true
		if firstSeen != "" {
			if ts, ok := ParseISO(firstSeen); ok {
				age = now.Sub(ts).Seconds() / 86400
			} else {
				known = false
			}
		}
		if !known || age < float64(wait) {
			left := int(float64(wait) - age + 0.999)
			if left < 1 {
				left = 1
			}
			return jsonx.Ordered{{Key: "code", Val: "wait"}, {Key: "days_left", Val: left}, {Key: "wait", Val: wait}}
		}
	}
	return nil
}

// DueToday = due_today(): tới giờ tự cập nhật của app hôm nay (giờ máy chủ) và hôm nay chưa chạy.
func DueToday(p Policy, globalTime, lastAuto string, nowLocal time.Time) bool {
	if len(p.Days) > 0 {
		wd := (int(nowLocal.Weekday()) + 6) % 7 // Python weekday(): thứ Hai = 0
		found := false
		for _, d := range p.Days {
			found = found || d == wd
		}
		if !found {
			return false
		}
	}
	t := p.Time
	if t == "" {
		t = globalTime
	}
	if t == "" {
		t = "03:30"
	}
	hh, mm := 3, 30
	if a, b, ok := strings.Cut(t, ":"); ok {
		h, e1 := strconv.Atoi(strings.TrimSpace(a))
		m, e2 := strconv.Atoi(strings.TrimSpace(b))
		if e1 == nil && e2 == nil {
			hh, mm = h, m
		}
	}
	if nowLocal.Hour() < hh || (nowLocal.Hour() == hh && nowLocal.Minute() < mm) {
		return false
	}
	return lastAuto != nowLocal.Format("2006-01-02")
}
