package datasetup

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/logs"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

var portainerStackDir = regexp.MustCompile(`^/var/lib/docker/volumes/[^/]+/_data/compose/`)

type root struct {
	path string
	apps map[string]bool
}

// suggestRoots = _suggest_roots(): gom thư mục chứa compose thành thư mục Data gốc (thư mục cha chung nếu hợp lệ).
// Mỗi mục: path, apps (tên thư mục, ≤ 12), mounted, count.
func suggestRoots(dirs, mounted []string) []jsonx.Ordered {
	var order []string
	groups := map[string]map[string]bool{}
	for _, d := range dirs {
		d = NormalizeHostPath(d)
		if d == "" {
			continue
		}
		parent := dirname(d)
		r := d
		if ok, _ := PathAllowed(parent); ok {
			r = parent
		}
		if portainerStackDir.MatchString(d+"/") && !strings.HasSuffix(d, "/compose") {
			r = parent
		}
		if ok, _ := PathAllowed(r); !ok {
			continue
		}
		if groups[r] == nil {
			groups[r] = map[string]bool{}
			order = append(order, r)
		}
		groups[r][d] = true
	}
	sort.SliceStable(order, func(i, j int) bool { return runeLen(order[i]) < runeLen(order[j]) })
	var out []*root
	for _, r := range order {
		var parent *root
		for _, o := range out {
			if covers(o.path, r) {
				parent = o
				break
			}
		}
		if parent != nil {
			for a := range groups[r] {
				parent.apps[a] = true
			}
			continue
		}
		out = append(out, &root{r, groups[r]})
	}
	res := make([]jsonx.Ordered, 0, len(out))
	type key struct {
		mounted bool
		count   int
		path    string
	}
	keys := map[int]key{}
	for _, o := range out {
		m := false
		for _, x := range mounted {
			if covers(x, o.path) {
				m = true
				break
			}
		}
		all := sortedKeys(o.apps)
		names := []any{}
		for i, a := range all {
			if i >= 12 {
				break
			}
			names = append(names, basename(a))
		}
		keys[len(res)] = key{m, len(all), o.path}
		res = append(res, jsonx.Ordered{{Key: "path", Val: o.path}, {Key: "apps", Val: names}, {Key: "mounted", Val: m}, {Key: "count", Val: len(all)}})
	}
	idx := make([]int, len(res))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		x, y := keys[idx[a]], keys[idx[b]]
		if x.mounted != y.mounted {
			return !x.mounted
		}
		if x.count != y.count {
			return x.count > y.count
		}
		return x.path < y.path
	})
	sorted := make([]jsonx.Ordered, len(res))
	for i, j := range idx {
		sorted[i] = res[j]
	}
	return sorted
}

func intOf(o jsonx.Ordered, k string) int {
	v, _ := o.Get(k)
	n, _ := v.(int)
	return n
}

func countRunning(c jsonx.Ordered, running map[string]bool) int {
	v, _ := c.Get("apps")
	n := 0
	for _, a := range v.([]any) {
		if running[a.(string)] {
			n++
		}
	}
	return n
}

// QuickCandidates = quick_candidates(): ứng viên từ nhãn Docker (tức thì) + running.
func (s *Service) QuickCandidates(ctx context.Context) ([]jsonx.Ordered, error) {
	own, err := s.ownContainer(ctx)
	if err != nil {
		return nil, err
	}
	list, err := s.composeApps(ctx, docker.S(own, "Id"))
	if err != nil {
		return nil, err
	}
	var dirs []string
	running := map[string]bool{}
	for _, a := range list {
		dirs = append(dirs, a.workingDir)
		running[basename(a.workingDir)] = true
	}
	cands := suggestRoots(dirs, ownMountPaths(own))
	for i := range cands {
		cands[i] = append(cands[i], jsonx.KV{Key: "running", Val: countRunning(cands[i], running)})
	}
	return cands, nil
}

// runHelper = _run_helper(): container phụ chạy bằng image của AppManager, "/" của host mount chỉ đọc ở /host,
// không mạng. checkStatus = kiểm mã thoát (quét sâu) hay không (kiểm tra đường dẫn). Trả stdout đã strip.
func (s *Service) runHelper(ctx context.Context, own docker.Obj, kind string, args []string, timeout time.Duration, checkStatus bool) (string, error) {
	_ = s.Docker.RemoveContainer(ctx, HelperName)
	ep, cmd := s.HelperCommand(kind, args)
	id, err := s.Docker.RunHelper(ctx, docker.HelperSpec{Name: HelperName, Image: docker.S(own, "Image"), Entrypoint: ep, Cmd: cmd,
		Binds: []string{"/:/host:ro"}, NetworkMode: "none", Labels: map[string]string{"appmanager-pro.helper": "data-scan"}})
	if id != "" {
		defer func() { _ = s.Docker.RemoveContainer(context.WithoutCancel(ctx), id) }()
	}
	if err != nil {
		return "", err
	}
	code, err := s.Docker.WaitContainer(ctx, id, timeout)
	if err != nil {
		return "", err
	}
	out, err := s.Docker.OutputOf(ctx, id, true, false)
	if err != nil {
		return "", err
	}
	if checkStatus && code != 0 {
		e, _ := s.Docker.OutputOf(ctx, id, false, true)
		msg := pyx.Strip(logs.DecodeReplace(e))
		if r := []rune(msg); len(r) > 300 {
			msg = string(r[len(r)-300:])
		}
		if msg == "" {
			msg = "scan helper failed"
		}
		return "", errors.New(msg)
	}
	return pyx.Strip(logs.DecodeReplace(out)), nil
}

