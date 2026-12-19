package pyx

import (
	"reflect"
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/pyref"
)

func TestCloseMatchesMatchPython(t *testing.T) {
	poss := []string{"image", "build", "restart", "ports", "volumes", "environment", "healthcheck", "container_name", "command",
		"networks", "labels", "depends_on", "privileged", "platform", "pull_policy", "logging", "deploy", "always", "no",
		"on-failure", "unless-stopped", "tcp", "udp", "sctp", "aaaa", "aaab", "baaa", "ab", "ba", "ü", "üb"}
	words := []string{"imag", "imgae", "biuld", "restat", "port", "volume", "enviroment", "helthcheck", "conatiner_name",
		"nope", "alway", "unless-stoped", "tpc", "udp ", "", "x", "aaaa", "aaac", "abab", "ba", "u", "üc",
		strings.Repeat("ab", 150) + "image", strings.Repeat("e", 210) + "restart",
		// 20…199 ký tự có ký tự lặp nhiều: autojunk chỉ áp dụng từ 200 → không được bỏ ký tự "phổ biến" ở đây.
		strings.Repeat("aab", 10) + "image", strings.Repeat("environment", 8), strings.Repeat("xy", 60) + "ports"}
	poss = append(poss, strings.Repeat("aab", 9)+"imag", strings.Repeat("environmen", 8), strings.Repeat("yx", 61)+"port",
		strings.Repeat("ab", 20))
	cutoffs := []float64{0.6, 0.75, 0.0, 1.0}
	var py [][][]string
	pyref.Run(t, `
import difflib
inp = json.load(sys.stdin)
print(json.dumps([[difflib.get_close_matches(w, inp["poss"], n=3, cutoff=c) for c in inp["cut"]] for w in inp["words"]]))
`, map[string]any{"poss": poss, "words": words, "cut": cutoffs}, &py)
	for i, w := range words {
		for j, c := range cutoffs {
			g := GetCloseMatches(w, poss, 3, c)
			if g == nil {
				g = []string{}
			}
			if !reflect.DeepEqual(g, py[i][j]) {
				t.Errorf("%q cutoff %v: go %v py %v", w, c, g, py[i][j])
			}
		}
	}
}
