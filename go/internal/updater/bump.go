package updater

import (
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/boystyle2010/appmanager-pro/go/internal/compose"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
	"github.com/boystyle2010/appmanager-pro/go/internal/yamlx"
	"go.yaml.in/yaml/v4"
)

// bumpResult = _bump_compose_image_tag: đã đổi, image mới, đường dẫn .bak, câu lỗi.
type bumpResult struct {
	changed bool
	newImg  string
	bak     string
	err     string
}

// bumpComposeTag = _bump_compose_image_tag. Khác ruamel (dump cả file): chỉ thay giá trị image
// trên đúng dòng (compose.SetServiceImage) — xem PLAN C-yaml-01. Câu lỗi và .bak giống Python.
func bumpComposeTag(path, service, container, oldImage, newTag string) bumpResult {
	original, err := pyx.ReadText(path)
	if err != nil {
		return bumpResult{err: err.Error()}
	}
	key, cur, locErr := locateServiceImage(original, service, container, oldImage)
	if locErr != "" {
		return bumpResult{err: locErr}
	}
	if strings.Contains(cur, "$") {
		return bumpResult{newImg: cur, err: "Image tag uses an env variable; please edit compose manually."}
	}
	base := strings.SplitN(cur, "@sha256:", 2)[0]
	lastSlash := strings.LastIndex(base, "/")
	lastColon := strings.LastIndex(base, ":")
	repo := base
	if lastColon > lastSlash {
		repo = base[:lastColon]
	}
	newImg := repo + ":" + newTag
	if newImg == cur {
		return bumpResult{newImg: cur}
	}
	edited, ok := compose.SetServiceImage(original, key, newImg)
	if !ok {
		return bumpResult{err: "Could not locate service image in docker-compose.yml"}
	}
	bak := path + ".bak"
	if err := pyx.WriteOver(bak, original); err != nil {
		return bumpResult{err: err.Error()}
	}
	if err := pyx.WriteText(path, edited); err != nil {
		return bumpResult{err: err.Error()}
	}
	return bumpResult{changed: true, newImg: newImg, bak: bak}
}

func locateServiceImage(text, service, container, oldImage string) (key, cur, errMsg string) {
	const missing = "Could not locate service image in docker-compose.yml"
	var doc yaml.Node
	if yamlx.Unmarshal([]byte(text), &doc) != nil || len(doc.Content) == 0 {
		return "", "", missing
	}
	root := doc.Content[0]
	services := child(root, "services")
	if services == nil || services.Kind != yaml.MappingNode {
		return "", "", missing
	}
	var svc *yaml.Node
	if service != "" {
		if n, k := mappingGet(services, service); n != nil {
			svc, key = n, k
		}
	}
	if svc == nil {
		for i := 0; i+1 < len(services.Content); i += 2 {
			k, v := services.Content[i], services.Content[i+1]
			if v.Kind != yaml.MappingNode {
				continue
			}
			cn := scalar(child(v, "container_name"))
			im := scalar(child(v, "image"))
			if cn == container || im == oldImage {
				svc, key = v, k.Value
				break
			}
		}
	}
	img := child(svc, "image")
	if svc == nil || svc.Kind != yaml.MappingNode || img == nil {
		return "", "", missing
	}
	return key, strings.TrimSpace(scalar(img)), ""
}

func child(n *yaml.Node, want string) *yaml.Node {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.AliasNode {
		return child(n.Alias, want)
	}
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		return child(n.Content[0], want)
	}
	v, _ := mappingGet(n, want)
	return v
}

func mappingGet(n *yaml.Node, want string) (*yaml.Node, string) {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil, ""
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i]
		if k.Kind == yaml.ScalarNode && k.Value == want {
			return n.Content[i+1], k.Value
		}
	}
	return nil, ""
}

func scalar(n *yaml.Node) string {
	if n == nil {
		return ""
	}
	if n.Kind == yaml.AliasNode {
		return scalar(n.Alias)
	}
	if n.Kind == yaml.ScalarNode {
		return n.Value
	}
	return ""
}

// saveComposeBackup = compose_manager._create_backup: bản compose trước khi đổi tag, giữ 20 file.
func saveComposeBackup(dataDir, container, content string, now time.Time) error {
	safe := safeName(container)
	dir := filepath.Join(dataDir, "backups", safe)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	name := "compose_" + now.UTC().Format("20060102_150405") + ".yml"
	if err := pyx.WriteText(filepath.Join(dir, name), content); err != nil {
		return err
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	type f struct {
		name string
		mod  time.Time
	}
	var ys []f
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yml") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		ys = append(ys, f{e.Name(), info.ModTime()})
	}
	// mới trước, giống sorted(..., key=mtime, reverse=True)[20:]
	for i := 0; i < len(ys); i++ {
		for j := i + 1; j < len(ys); j++ {
			if ys[j].mod.After(ys[i].mod) {
				ys[i], ys[j] = ys[j], ys[i]
			}
		}
	}
	if len(ys) > 20 {
		for _, old := range ys[20:] {
			_ = os.Remove(filepath.Join(dir, old.name))
		}
	}
	return nil
}

func safeName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}
