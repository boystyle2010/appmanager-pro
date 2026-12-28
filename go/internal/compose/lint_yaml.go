package compose

import (
	"errors"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
	"github.com/boystyle2010/appmanager-pro/go/internal/yamlx"
)

// yamlHints = _YAML_HINTS (câu của ruamel) + câu tương ứng của yaml.v3 (libyaml).
var yamlHints = []struct{ needle, code string }{
	{"found character '\\t'", "tab"},
	{"found a tab character", "tab"},
	{"found duplicate key", "dup_key"},
	{"mapping values are not allowed", "yaml_mapping"},
	{"could not find expected ':'", "yaml_colon"},
	{"expected <block end>", "yaml_indent"},
	{"did not find expected key", "yaml_indent"},
	{"did not find expected '-' indicator", "yaml_indent"},
	{"while scanning a quoted scalar", "yaml_quote"},
	{"found unexpected end of stream", "yaml_quote"},
	{"found undefined alias", "yaml_alias"},
	{"unknown anchor", "yaml_alias"},
}

var yamlLineRe = regexp.MustCompile(`^yaml: (?:line (\d+): )?`)

// problemText = câu lỗi của yaml.v3 không có "yaml: line N: "; vài câu đổi sang chữ của ruamel cho giống bản Python.
func problemText(err error) string {
	s := yamlLineRe.ReplaceAllString(err.Error(), "")
	return strings.Replace(s, "mapping values are not allowed in this context", "mapping values are not allowed here", 1)
}

// parse = YAML().load(text): node gốc (nil = tài liệu rỗng) hoặc lỗi. Lỗi khoá trùng có vị trí của khoá thứ hai.
var yaml12Re = regexp.MustCompile(`(?m)^%YAML[ \t]+1\.2\b`)

func parse(text string) (*yaml.Node, error) {
	// yaml.v3 chỉ nhận "%YAML 1.1"; ruamel nhận cả 1.2 → đổi chỉ thị thành chú thích (giữ nguyên dòng / cột)
	text = yaml12Re.ReplaceAllStringFunc(text, func(m string) string { return "#" + m[1:] })
	dec := yaml.NewDecoder(strings.NewReader(text))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, yamlx.TooDeep(text, err)
	}
	var second yaml.Node
	if err := dec.Decode(&second); err == nil {
		return nil, &docError{line: second.Line}
	} else if !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	if err := yamlx.Check(&doc); err != nil { // FIX-47
		return nil, err
	}
	root := doc.Content[0]
	if d := findDup(root, map[*yaml.Node]bool{}); d != nil {
		return nil, d
	}
	return root, nil
}

type docError struct{ line int }

func (e *docError) Error() string { return "but found another document" }

// dupError = DuplicateKeyError của ruamel: khoá trùng đầu tiên theo thứ tự dựng (giá trị dựng xong mới so khoá).
type dupError struct {
	line, col int
	key, msg  string
}

func (e *dupError) Error() string { return e.msg }

func findDup(n *yaml.Node, seen map[*yaml.Node]bool) *dupError {
	if n == nil || seen[n] {
		return nil
	}
	seen[n] = true
	switch n.Kind {
	case yaml.SequenceNode:
		for _, c := range n.Content {
			if d := findDup(c, seen); d != nil {
				return d
			}
		}
	case yaml.MappingNode:
		first := map[string]*yaml.Node{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if d := findDup(res(v), seen); d != nil {
				return d
			}
			if isMergeKey(k) {
				continue
			}
			id := k.ShortTag() + "\x00" + pyStr(k)
			if orig, ok := first[id]; ok {
				return &dupError{k.Line, k.Column, pyStr(k), "found duplicate key \"" + pyStr(k) + "\" with value \"" + valueText(v) +
					"\" (original value: \"" + valueText(orig) + "\")"}
			}
			first[id] = v
		}
	}
	return nil
}

func valueText(v *yaml.Node) string {
	v = res(v)
	if v != nil && v.Kind == yaml.ScalarNode {
		return pyStr(v)
	}
	return pyRepr(v)
}

