// Package vulnscan = app/core/vulnscan.py: quét lỗ hổng image từng app bằng Trivy (tuỳ chọn, mặc định TẮT).
//
// Binary `<data>/trivy/trivy`, cơ sở dữ liệu `<data>/trivy/cache`. amd64 / arm64: chép binary từ image `aquasec/trivy`
// (biến `TRIVY_IMAGE`); armv7: tải bản Linux-ARM từ GitHub Releases + kiểm SHA-256. Quét `trivy image --image-src docker
// <image ID>` lần lượt (khoá), bỏ qua image đã quét trong 24 giờ; kết quả bảng `vuln_scans`; sự kiện `vuln_found` chỉ
// báo lỗi MỚI; lỗi đã "chấp nhận" (setting `vuln_ack`) không báo lại.
package vulnscan

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// Severities theo thứ tự nặng → nhẹ.
var Severities = []string{"CRITICAL", "HIGH", "MEDIUM", "LOW", "UNKNOWN"}

const (
	Setting     = "vuln_settings"
	InfoSetting = "vuln_trivy"
	AckSetting  = "vuln_ack"
	MaxFindings = 500
	RescanAfter = 24 * 3600
)

func defaults() jsonx.Ordered {
	return jsonx.Ordered{{Key: "enabled", Val: false}, {Key: "schedule", Val: "daily"}, {Key: "time", Val: "04:40"},
		{Key: "weekday", Val: 6}, {Key: "after_update", Val: true}, {Key: "severities", Val: []any{"CRITICAL", "HIGH"}},
		{Key: "fixable_only", Val: false}, {Key: "card_badge", Val: true}}
}

// App là phần của một app mà việc quét cần (từ list_all_apps).
type App struct {
	Name, Title, Image, ImageID string
}

// Service giữ trạng thái quét / cài trong bộ nhớ (state của module Python).
type Service struct {
	DB      *db.DB
	Docker  *docker.Client
	Dir     string // <data>/trivy
	Apps    func(ctx context.Context) ([]App, error)
	Notify  func(event, title, body string, data jsonx.Ordered)
	Tr      func(key string) string
	Now     func() time.Time
	Getenv  func(string) string
	Machine func() string
	// AfterUpdateDelay: chờ trước khi quét lại sau cập nhật (Python: 5 s).
	AfterUpdateDelay time.Duration

	mu    sync.Mutex // state
	state state
	lock  sync.Mutex // _lock: 1 lượt quét
	jobs  sync.WaitGroup
}

type state struct {
	Running                   bool
	Current                   string
	Done, Total               int
	Started, Finished         int64
	Installing                bool
	InstallError, InstallStep string
}

// New tạo dịch vụ (dataDir = APP_DATA_DIR).
func New(d *db.DB, dc *docker.Client, dataDir string) *Service {
	return &Service{DB: d, Docker: dc, Dir: filepath.Join(dataDir, "trivy"), Now: time.Now, Getenv: os.Getenv,
		Machine: machine, AfterUpdateDelay: 5 * time.Second}
}

func (s *Service) bin() string   { return filepath.Join(s.Dir, "trivy") }
func (s *Service) cache() string { return filepath.Join(s.Dir, "cache") }
func (s *Service) unix() int64   { return s.Now().Unix() }

// State = dict(state).
func (s *Service) State() jsonx.Ordered {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state
	return jsonx.Ordered{{Key: "running", Val: st.Running}, {Key: "current", Val: st.Current}, {Key: "done", Val: st.Done},
		{Key: "total", Val: st.Total}, {Key: "started", Val: st.Started}, {Key: "finished", Val: st.Finished},
		{Key: "installing", Val: st.Installing}, {Key: "install_error", Val: st.InstallError}, {Key: "install_step", Val: st.InstallStep}}
}

func (s *Service) setState(f func(*state)) {
	s.mu.Lock()
	f(&s.state)
	s.mu.Unlock()
}

// Running / Installing (đọc nhanh cho route).
func (s *Service) Running() bool    { s.mu.Lock(); defer s.mu.Unlock(); return s.state.Running }
func (s *Service) Installing() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.state.Installing }

func validSev(v any) bool {
	x, ok := v.(string)
	if !ok {
		return false
	}
	for _, s := range Severities {
		if x == s {
			return true
		}
	}
	return false
}

// iter = duyệt như `for s in x` của Python (danh sách: phần tử; chuỗi: từng ký tự; object: khoá).
func iter(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	case string:
		out := []any{}
		for _, r := range x {
			out = append(out, string(r))
		}
		return out
	case jsonx.Ordered:
		out := []any{}
		for _, kv := range x {
			out = append(out, kv.Key)
		}
		return out
	}
	return nil
}

