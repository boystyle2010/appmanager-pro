package vulnscan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

var dumpOpt = jsonx.Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "}

func dumps(v any) string {
	s, _ := jsonx.Dumps(v, dumpOpt)
	return s
}

func (s *Service) ensureTable() error {
	if _, err := s.DB.Exec(`CREATE TABLE IF NOT EXISTS vuln_scans (
            container TEXT PRIMARY KEY, image TEXT, image_id TEXT, scanned_at INTEGER, duration REAL,
            counts TEXT, fixable TEXT, findings TEXT, error TEXT DEFAULT '')`); err != nil {
		return err
	}
	rows, err := s.DB.QueryRows("PRAGMA table_info(vuln_scans)")
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Str("name") == "allkeys" {
			return nil
		}
	}
	_, err = s.DB.Exec("ALTER TABLE vuln_scans ADD COLUMN allkeys TEXT DEFAULT ''")
	return err
}

// Acks = acks(): {container: {"keys": [...], "at": ts, "by": user}}.
func (s *Service) Acks() jsonx.Ordered {
	if v, err := jsonx.Loads([]byte(s.DB.GetSetting(AckSetting, "{}"))); err == nil {
		if o, ok := v.(jsonx.Ordered); ok {
			return o
		}
	}
	return jsonx.Ordered{}
}

func obj(v any) jsonx.Ordered {
	o, _ := v.(jsonx.Ordered)
	return o
}

func get(o jsonx.Ordered, k string) any {
	v, _ := o.Get(k)
	return v
}

func loadsOr(raw any, def any) any {
	str, _ := raw.(string)
	if str == "" {
		return def
	}
	v, err := jsonx.Loads([]byte(str))
	if err != nil {
		return def
	}
	return v
}

type rowKey struct {
	sev, key string
	fixed    bool
}

// rowKeys = _row_keys(r): mọi lỗi (allkeys; bản quét cũ thì lấy từ findings).
func rowKeys(r db.Row) []rowKey {
	var out []rowKey
	if raw := r.Str("allkeys"); raw != "" {
		for _, x := range iter(loadsOr(raw, []any{})) {
			parts := strings.SplitN(pyx.Str(x), "|", 3)
			if len(parts) < 3 {
				continue
			}
			out = append(out, rowKey{parts[0], parts[2], parts[1] == "1"})
		}
		return out
	}
	for _, f := range iter(loadsOr(r["findings"], []any{})) {
		o := obj(f)
		out = append(out, rowKey{pyx.Str(get(o, "severity")), pyx.Str(get(o, "id")) + "|" + pyx.Str(get(o, "pkg")), pyx.Truthy(get(o, "fixed"))})
	}
	return out
}

func sevCounter() jsonx.Ordered {
	o := jsonx.Ordered{}
	for _, s := range Severities {
		o = append(o, jsonx.KV{Key: s, Val: 0})
	}
	return o
}

func inc(o jsonx.Ordered, k string) jsonx.Ordered {
	v, _ := o.Get(k)
	n, _ := v.(int)
	return o.Set(k, n+1)
}

func ackKeys(a jsonx.Ordered) map[string]bool {
	out := map[string]bool{}
	for _, k := range iter(get(a, "keys")) {
		if x, ok := k.(string); ok {
			out[x] = true
		}
	}
	return out
}

func num(v any) any {
	if f, ok := v.(float64); ok {
		return jsonx.PyFloat(f)
	}
	return v
}