func lastLine(s string) (string, bool) {
	lines := logs.Splitlines(s)
	if len(lines) == 0 {
		return "", false
	}
	return lines[len(lines)-1], true
}

// ScanState = scan_state().
func (s *Service) ScanState() jsonx.Ordered {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stateLocked()
}

func (s *Service) stateLocked() jsonx.Ordered {
	st := s.state
	var elapsed int64
	if st.started != 0 {
		end := st.finished
		if end == 0 {
			end = s.Now().Unix()
		}
		elapsed = end - st.started
	}
	return jsonx.Ordered{{Key: "running", Val: st.running}, {Key: "started", Val: st.started}, {Key: "finished", Val: st.finished},
		{Key: "candidates", Val: anyList(append([]jsonx.Ordered{}, st.candidates...))}, {Key: "error", Val: st.err},
		{Key: "elapsed", Val: elapsed}}
}

// StartDeepScan = start_deep_scan(): chạy nền, trả trạng thái.
func (s *Service) StartDeepScan(ctx context.Context) jsonx.Ordered {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.running {
		return s.stateLocked()
	}
	s.state = scanState{running: true, started: s.Now().Unix()}
	go s.deepScan(context.WithoutCancel(ctx))
	return s.stateLocked()
}

func (s *Service) deepScan(ctx context.Context) {
	cands, err := s.deepCandidates(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		slog.Error("Data folder scan failed", "err", err)
		s.state.err = pyx.Cut(err.Error(), 300)
	} else {
		s.state.candidates, s.state.err = cands, ""
	}
	s.state.running, s.state.finished = false, s.Now().Unix()
}

func (s *Service) deepCandidates(ctx context.Context) ([]jsonx.Ordered, error) {
	quick, err := s.QuickCandidates(ctx)
	if err != nil {
		return nil, err
	}
	own, err := s.ownContainer(ctx)
	if err != nil {
		return nil, err
	}
	out, err := s.runHelper(ctx, own, "data-scan", []string{"6"}, ScanTimeout, true)
	if err != nil {
		return nil, err
	}
	var files []any
	if out != "" {
		ll, _ := lastLine(out)
		v, err := jsonx.Loads([]byte(ll))
		if err != nil {
			return nil, err
		}
		files, _ = v.([]any)
	}
	var dirs []string
	for _, f := range files {
		dirs = append(dirs, dirname(pyx.Str(f)))
	}
	own, err = s.ownContainer(ctx)
	if err != nil {
		return nil, err
	}
	deep := suggestRoots(dirs, ownMountPaths(own))
	list, err := s.composeApps(ctx, docker.S(own, "Id"))
	if err != nil {
		return nil, err
	}
	running := map[string]bool{}
	for _, a := range list {
		running[basename(a.workingDir)] = true
	}
	byPath := map[string]jsonx.Ordered{}
	var order []string
	for _, q := range quick {
		p := pathOf(q)
		if _, ok := byPath[p]; !ok {
			order = append(order, p)
		}
		byPath[p] = q
	}
	merged := map[string]jsonx.Ordered{}
	for p, q := range byPath {
		merged[p] = q
	}
	for i, d := range deep {
		r := countRunning(d, running)
		d = append(d, jsonx.KV{Key: "running", Val: r})
		if q, ok := byPath[pathOf(d)]; ok {
			d = d.Set("count", max(intOf(d, "count"), intOf(q, "count")))
			d = d.Set("running", max(r, intOf(q, "running")))
		}
		deep[i] = d
		p := pathOf(d)
		if _, ok := merged[p]; !ok {
			order = append(order, p)
		}
		merged[p] = d
	}
	sort.SliceStable(order, func(i, j int) bool { return runeLen(order[i]) < runeLen(order[j]) })
	var final []jsonx.Ordered
	for _, p := range order {
		skip := false
		for _, f := range final {
			if covers(pathOf(f), p) {
				skip = true
				break
			}
		}
		if !skip {
			final = append(final, merged[p])
		}
	}
	sort.SliceStable(final, func(a, b int) bool {
		x, y := final[a], final[b]
		mx, _ := x.Get("mounted")
		my, _ := y.Get("mounted")
		if mx != my {
			return mx == false
		}
		if rx, ry := intOf(x, "running"), intOf(y, "running"); rx != ry {
			return rx > ry
		}
		if cx, cy := intOf(x, "count"), intOf(y, "count"); cx != cy {
			return cx > cy
		}
		return pathOf(x) < pathOf(y)
	})
	if len(final) > 30 {
		final = final[:30]
	}
	return final, nil
}

func pathOf(o jsonx.Ordered) string {
	v, _ := o.Get("path")
	return pyx.Str(v)
}
