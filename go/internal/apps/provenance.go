package apps

import (
	"os"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/boystyle2010/appmanager-pro/go/internal/yamlx"
)

// FIX-42: nhãn com.docker.compose.* không chứng minh được container thuộc file compose đó — nhãn cũng có thể nằm sẵn
// trong image, nên một image lạ chạy bằng docker run chỉ được sang file của app khác. File chỉ được nhận khi nó thật
// sự khai báo service này VÀ (image khớp, hoặc chính Docker Compose đã gắn nhãn cho container).

const lblHash = "com.docker.compose.config-hash"

// composeInfo = phần của file compose cần để đối chiếu.
type composeInfo struct {
	readable bool              // đọc được và là YAML hợp lệ
	include  bool              // có include: → service có thể nằm ở file khác
	images   map[string]string // service → image ("" = không ghi, vd build)
}

type composeStamp struct {
	mtime time.Time
	size  int64
}

type composeCache struct {
	mu sync.Mutex
	m  map[string]struct {
		st   composeStamp
		info composeInfo
	}
}

func (c *composeCache) get(path string) composeInfo {
	fi, err := os.Stat(path)
	if err != nil {
		return composeInfo{}
	}
	st := composeStamp{fi.ModTime(), fi.Size()}
	c.mu.Lock()
	e, ok := c.m[path]
	c.mu.Unlock()
	if ok && e.st == st {
		return e.info
	}
	info := readComposeInfo(path)
	c.mu.Lock()
	if c.m == nil || len(c.m) > 500 {
		c.m = map[string]struct {
			st   composeStamp
			info composeInfo
		}{}
	}
	e.st, e.info = st, info
	c.m[path] = e
	c.mu.Unlock()
	return info
}

func readComposeInfo(path string) composeInfo {
	b, err := os.ReadFile(path)
	if err != nil {
		return composeInfo{}
	}
	var doc yaml.Node
	if yamlx.Unmarshal(b, &doc) != nil || len(doc.Content) == 0 {
		return composeInfo{}
	}
	root := deref(doc.Content[0])
	if root.Kind != yaml.MappingNode {
		return composeInfo{}
	}
	out := composeInfo{readable: true, include: mergedGet(root, "include", 0) != nil, images: map[string]string{}}
	svcs := mergedGet(root, "services", 0)
	if svcs == nil || svcs.Kind != yaml.MappingNode {
		return out
	}
	for i := 0; i+1 < len(svcs.Content); i += 2 {
		img := ""
		if n := mergedGet(deref(svcs.Content[i+1]), "image", 0); n != nil && n.Kind == yaml.ScalarNode {
			img = strings.TrimSpace(n.Value)
		}
		out.images[svcs.Content[i].Value] = img
	}
	return out
}

func deref(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// mergedGet = map.get(khoá) có tính khoá gộp "<<".
func mergedGet(n *yaml.Node, key string, depth int) *yaml.Node {
	if n = deref(n); n == nil || n.Kind != yaml.MappingNode || depth > 50 {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return deref(n.Content[i+1])
		}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value != "<<" {
			continue
		}
		src := deref(n.Content[i+1])
		if src != nil && src.Kind == yaml.SequenceNode {
			for _, x := range src.Content {
				if v := mergedGet(x, key, depth+1); v != nil {
					return v
				}
			}
		} else if v := mergedGet(src, key, depth+1); v != nil {
			return v
		}
	}
	return nil
}

// imageRepo = tên image không có tag / digest, dạng đầy đủ ("nginx" = "docker.io/library/nginx").
func imageRepo(ref string) string {
	ref = strings.SplitN(strings.TrimSpace(ref), "@", 2)[0]
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	ref = strings.ToLower(ref)
	first, rest, slash := strings.Cut(ref, "/")
	if !slash {
		return "docker.io/library/" + ref
	}
	if first == "index.docker.io" || first == "registry-1.docker.io" {
		first = "docker.io"
	}
	if first == "docker.io" && !strings.Contains(rest, "/") {
		return "docker.io/library/" + rest
	}
	if !strings.ContainsAny(first, ".:") && first != "localhost" {
		return "docker.io/" + ref
	}
	return first + "/" + rest
}

// provenance = những gì biết về container để đối chiếu với một file compose.
type provenance struct {
	labels, imageLabels map[string]string
	imageKnown          bool     // đọc được image (không thì không biết nhãn nào có sẵn trong image)
	refs                []string // image của container: Config.Image + các tag / digest của image đó
}

// byCompose: container do chính Docker Compose tạo. Compose luôn ghi đè mọi nhãn com.docker.compose.* của image, và
// mã băm cấu hình không thể trùng với giá trị có sẵn trong image.
func (p provenance) byCompose() bool {
	hash := p.labels[lblHash]
	return p.imageKnown && hash != "" && hash != p.imageLabels[lblHash]
}

// owns: file `path` có đúng là file compose của container không.
func (s *Service) owns(p provenance, service, path string) bool {
	if service == "" {
		return false
	}
	info := s.composes.get(path)
	if !info.readable { // file đang hỏng cú pháp: vẫn cho mở để sửa khi nhãn đáng tin
		return p.byCompose()
	}
	img, found := info.images[service]
	if !found {
		return info.include && p.byCompose()
	}
	if p.byCompose() { // image ghi bằng biến, build tại chỗ, hoặc vừa đổi trong file mà chưa áp dụng
		return true
	}
	if img != "" && !strings.Contains(img, "$") {
		for _, ref := range p.refs {
			if imageRepo(ref) == imageRepo(img) {
				return true
			}
		}
	}
	return false
}

// pick (FIX-51): app chạy từ nhiều file (`docker compose -f a.yml -f b.yml`) → file để xem / sửa / nâng tag = file SAU
// CÙNG ghi image của service (file đó có hiệu lực). "" = không file nào khai báo service này. Chỉ nhận khi chính Compose
// tạo container: các file này sẽ được chạy cùng nhau, nhãn giả có thể kèm một file lạ.
func (s *Service) pick(p provenance, service string, files []string) string {
	if service == "" || !p.byCompose() {
		return ""
	}
	if !s.composes.get(files[0]).readable { // đang hỏng cú pháp: vẫn cho mở để sửa
		return files[0]
	}
	found, image, include := "", "", false
	for _, f := range files {
		info := s.composes.get(f)
		include = include || info.include
		if img, ok := info.images[service]; ok {
			found = f
			if img != "" {
				image = f
			}
		}
	}
	switch {
	case image != "":
		return image
	case found != "":
		return found
	case include:
		return files[0]
	}
	return ""
}