// Results = results(with_findings): kết quả mọi app (open / open_fixable = lỗi CHƯA chấp nhận).
func (s *Service) Results(withFindings bool) (jsonx.Ordered, error) {
	if err := s.ensureTable(); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryRows("SELECT * FROM vuln_scans")
	if err != nil {
		return nil, err
	}
	ak := s.Acks()
	out := jsonx.Ordered{}
	for _, r := range rows {
		counts := loadsOr(r["counts"], jsonx.Ordered{})
		fixable := loadsOr(r["fixable"], jsonx.Ordered{})
		d := jsonx.Ordered{{Key: "image", Val: r["image"]}, {Key: "image_id", Val: r["image_id"]}, {Key: "scanned_at", Val: r["scanned_at"]},
			{Key: "duration", Val: num(r["duration"])}, {Key: "counts", Val: counts}, {Key: "fixable", Val: fixable},
			{Key: "error", Val: r.Str("error")}}
		a := obj(get(ak, r.Str("container")))
		acked := ackKeys(a)
		if len(acked) > 0 {
			op, opf, n := sevCounter(), sevCounter(), 0
			for _, k := range rowKeys(r) {
				if acked[k.key] {
					n++
					continue
				}
				op = inc(op, k.sev)
				if k.fixed {
					opf = inc(opf, k.sev)
				}
			}
			by, has := a.Get("by")
			if !has {
				by = ""
			}
			d = append(d, jsonx.KV{Key: "open", Val: op}, jsonx.KV{Key: "open_fixable", Val: opf}, jsonx.KV{Key: "accepted", Val: n},
				jsonx.KV{Key: "ack_at", Val: get(a, "at")}, jsonx.KV{Key: "ack_by", Val: by})
		} else {
			d = append(d, jsonx.KV{Key: "open", Val: counts}, jsonx.KV{Key: "open_fixable", Val: fixable}, jsonx.KV{Key: "accepted", Val: 0},
				jsonx.KV{Key: "ack_at", Val: nil}, jsonx.KV{Key: "ack_by", Val: ""})
		}
		if withFindings {
			fs := []any{}
			for _, f := range iter(loadsOr(r["findings"], []any{})) {
				o := obj(f)
				key := pyx.Str(get(o, "id")) + "|" + pyx.Str(get(o, "pkg"))
				fs = append(fs, append(append(jsonx.Ordered{}, o...), jsonx.KV{Key: "accepted", Val: acked[key]}))
			}
			d = append(d, jsonx.KV{Key: "findings", Val: fs})
		}
		out = out.Set(r.Str("container"), d)
	}
	return out, nil
}

// Result = result(container): nil = chưa quét.
func (s *Service) Result(container string) (jsonx.Ordered, error) {
	res, err := s.Results(true)
	if err != nil {
		return nil, err
	}
	return obj(get(res, container)), nil
}

// ErrNotScanned = KeyError khi chấp nhận app chưa quét.
var ErrNotScanned = errors.New("Not scanned yet")

func (s *Service) row(container string) (db.Row, error) {
	if err := s.ensureTable(); err != nil {
		return nil, err
	}
	return s.DB.QueryRow1("SELECT * FROM vuln_scans WHERE container = ?", container)
}

func (s *Service) saveAcks(ak jsonx.Ordered) error { return s.DB.SetSetting(AckSetting, dumps(ak)) }

func (s *Service) resultOf(container string) (jsonx.Ordered, error) {
	res, err := s.Results(false)
	if err != nil {
		return nil, err
	}
	if o := obj(get(res, container)); o != nil {
		return o, nil
	}
	return jsonx.Ordered{}, nil
}

// Accept = accept(container, user): chấp nhận mọi lỗi hiện có (khoá "CVE|gói", cộng dồn với lần trước).
func (s *Service) Accept(container, user string) (jsonx.Ordered, error) {
	r, err := s.row(container)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, ErrNotScanned
	}
	ak := s.Acks()
	keys := ackKeys(obj(get(ak, container)))
	for _, k := range rowKeys(r) {
		keys[k.key] = true
	}
	list := make([]string, 0, len(keys))
	for k := range keys {
		list = append(list, k)
	}
	sort.Strings(list)
	arr := make([]any, len(list))
	for i, k := range list {
		arr[i] = k
	}
	ak = ak.Set(container, jsonx.Ordered{{Key: "keys", Val: arr}, {Key: "at", Val: s.unix()}, {Key: "by", Val: user}})
	if err := s.saveAcks(ak); err != nil {
		return nil, err
	}
	return s.resultOf(container)
}

func del(o jsonx.Ordered, k string) jsonx.Ordered {
	out := jsonx.Ordered{}
	for _, kv := range o {
		if kv.Key != k {
			out = append(out, kv)
		}
	}
	return out
}

// Unaccept = unaccept(container).
func (s *Service) Unaccept(container string) (jsonx.Ordered, error) {
	if err := s.saveAcks(del(s.Acks(), container)); err != nil {
		return nil, err
	}
	return s.resultOf(container)
}

func pyRound1(x float64) float64 {
	// round(x, 1) của Python = làm tròn đúng theo giá trị thập phân (như FormatFloat)
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 1, 64), 64)
	return v
}