const (
	maxScanCols  = 300      // dò từng cột tới đây, xa hơn thì dò nhị phân
	maxScanBytes = 16 << 20 // tổng số byte được đọc lại khi dò vị trí của một lỗi (≈ 3 giây)
)

// errorPos tìm vị trí lỗi cú pháp như problem_mark của ruamel (yaml.v3 chỉ cho dòng của "context"): dòng đầu tiên mà
// phần văn bản tới hết dòng đó đã lỗi cùng câu, rồi cột đầu tiên trên dòng đó mà phần văn bản tới cột đó đã lỗi.
func errorPos(lines []string, msg string, from int) (int, int) {
	closer := ""
	switch {
	case strings.Contains(msg, "did not find expected ',' or ']'"):
		closer = "]"
	case strings.Contains(msg, "did not find expected ',' or '}'"):
		closer = "}"
	}
	budget := maxScanBytes
	same := func(prefix string) bool {
		if budget -= len(prefix); budget < 0 {
			return false
		}
		_, err := parse(prefix)
		if err == nil || problemText(err) != msg {
			return false
		}
		if budget -= len(prefix); closer != "" { // dãy / map dạng { } chưa đóng: lỗi do hết văn bản (ruamel báo ở cuối tệp) thì chưa tính
			_, err2 := parse(prefix + closer)
			if err2 == nil || strings.Contains(problemText(err2), "did not find expected ',' or") && problemText(err2) != msg {
				return false
			}
		}
		return true
	}
	eof := func() (int, int) { return len(lines), runeLen(lines[len(lines)-1]) + 1 }
	if strings.Contains(msg, "found unexpected end of stream") {
		return eof()
	}
	// yaml.v3 báo dòng của "context" (đầu khối / đầu khoá) — dòng thật không sớm hơn; dò tối đa 300 dòng cho file lớn
	start := max(1, from-1)
	for k := start; k <= len(lines) && k < start+300 && budget > 0; k++ {
		head := strings.Join(lines[:k-1], "\n")
		if k > 1 {
			head += "\n"
		}
		if !same(head + lines[k-1]) {
			continue
		}
		if m := regexp.MustCompile(`'([^']*)'`).FindStringSubmatch(msg); m != nil && strings.HasPrefix(msg, "unknown anchor") {
			if i := strings.Index(lines[k-1], "*"+m[1]); i >= 0 {
				return k, runeLen(lines[k-1][:i]) + 1
			}
		}
		if msg == "could not find expected ':'" {
			return staleKeyPos(lines, k)
		}
		r := []rune(lines[k-1])
		try := func(c int) bool { return same(head + string(r[:c])) }
		for c := 1; c <= len(r); c++ {
			if c > maxScanCols { // dòng quá dài: mỗi lần thử đọc lại cả đoạn đầu, dò từng cột mất hàng phút (FIX-63)
				c += sort.Search(len(r)-c, func(i int) bool { return try(c + i) })
				if budget < 0 {
					return k, 1
				}
				if c == len(r) || try(c) {
					return k, c
				}
				break
			}
			if try(c) {
				if strings.Contains(msg, "alphabetic or numeric character") || strings.Contains(msg, "directive name") {
					c = min(c+1, len(r)+1) // ruamel: ký tự sau "&" / "*" / "%" ("but found ' '")
				}
				return k, c
			}
		}
		return k, 1
	}
	if closer != "" {
		return eof()
	}
	return max(1, min(from, len(lines))), 1
}

