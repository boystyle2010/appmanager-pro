package i18n

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// TestLanguagesMatchPython so languages() với app/core/i18n.py (cần AMP_PY = python có thư viện của bản Python).
func TestLanguagesMatchPython(t *testing.T) {
	_, f, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(f), "..", "..", ".."))
	s := New(filepath.Join(root, "app", "static", "i18n"))
	langs := s.Languages()
	if len(langs) < 2 || langs[0].Code != "en" || langs[1].Code != "vi" {
		t.Fatalf("languages %v", langs)
	}
	py := os.Getenv("AMP_PY")
	if py == "" {
		t.Skip("AMP_PY not set")
	}
	cmd := exec.Command(py, "-c", "import json; from app.core import i18n; print(json.dumps(i18n.languages(), sort_keys=True))")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	got, _ := jsonx.Dumps(s.LanguagesValue(), jsonx.Options{EnsureASCII: true, SortKeys: true, ItemSep: ", ", KeySep: ": "})
	if got+"\n" != string(out) {
		t.Errorf("go  %s\npy  %s", got, out)
	}
}

func TestBrokenAndPartialFiles(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "en.json"), []byte(`{"ui":{"a":"A","b":"B","c":"C"},"login":{"d":"D"},"notify":{}}`), 0o644)
	os.WriteFile(filepath.Join(dir, "fr.json"), []byte(`{"_meta":{"name":"Français","machine_draft":true},"ui":{"a":"x","zz":"y"},"notify":{"k":"v"}}`), 0o644)
	os.WriteFile(filepath.Join(dir, "de.json"), []byte(`{broken`), 0o644)
	os.WriteFile(filepath.Join(dir, "ja.json"), []byte(`{"_meta":{}}`), 0o644)
	os.WriteFile(filepath.Join(dir, "Bad_Code.json"), []byte(`{"_meta":{"name":"x"}}`), 0o644)
	s := New(dir)
	ls := s.Languages()
	if len(ls) != 3 || ls[2].Code != "fr" || ls[2].Coverage != 25 || !ls[2].Draft || ls[2].English != "fr" || ls[2].Locale != "fr" {
		t.Fatalf("%+v", ls)
	}
	if s.NotifyText("fr", "k") != "v" || s.NotifyText("de", "k") != "" || s.NotifyText("../x", "k") != "" {
		t.Fatal("notify text")
	}
}
