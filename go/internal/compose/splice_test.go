package compose

import (
	"strings"
	"testing"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

const keepFile = "" +
	"# keep\n" +
	"\n" +
	"services:\n" +
	"  web:\n" +
	"    image: \"nginx:1\"\n" +
	"    ports:\n" +
	"      - \"8080:80\"\n" +
	"    environment:\n" +
	"      - API_TOKEN=true\n" +
	"      - DEBUG\n" +
	"      - PLAIN=true\n" +
	"    volumes:\n" +
	"      - /data:/data:ro,Z\n" +
	"      - ./cache:/cache:cached\n" +
	"    command: |\n" +
	"      echo ${KEEP}\n" +
	"\n" +
	"x-casaos:\n" +
	"  icon: a.png\n" +
	"  title:\n" +
	"    en_us: Web\n" +
	"# tail\n"

func TestMergeRoundTripKeepsBytes(t *testing.T) {
	ui, err := ParseYAMLToUI(keepFile, "")
	if err != nil {
		t.Fatal(err)
	}
	envs, _ := uiField(mustGet(ui, "service"), "environment")
	list := envs.([]any)
	if truthField(list[0], "is_bool") || !truthField(list[0], "is_secret") {
		t.Fatalf("API_TOKEN=true must stay a secret, not a checkbox: %#v", list[0])
	}
	if !truthField(list[1], "from_host") {
		t.Fatalf("DEBUG without = must be from_host: %#v", list[1])
	}
	if !truthField(list[2], "is_bool") {
		t.Fatalf("PLAIN=true should be a bool: %#v", list[2])
	}
	vols, _ := uiField(mustGet(ui, "service"), "volumes")
	vlist := vols.([]any)
	if strField(vlist[0], "flags") != "Z" || !truthField(vlist[0], "read_only") {
		t.Fatalf("flags: %#v", vlist[0])
	}
	if strField(vlist[1], "flags") != "cached" {
		t.Fatalf("cached: %#v", vlist[1])
	}
	got, err := MergeUIIntoYAML(keepFile, ui)
	if err != nil {
		t.Fatal(err)
	}
	if got != keepFile {
		t.Fatalf("round trip\n got:\n%s\nwant:\n%s", got, keepFile)
	}
}

func TestMergeChangesOnlyTheImageLine(t *testing.T) {
	ui, err := ParseYAMLToUI(keepFile, "web")
	if err != nil {
		t.Fatal(err)
	}
	svc := mustGet(ui, "service").(jsonx.Ordered)
	svc = svc.Set("image", "nginx:2")
	ui = ui.Set("service", svc)
	got, err := MergeUIIntoYAML(keepFile, ui)
	if err != nil {
		t.Fatal(err)
	}
	if got == keepFile {
		t.Fatal("image was not changed")
	}
	n := changedLines(keepFile, got)
	if n != 1 {
		t.Fatalf("changed %d lines, want 1\n%s", n, got)
	}
	if !strings.Contains(got, "image: \"nginx:2\"") || !strings.Contains(got, "# keep") || !strings.Contains(got, "# tail") {
		t.Fatalf("%s", got)
	}
	if !strings.Contains(got, "/data:/data:ro,Z") || !strings.Contains(got, "\n      - DEBUG\n") || !strings.Contains(got, "en_us: Web") {
		t.Fatalf("untouched data lost\n%s", got)
	}
	if strings.Contains(got, "en_US") || strings.Contains(got, "scheme:") || strings.Contains(got, "restart:") {
		t.Fatalf("defaults were written\n%s", got)
	}
}

func TestMergeTitleUpdatesExistingLanguageKey(t *testing.T) {
	ui, err := ParseYAMLToUI(keepFile, "web")
	if err != nil {
		t.Fatal(err)
	}
	casa := mustGet(ui, "casaos").(jsonx.Ordered)
	casa = casa.Set("title", "Changed")
	ui = ui.Set("casaos", casa)
	got, err := MergeUIIntoYAML(keepFile, ui)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "en_US") || !strings.Contains(got, "en_us: Changed") {
		t.Fatalf("%s", got)
	}
	if !strings.Contains(got, "image: \"nginx:1\"") {
		t.Fatalf("image line changed\n%s", got)
	}
}

func TestEditComposeTextKeepsTheRest(t *testing.T) {
	got, logs, err := EditComposeText(keepFile, "web", "web", nil, []string{"/extra"}, [][2]string{{"PLAIN", "false"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "==> Added volume /extra:/extra") || !strings.Contains(strings.Join(logs, "\n"), "==> Set environment PLAIN=false") {
		t.Fatal(logs)
	}
	if !strings.Contains(got, "/extra:/extra") || !strings.Contains(got, "PLAIN=false") {
		t.Fatalf("%s", got)
	}
	if !strings.Contains(got, "# keep") || !strings.Contains(got, "# tail") || !strings.Contains(got, "image: \"nginx:1\"") || !strings.Contains(got, "/data:/data:ro,Z") || !strings.Contains(got, "\n      - DEBUG\n") {
		t.Fatalf("rewrote too much\n%s", got)
	}
}

func changedLines(a, b string) int {
	al, bl := splitKeep(a), splitKeep(b)
	n := len(al)
	if len(bl) > n {
		n = len(bl)
	}
	d := 0
	for i := 0; i < n; i++ {
		var x, y string
		if i < len(al) {
			x = al[i]
		}
		if i < len(bl) {
			y = bl[i]
		}
		if x != y {
			d++
		}
	}
	return d
}

func mustGet(o jsonx.Ordered, k string) any {
	v, ok := o.Get(k)
	if !ok {
		panic(k)
	}
	return v
}
