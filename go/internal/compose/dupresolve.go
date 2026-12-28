package compose

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
	"github.com/boystyle2010/appmanager-pro/go/internal/snapshot"
	"go.yaml.in/yaml/v4"
)

// VisibleDuplicates = visible_duplicate_files().
func VisibleDuplicates(container, composePath string, names []string, casa, appdata string, get func(string) string, own ...string) []string {
	others := FindOtherComposeFiles(composePath, names, casa, appdata, own...)
	if others == nil {
		others = []string{}
	}
	if len(others) > 0 && get != nil && get(DupSkipKey(container)) == DupFingerprint(composePath, others) {
		return []string{}
	}
	return others
}

// DupInput = resolve_duplicate_compose() không cần HTTP.
type DupInput struct {
	Name, Action, Project, ComposePath string
	Own                                []string // mọi file compose của app khi nó chạy từ nhiều file
	Found                              bool
	Status, Health                     string
	Restarting                         bool
	ProbeErr                           error
	Attrs                              docker.Obj
	CasaDir, AppDataDir, DataDir       string
	Get                                func(string) string
	Set                                func(string, string)
	Validate                           func(yaml, dir string) (bool, string)
	GetGood                            func(name, path string) (string, bool)
	SaveGood                           func(name, path, text string)
	Backup                             func(name, content string) error
}

// ResolveDuplicates = resolve_duplicate_compose().
func ResolveDuplicates(in DupInput) jsonx.Ordered {
	if !in.Found {
		return dupErr("Container not found")
	}
	path := in.ComposePath
	if path == "" || !isFile(path) {
		return dupErr("No docker-compose.yml found")
	}
	names := []string{in.Project, in.Name, filepath.Base(filepath.Dir(path))}
	others := FindOtherComposeFiles(path, names, in.CasaDir, in.AppDataDir, in.Own...)
	if len(others) == 0 {
		return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "message", Val: "No other compose file differs from the running one."}}
	}
	if in.Action == "skip" {
		if in.Set != nil {
			in.Set(DupSkipKey(in.Name), DupFingerprint(path, others))
		}
		return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "message", Val: "Warning hidden until one of these files changes."}}
	}
	if in.Action != "merge" {
		return dupErr("Unknown action")
	}
	if in.ProbeErr != nil {
		return dupErr("Cannot inspect the container: " + in.ProbeErr.Error())
	}
	if in.Status != "running" || in.Restarting || in.Health == "unhealthy" {
		extra := ""
		if in.Health == "unhealthy" {
			extra = ", unhealthy"
		}
		return dupErr(fmt.Sprintf("The container is not running correctly (status: %s%s). Merge is only allowed from a working configuration.", in.Status, extra))
	}
	activeB, err := os.ReadFile(path)
	if err != nil {
		return dupErr(err.Error())
	}
	active := string(activeB)
	if snapshot.ChangedSinceCreated(path, in.Attrs) {
		good, ok := "", false
		if in.GetGood != nil {
			good, ok = in.GetGood(in.Name, path)
		}
		if !ok || good != active {
			return dupErr("docker-compose.yml was edited after the container was created and has not been applied yet. Apply it (Save & Apply) or revert it first, then merge.")
		}
	}
	merged := active
	for _, other := range others {
		b, err := os.ReadFile(other)
		if err != nil {
			return dupErr(err.Error())
		}
		merged = mergeComposeText(merged, string(b))
	}
	if in.Validate != nil {
		if ok, msg := in.Validate(merged, filepath.Dir(path)); !ok {
			return dupErr("Merged file is not valid: " + msg)
		}
	}
	var written []any
	for _, p := range append([]string{path}, others...) {
		cur, err := os.ReadFile(p)
		if err != nil {
			return dupErr(err.Error())
		}
		if string(cur) == merged {
			continue
		}
		if err := pyx.WriteOver(p+".bak", string(cur)); err != nil {
			return dupErr(err.Error())
		}
		if p == path && in.Backup != nil {
			if err := in.Backup(in.Name, string(cur)); err != nil {
				return dupErr(noBackup(err))
			}
		}
		if err := pyx.WriteText(p, merged); err != nil {
			return dupErr(err.Error())
		}
		written = append(written, p)
	}
	if written == nil {
		written = []any{}
	}
	if in.SaveGood != nil {
		in.SaveGood(in.Name, path, merged)
	}
	if in.Set != nil {
		in.Set(DupSkipKey(in.Name), "")
	}
	return jsonx.Ordered{
		{Key: "ok", Val: true},
		{Key: "message", Val: fmt.Sprintf("Merged into %d file(s); previous versions saved as .bak.", len(written))},
		{Key: "written", Val: written},
	}
}

func dupErr(msg string) jsonx.Ordered {
	return jsonx.Ordered{{Key: "ok", Val: false}, {Key: "error", Val: msg}}
}

// mergeComposeText = _merge_compose_text(): giữ file đang chạy, chỉ lấy thêm khối x-* còn thiếu.
func mergeComposeText(activeText, otherText string) string {
	_, active, err := loadDoc(activeText)
	if err != nil {
		return activeText
	}
	_, other, err := loadDoc(otherText)
	if err != nil {
		return activeText
	}
	copyX(active, other)
	aSvcs, oSvcs := yMap(active, "services"), yMap(other, "services")
	if aSvcs != nil && oSvcs != nil {
		for i := 0; i+1 < len(oSvcs.Content); i += 2 {
			name := oSvcs.Content[i].Value
			oSvc := oSvcs.Content[i+1]
			aSvc := yMap(aSvcs, name)
			if aSvc != nil && oSvc.Kind == yaml.MappingNode {
				copyX(aSvc, oSvc)
			}
		}
	}
	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{active}}
	out, err := dumpDoc(doc)
	if err != nil {
		return activeText
	}
	return out
}

func copyX(dst, src *yaml.Node) {
	if dst == nil || src == nil || src.Kind != yaml.MappingNode || dst.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(src.Content); i += 2 {
		k := src.Content[i].Value
		if stringsHasX(k) && yGet(dst, k) == nil {
			ySet(dst, k, src.Content[i+1])
		}
	}
}

func stringsHasX(k string) bool {
	return len(k) >= 2 && k[0] == 'x' && k[1] == '-'
}
