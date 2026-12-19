package monitor

import (
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

// So format_bytes (2 bản: Task Manager / Bộ nhớ & SSD) và round(x, 1) với Python thật.
func TestFormatMatchesPython(t *testing.T) {
	ints := []int64{-5, 0, 1, 1023, 1024, 1536, 1048575, 1048576, 1572864, 10485759, 1073741823, 1099511627776, 1125899906842624,
		123456789, 999999999999, 5 * 1024 * 1024 * 1024 * 1024 * 1024}
	floats := []float64{0.05, 0.15, 0.25, 0.35, 1.45, 2.675, 99.95, 12.349999, 0.04999, 1e-9, 1234.5678, 0.1 + 0.2, 33.333333}
	var want struct {
		Mon   []string  `json:"mon"`
		Prune []string  `json:"prune"`
		Round []float64 `json:"round"`
		Repr  []string  `json:"repr"`
	}
	pyref.Run(t, `from app.core import system_monitor as m, system_prune as p
d = json.load(sys.stdin)
r = [round(x, 1) for x in d["f"]]
print(json.dumps({"mon": [m.format_bytes(x) for x in d["i"]], "prune": [p.format_bytes(x) for x in d["i"]], "round": r, "repr": [repr(x) for x in r]}))`,
		map[string]any{"i": ints, "f": floats}, &want)
	for i, n := range ints {
		if got := FormatBytes(float64(n)); got != want.Mon[i] {
			t.Errorf("monitor format_bytes(%d): go %q py %q", n, got, want.Mon[i])
		}
		if got := FormatBytes2(n); got != want.Prune[i] {
			t.Errorf("prune format_bytes(%d): go %q py %q", n, got, want.Prune[i])
		}
	}
	for i, f := range floats {
		if got := PyRound(f, 1); jsonx.PyFloatRepr(float64(got)) != want.Repr[i] {
			t.Errorf("round(%v, 1): go %s py %s", f, jsonx.PyFloatRepr(float64(got)), want.Repr[i])
		}
	}
}