func (s *Service) save(name, image, imageID string, duration float64, counts, fixable jsonx.Ordered, findings []any, errText string, allkeys []any) error {
	if err := s.ensureTable(); err != nil {
		return err
	}
	ak := ""
	if len(allkeys) > 0 {
		ak = dumps(allkeys)
	}
	if counts == nil {
		counts = jsonx.Ordered{}
	}
	if fixable == nil {
		fixable = jsonx.Ordered{}
	}
	_, err := s.DB.Exec("INSERT OR REPLACE INTO vuln_scans (container, image, image_id, scanned_at, duration, counts, fixable, findings, error, allkeys) "+
		"VALUES (?,?,?,?,?,?,?,?,?,?)", name, image, imageID, s.unix(), pyRound1(duration), dumps(counts), dumps(fixable), dumps(findings), errText, ak)
	return err
}

// Forget = forget(missing): xoá kết quả + chấp nhận của app không còn tồn tại.
func (s *Service) Forget(missing []string) error {
	if len(missing) == 0 {
		return nil
	}
	for _, m := range missing {
		if _, err := s.DB.Exec("DELETE FROM vuln_scans WHERE container = ?", m); err != nil {
			return err
		}
	}
	ak := s.Acks()
	n := len(ak)
	for _, m := range missing {
		ak = del(ak, m)
	}
	if len(ak) != n {
		return s.saveAcks(ak)
	}
	return nil
}