// yamlError = _yaml_error().
func (l *linter) yamlError(text string, err error) {
	var line, col int
	var problem string
	var dup *dupError
	switch e := err.(type) {
	case *dupError:
		dup, line, col, problem = e, e.line, e.col, e.msg
	case *yamlx.Error:
		line, col, problem = e.Line, e.Col, e.Msg
	case *docError:
		line, col, problem = e.line, 1, e.Error()
	default:
		problem = problemText(err)
		from := 1
		if m := yamlLineRe.FindStringSubmatch(err.Error()); m != nil && m[1] != "" {
			from, _ = strconv.Atoi(m[1])
		}
		line, col = errorPos(strings.Split(text, "\n"), problem, from)
	}
	code := "yaml"
	for _, h := range yamlHints {
		if strings.Contains(problem, h.needle) {
			code = h.code
			break
		}
	}
	t := l.line(line)
	if problem == "found character that cannot start any token" && col >= 1 && col <= len(t) {
		problem = "found character " + pyx.Repr(string(t[col-1])) + " that cannot start any token" // câu của ruamel
		if t[col-1] == '\t' {
			code = "tab"
		}
	}
	length := 1
	if len(t) > 0 {
		length = max(1, len(t)-col+1)
	}
	if code == "dup_key" && dup != nil {
		length = runeLen(dup.key)
	}
	l.add(line, col, length, code, "YAML: "+problem, "", jsonx.Ordered{{Key: "detail", Val: problem}}, nil)
}

var leadWS = regexp.MustCompile(`^[ \t]*`)

// tabs = _tabs(): thụt lề bằng tab → lỗi + gợi ý đổi sang 2 dấu cách.
func (l *linter) tabs() {
	for i, r := range l.lines {
		lead := leadWS.FindString(string(r))
		if strings.Contains(lead, "\t") {
			n := runeLen(lead)
			l.add(i+1, 1, n, "tab", "Use spaces, not tabs, to indent YAML.", "", nil, fixOf(i+1, 1, n, strings.ReplaceAll(lead, "\t", "  ")))
		}
	}
}

// Lint = lint(text): lỗi trong file compose, sắp theo dòng / cột.
func Lint(text string) []jsonx.Ordered {
	l := newLinter(text)
	l.tabs()
	data, err := parse(text)
	if err != nil {
		// Python bỏ lỗi YAML khi đã có lỗi tab và str(exc) có ký tự tab — điều kiện đó không bao giờ đúng (câu chỉ có "\\t"),
		// nên lỗi luôn được thêm; trùng (dòng, cột, mã) với lỗi tab thì add() bỏ.
		l.yamlError(text, err)
	} else {
		l.run(data)
	}
	out := append([]jsonx.Ordered{}, l.problems...)
	sort.SliceStable(out, func(i, j int) bool {
		li, _ := out[i].Get("line")
		lj, _ := out[j].Get("line")
		if li.(int) != lj.(int) {
			return li.(int) < lj.(int)
		}
		ci, _ := out[i].Get("col")
		cj, _ := out[j].Get("col")
		return ci.(int) < cj.(int)
	})
	return out
}

// staleKeyPos: "could not find expected ':'" — ruamel báo ở token đầu tiên SAU chuỗi thường bắt đầu ở dòng k (chuỗi kéo
// sang các dòng thụt sâu hơn; gặp ":" + khoảng trắng / cuối dòng thì báo ngay ở dấu ":").
func staleKeyPos(lines []string, k int) (int, int) {
	key := []rune(lines[k-1])
	i := 0
	for i < len(key) && (key[i] == ' ' || (key[i] == '-' && i+1 < len(key) && key[i+1] == ' ')) {
		i++
	}
	parent := i // số cột thụt lề của khối chứa khoá
	inScalar := !strings.Contains(string(key[i:]), " #")
	for j := k + 1; j <= len(lines); j++ {
		r := []rune(lines[j-1])
		ind := 0
		for ind < len(r) && r[ind] == ' ' {
			ind++
		}
		if ind == len(r) || r[ind] == '#' {
			continue // dòng trống / chú thích
		}
		if !inScalar || ind <= parent {
			return j, ind + 1
		}
		for c := ind; c < len(r); c++ {
			if r[c] == ':' && (c+1 == len(r) || r[c+1] == ' ') {
				return j, c + 1
			}
			if r[c] == '#' && c > 0 && r[c-1] == ' ' {
				inScalar = false
				break
			}
		}
	}
	last := lines[len(lines)-1]
	return len(lines), runeLen(last) + 1
}