// Settings = settings(): mặc định + giá trị đã lưu (khoá lạ giữ lại), severities lọc.
func (s *Service) Settings() jsonx.Ordered {
	out := defaults()
	if v, err := jsonx.Loads([]byte(s.DB.GetSetting(Setting, "{}"))); err == nil {
		if o, ok := v.(jsonx.Ordered); ok {
			for _, kv := range o {
				out = out.Set(kv.Key, kv.Val)
			}
		}
	}
	sevs := []any{}
	if v, _ := out.Get("severities"); pyx.Truthy(v) {
		for _, x := range iter(v) {
			if validSev(x) {
				sevs = append(sevs, x)
			}
		}
	}
	if len(sevs) == 0 {
		sevs = []any{"CRITICAL", "HIGH"}
	}
	return out.Set("severities", sevs)
}

var timeRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Patch = các trường của VulnSettingsPayload có giá trị (model_dump(exclude_none=True)).
type Patch struct {
	Enabled, AfterUpdate, FixableOnly, CardBadge *bool
	Schedule, Time                               *string
	Weekday                                      *int64
	Severities                                   []string
	HasSeverities                                bool
}

// ErrNoSeverity = ValueError("Choose at least one severity").
type ErrNoSeverity struct{}

func (ErrNoSeverity) Error() string { return "Choose at least one severity" }

// SaveSettings = save_settings(data).
func (s *Service) SaveSettings(p Patch) (jsonx.Ordered, error) {
	cur := s.Settings()
	if p.Enabled != nil {
		cur = cur.Set("enabled", *p.Enabled)
	}
	if p.Schedule != nil && (*p.Schedule == "daily" || *p.Schedule == "weekly" || *p.Schedule == "manual") {
		cur = cur.Set("schedule", *p.Schedule)
	}
	if p.Time != nil && timeRe.MatchString(*p.Time) {
		cur = cur.Set("time", *p.Time)
	}
	if p.Weekday != nil {
		cur = cur.Set("weekday", max(0, min(6, *p.Weekday)))
	}
	for _, f := range []struct {
		k string
		v *bool
	}{{"after_update", p.AfterUpdate}, {"fixable_only", p.FixableOnly}, {"card_badge", p.CardBadge}} {
		if f.v != nil {
			cur = cur.Set(f.k, *f.v)
		}
	}
	if p.HasSeverities {
		sev := []any{}
		for _, x := range p.Severities {
			if validSev(x) {
				sev = append(sev, x)
			}
		}
		if len(sev) == 0 {
			return nil, ErrNoSeverity{}
		}
		cur = cur.Set("severities", sev)
	}
	txt, _ := jsonx.Dumps(cur, jsonx.Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "})
	if err := s.DB.SetSetting(Setting, txt); err != nil {
		return nil, err
	}
	return cur, nil
}

func machine() string {
	var u syscall.Utsname
	if syscall.Uname(&u) != nil {
		return ""
	}
	b := make([]byte, 0, len(u.Machine))
	for _, c := range u.Machine {
		if c == 0 {
			break
		}
		b = append(b, byte(c))
	}
	return string(b)
}

// Arch = _arch(): amd64 / arm64 / arm (armv6 / armv7) / tên máy khác.
func (s *Service) Arch() string {
	m := strings.ToLower(s.Machine())
	switch {
	case m == "x86_64" || m == "amd64":
		return "amd64"
	case m == "aarch64" || m == "arm64":
		return "arm64"
	case strings.HasPrefix(m, "armv7") || strings.HasPrefix(m, "armv6") || m == "armhf":
		return "arm"
	}
	return m
}

// Installed = installed(): có file binary chạy được.
func (s *Service) Installed() bool {
	fi, err := os.Stat(s.bin())
	return err == nil && fi.Mode().IsRegular() && syscall.Access(s.bin(), 1) == nil
}

// TrivyInfo = trivy_info().
func (s *Service) TrivyInfo() jsonx.Ordered {
	info := jsonx.Ordered{}
	if v, err := jsonx.Loads([]byte(s.DB.GetSetting(InfoSetting, "{}"))); err == nil {
		if o, ok := v.(jsonx.Ordered); ok { // FIX-18: giá trị không phải object → coi như rỗng (Python lỗi 500)
			info = o
		}
	}
	inst := s.Installed()
	info = info.Set("installed", inst).Set("arch", s.Arch())
	if inst {
		size := int64(0)
		if fi, err := os.Stat(s.bin()); err == nil {
			size = fi.Size()
			ok := true
			_ = filepath.WalkDir(s.cache(), func(p string, d os.DirEntry, err error) error {
				if err != nil {
					if p == s.cache() && os.IsNotExist(err) {
						return filepath.SkipAll
					}
					ok = false
					return filepath.SkipAll
				}
				if d.Type().IsRegular() {
					if fi, e := d.Info(); e == nil {
						size += fi.Size()
					}
				}
				return nil
			})
			if ok {
				info = info.Set("size", size)
			}
		}
	}
	return info
}

// Summary = summary().
func (s *Service) Summary() (jsonx.Ordered, error) {
	res, err := s.Results(false)
	if err != nil {
		return nil, err
	}
	return jsonx.Ordered{{Key: "settings", Val: s.Settings()}, {Key: "trivy", Val: s.TrivyInfo()}, {Key: "state", Val: s.State()},
		{Key: "apps", Val: res}}, nil
}

// Wait chờ các việc nền (test).
func (s *Service) Wait() { s.jobs.Wait() }