// AllKeys = all_keys(items): "MỨC|1/0|CVE|gói" không trùng.
func AllKeys(items []jsonx.Ordered) []any {
	seen := map[string]bool{}
	out := []any{}
	for _, f := range items {
		fx := "0"
		if pyx.Truthy(get(f, "fixed")) {
			fx = "1"
		}
		k := pyx.Str(get(f, "severity")) + "|" + fx + "|" + pyx.Str(get(f, "id")) + "|" + pyx.Str(get(f, "pkg"))
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func strDef(o jsonx.Ordered, k string) any {
	if v, ok := o.Get(k); ok {
		return v
	}
	return ""
}

// ParseReport = parse_report(data, limit): số lỗi theo mức, số có bản vá, danh sách (nặng → nhẹ, có bản vá trước, theo mã).
func ParseReport(data jsonx.Ordered, limit int) (jsonx.Ordered, jsonx.Ordered, []jsonx.Ordered) {
	counts, fixable := sevCounter(), sevCounter()
	seen := map[string]bool{}
	var items []jsonx.Ordered
	for _, res := range iter(get(data, "Results")) {
		ro := obj(res)
		for _, v := range iter(get(ro, "Vulnerabilities")) {
			vo := obj(v)
			key := pyx.Repr(get(vo, "VulnerabilityID")) + "\x00" + pyx.Repr(get(vo, "PkgName")) + "\x00" + pyx.Repr(get(vo, "InstalledVersion"))
			if seen[key] {
				continue
			}
			seen[key] = true
			sev := "UNKNOWN"
			if x := get(vo, "Severity"); validSev(x) {
				sev = x.(string)
			}
			counts = inc(counts, sev)
			if pyx.Truthy(get(vo, "FixedVersion")) {
				fixable = inc(fixable, sev)
			}
			title, _ := get(vo, "Title").(string)
			target, _ := strDef(ro, "Target").(string)
			items = append(items, jsonx.Ordered{{Key: "id", Val: strDef(vo, "VulnerabilityID")}, {Key: "pkg", Val: strDef(vo, "PkgName")},
				{Key: "installed", Val: strDef(vo, "InstalledVersion")}, {Key: "fixed", Val: strDef(vo, "FixedVersion")},
				{Key: "severity", Val: sev}, {Key: "title", Val: pyx.Cut(title, 200)}, {Key: "url", Val: strDef(vo, "PrimaryURL")},
				{Key: "target", Val: pyx.Cut(target, 120)}})
		}
	}
	rank := map[string]int{}
	for i, s := range Severities {
		rank[s] = i
	}
	sort.SliceStable(items, func(a, b int) bool {
		x, y := items[a], items[b]
		rx, ry := rank[pyx.Str(get(x, "severity"))], rank[pyx.Str(get(y, "severity"))]
		if rx != ry {
			return rx < ry
		}
		fx, fy := 1, 1
		if pyx.Truthy(get(x, "fixed")) {
			fx = 0
		}
		if pyx.Truthy(get(y, "fixed")) {
			fy = 0
		}
		if fx != fy {
			return fx < fy
		}
		return pyx.Str(get(x, "id")) < pyx.Str(get(y, "id"))
	})
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return counts, fixable, items
}

// ScanOne = scan_one(app, force): nil = bỏ qua (image này đã quét gần đây, không lỗi).
func (s *Service) ScanOne(ctx context.Context, a App, force bool) (jsonx.Ordered, error) {
	prev, err := s.resultOf(a.Name)
	if err != nil {
		return nil, err
	}
	if !force && len(prev) > 0 && get(prev, "image_id") == any(a.ImageID) && !pyx.Truthy(get(prev, "error")) {
		at, _ := get(prev, "scanned_at").(int64)
		if s.unix()-at < RescanAfter {
			return nil, nil
		}
	}
	t0 := s.Now()
	target := a.ImageID
	if target == "" {
		target = a.Image
	}
	err = func() error {
		cctx, cancel := context.WithTimeout(ctx, 1200*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, s.bin(), "image", "--cache-dir", s.cache(), "--quiet", "--scanners", "vuln", "--format", "json",
			"--image-src", "docker", "--timeout", "15m", target)
		var so, se bytes.Buffer
		cmd.Stdout, cmd.Stderr = &so, &se
		if err := cmd.Run(); err != nil {
			var ee *exec.ExitError
			if !errors.As(err, &ee) {
				return err
			}
			msg := se.String()
			if msg == "" {
				msg = so.String()
			}
			if msg == "" {
				msg = "Trivy failed"
			}
			lines := strings.Split(strings.ReplaceAll(pyx.Strip(msg), "\r\n", "\n"), "\n")
			if lines[len(lines)-1] == "" {
				return errors.New("list index out of range") // IndexError của Python khi chỉ có khoảng trắng
			}
			return errors.New(pyx.Cut(lines[len(lines)-1], 300))
		}
		out := so.Bytes()
		if len(out) == 0 {
			out = []byte("{}")
		}
		v, err := jsonx.Loads(out)
		if err != nil {
			return fmt.Errorf("Trivy output is not JSON: %v", err)
		}
		counts, fixable, items := ParseReport(obj(v), 0)
		keep := items
		if len(keep) > MaxFindings {
			keep = keep[:MaxFindings]
		}
		fs := make([]any, len(keep))
		for i, f := range keep {
			fs[i] = f
		}
		return s.save(a.Name, a.Image, a.ImageID, s.Now().Sub(t0).Seconds(), counts, fixable, fs, "", AllKeys(items))
	}()
	if err != nil {
		if serr := s.save(a.Name, a.Image, a.ImageID, s.Now().Sub(t0).Seconds(), nil, nil, []any{}, pyx.Cut(err.Error(), 300), nil); serr != nil {
			return nil, serr
		}
	}
	return s.Result(a.Name)
}

// keys = _keys(container, sev, fixable_only): {"CVE|gói": mức} của lỗi ở các mức đang báo.
func (s *Service) keys(container string, sev []any, fixableOnly bool) (map[string]string, error) {
	r, err := s.row(container)
	if err != nil || r == nil || r.Str("error") != "" {
		return map[string]string{}, err
	}
	out := map[string]string{}
	for _, k := range rowKeys(r) {
		in := false
		for _, x := range sev {
			if x == any(k.sev) {
				in = true
			}
		}
		if in && (k.fixed || !fixableOnly) {
			out[k.key] = k.sev
		}
	}
	return out, nil
}

// ErrBusy = đang có lượt quét khác ({"busy": True}).
var ErrBusy = errors.New("busy")

// ScanApps = scan_apps(names, force, notify_new): quét lần lượt, MỘT thông báo cho các lỗi mới.
func (s *Service) ScanApps(ctx context.Context, names []string, force, notifyNew bool) (jsonx.Ordered, error) {
	if !s.Installed() {
		return nil, errors.New("Trivy is not installed")
	}
	if !s.lock.TryLock() {
		return jsonx.Ordered{{Key: "busy", Val: true}}, nil
	}
	defer s.lock.Unlock()
	defer s.setState(func(st *state) { st.Running, st.Current, st.Finished = false, "", s.unix() })
	all, err := s.Apps(ctx)
	if err != nil {
		return nil, err
	}
	var apps []App
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	for _, a := range all {
		if len(names) == 0 || want[a.Name] {
			apps = append(apps, a)
		}
	}
	if len(names) == 0 {
		res, err := s.Results(false)
		if err != nil {
			return nil, err
		}
		have := map[string]bool{}
		for _, a := range apps {
			have[a.Name] = true
		}
		var missing []string
		for _, kv := range res {
			if !have[kv.Key] {
				missing = append(missing, kv.Key)
			}
		}
		if err := s.Forget(missing); err != nil {
			return nil, err
		}
	}
	cfg := s.Settings()
	sevs, _ := get(cfg, "severities").([]any)
	fixOnly := pyx.Truthy(get(cfg, "fixable_only"))
	s.setState(func(st *state) {
		st.Running, st.Done, st.Total, st.Started, st.Current = true, 0, len(apps), s.unix(), ""
	})
	news := []any{}
	for _, a := range apps {
		title := a.Title
		if title == "" {
			title = a.Name
		}
		s.setState(func(st *state) { st.Current = title })
		before, err := s.keys(a.Name, sevs, fixOnly)
		if err != nil {
			return nil, err
		}
		after, err := s.ScanOne(ctx, a, force)
		if err != nil {
			return nil, err
		}
		s.setState(func(st *state) { st.Done++ })
		if after != nil && !pyx.Truthy(get(after, "error")) {
			now, err := s.keys(a.Name, sevs, fixOnly)
			if err != nil {
				return nil, err
			}
			accepted := ackKeys(obj(get(s.Acks(), a.Name)))
			bySev := jsonx.Ordered{}
			for _, x := range sevs {
				bySev = bySev.Set(pyx.Str(x), 0)
			}
			n := 0
			for k, sev := range now {
				if _, was := before[k]; was || accepted[k] {
					continue
				}
				n++
				bySev = inc(bySev, sev)
			}
			if n > 0 {
				news = append(news, jsonx.Ordered{{Key: "name", Val: a.Name}, {Key: "title", Val: title}, {Key: "new", Val: n},
					{Key: "by_severity", Val: bySev}})
			}
		}
	}
	if len(news) > 0 && notifyNew {
		s.notifyNews(news)
	}
	return jsonx.Ordered{{Key: "scanned", Val: len(apps)}, {Key: "new", Val: news}}, nil
}

// notifyNews = _notify(news).
func (s *Service) notifyNews(news []any) {
	if s.Notify == nil {
		return
	}
	tr := s.Tr
	if tr == nil {
		tr = func(k string) string { return k }
	}
	var lines []string
	for i, x := range news {
		if i >= 20 {
			break
		}
		n := obj(x)
		var parts []string
		for _, kv := range obj(get(n, "by_severity")) {
			if c, _ := kv.Val.(int); c != 0 {
				parts = append(parts, fmt.Sprintf("%d %s", c, tr("sev_"+kv.Key)))
			}
		}
		p := strings.Join(parts, ", ")
		if p == "" {
			p = pyx.Str(get(n, "new"))
		}
		lines = append(lines, pyx.Str(get(n, "title"))+": "+p)
	}
	title := fmt.Sprintf("%s (%d)", tr("vuln_found"), len(news))
	s.Notify("vuln_found", title, strings.Join(lines, "\n"), jsonx.Ordered{{Key: "vulns", Val: news}})
}

// RunScheduled = run_scheduled(): lịch quét (bật + đã cài).
func (s *Service) RunScheduled(ctx context.Context) {
	if pyx.Truthy(get(s.Settings(), "enabled")) && s.Installed() {
		if _, err := s.ScanApps(ctx, nil, false, true); err != nil {
			slog.Error("scheduled vulnerability scan failed", "err", err)
		}
	}
}

// ScanInBackground = luồng nền của POST /api/vulns/scan.
func (s *Service) ScanInBackground(names []string, force bool) {
	s.jobs.Add(1)
	go func() {
		defer s.jobs.Done()
		if _, err := s.ScanApps(context.Background(), names, force, true); err != nil {
			slog.Error("vulnerability scan failed", "err", err)
		}
	}()
}

// AfterUpdate = after_update(container): quét lại image mới sau khi cập nhật thành công (nếu bật).
func (s *Service) AfterUpdate(container string) {
	cfg := s.Settings()
	if !(pyx.Truthy(get(cfg, "enabled")) && pyx.Truthy(get(cfg, "after_update")) && s.Installed()) {
		return
	}
	s.jobs.Add(1)
	go func() {
		defer s.jobs.Done()
		time.Sleep(s.AfterUpdateDelay)
		if _, err := s.ScanApps(context.Background(), []string{container}, true, true); err != nil {
			slog.Error("vulnerability scan after update failed", "err", err)
		}
	}()
}
