package compose

import (
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/logs"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

var (
	composePathRe  = regexp.MustCompile(`((?:services|networks|volumes|configs|secrets)\.[^\s:]+)`)
	validatingRe   = regexp.MustCompile(`^validating [^:]+:\s*`)
	propertyNameRe = regexp.MustCompile(`propert(?:y|ies) ('[^']+'(?:,\s*'[^']+')*)`)
	quotedRe       = regexp.MustCompile(`'([^']+)'`)
)

// LocateComposeError = locate_compose_error(text, message): dòng của lỗi `docker compose config` có đường dẫn kiểu
// services.web.ports.1 (khoá thừa "additional properties 'x'" → đúng khoá đó).
func LocateComposeError(text, message string) []jsonx.Ordered {
	data, err := parse(text)
	if err != nil || !isMap(data) {
		return []jsonx.Ordered{}
	}
	l := newLinter(text)
	m := composePathRe.FindStringSubmatch(message)
	if m == nil {
		return []jsonx.Ordered{}
	}
	node := res(data)
	var parent *yaml.Node
	var lastKey string
	lastIdx := -1
	for _, part := range strings.Split(m[1], ".") {
		if isMap(node) {
			e, ok := entryOf(node, part)
			if !ok {
				break
			}
			parent, lastKey, lastIdx, node = node, part, -1, res(e.v)
		} else if isSeq(node) && isDigits(part) {
			i, err := strconv.Atoi(part)
			if err != nil || i >= len(node.Content) {
				break
			}
			parent, lastIdx, node = node, i, res(node.Content[i])
		} else {
			break
		}
	}
	detail := pyx.Cut(validatingRe.ReplaceAllString(pyx.Strip(lastNonEmpty(message)), ""), 300)
	var keys []string
	if nm := propertyNameRe.FindStringSubmatch(message); nm != nil {
		for _, q := range quotedRe.FindAllStringSubmatch(nm[1], -1) {
			keys = append(keys, q[1])
		}
	}
	params := jsonx.Ordered{{Key: "detail", Val: detail}}
	for _, key := range keys {
		if isMap(node) {
			if e, ok := entryOf(node, key); ok {
				line, col := keyPos(node, e)
				l.add(line, col, runeLen(key), "compose", detail, "", params, nil)
			}
		}
	}
	if len(l.problems) == 0 {
		if parent == nil {
			return []jsonx.Ordered{}
		}
		var line, col int
		if lastIdx < 0 {
			e, _ := entryOf(parent, lastKey)
			line, col = keyPos(parent, e)
		} else {
			line, col = pos(parent.Content[lastIdx])
		}
		t := l.line(line)
		l.add(line, col, max(1, len(t)-col+1), "compose", detail, "", params, nil)
	}
	return l.problems
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// lastNonEmpty = message.strip().splitlines()[-1].
func lastNonEmpty(message string) string {
	ls := logs.Splitlines(pyx.Strip(message))
	if len(ls) == 0 {
		return ""
	}
	return ls[len(ls)-1]
}
