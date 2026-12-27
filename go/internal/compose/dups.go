// Package compose = compose_manager.py. Đợt 2 mới có phần đọc: file compose trùng khác nội dung.
package compose

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		if a, err := filepath.Abs(r); err == nil {
			return a
		}
	}
	a, _ := filepath.Abs(p)
	return a
}

// FindOtherComposeFiles = find_other_compose_files(): file compose KHÁC NỘI DUNG cho cùng app ở CasaOS / AppData. own: mọi file của app.
func FindOtherComposeFiles(composePath string, names []string, casaosDir, appdataDir string, own ...string) []string {
	current := resolve(composePath)
	mine := map[string]bool{current: true} // các file cùng tạo nên app (-f a.yml -f b.yml) khác nhau là đúng, không phải bản trùng
	for _, f := range own {
		mine[resolve(f)] = true
	}
	text, err := os.ReadFile(current)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var uniq []string
	for _, n := range names {
		if n != "" && nameRe.MatchString(n) && !seen[n] {
			seen[n] = true
			uniq = append(uniq, n)
		}
	}
	var found []string
	for _, base := range []string{casaosDir, appdataDir} {
		for _, n := range uniq {
			for _, f := range []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"} {
				p := filepath.Join(base, n, f)
				st, err := os.Stat(p)
				if err != nil || !st.Mode().IsRegular() || mine[resolve(p)] {
					continue
				}
				if b, err := os.ReadFile(p); err == nil && string(b) != string(text) {
					found = append(found, p)
				}
			}
		}
	}
	return found
}

// DupSkipKey = _dup_skip_key().
func DupSkipKey(container string) string { return "compose_dup_skip:" + container }

// DupFingerprint = _dup_fingerprint().
func DupFingerprint(composePath string, others []string) string {
	h := sha256.New()
	sorted := append([]string(nil), others...)
	sort.Strings(sorted)
	for _, p := range append([]string{composePath}, sorted...) {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write(b)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// DuplicateState = duplicate_compose_state(): (số file khác nội dung, đã bấm Skip cho đúng trạng thái này chưa).
func DuplicateState(container, composePath string, names []string, casaosDir, appdataDir string, getSetting func(k string) string, own ...string) (int, bool) {
	others := FindOtherComposeFiles(composePath, names, casaosDir, appdataDir, own...)
	if len(others) == 0 {
		return 0, false
	}
	return len(others), getSetting(DupSkipKey(container)) == DupFingerprint(composePath, others)
}
