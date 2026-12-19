// Package servers = app/core/servers.py: quản lý nhiều máy chủ (máy chính gọi REST API của AppManager máy phụ
// bằng API Token). Token lưu trong database của máy chính (cần để gọi) và không bao giờ trả về trình duyệt.
package servers

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/netx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

const (
	Setting      = "remote_servers"
	WatchSetting = "servers_down"
	MaxServers   = 20
	// FailsBeforeAlert: 2 lần lỗi liền (job chạy mỗi 3 phút) -> tránh báo nhầm khi mạng chập chờn.
	FailsBeforeAlert = 2
	WatchEvery       = 3 * time.Minute
	WatchFirst       = 45 * time.Second
)

var minVersion = [3]int{0, 17, 0}

// AppFields = APP_FIELDS: trường của app máy phụ trả về trình duyệt.
var AppFields = []string{"name", "title", "icon", "status", "version", "remote_version", "has_update", "can_update", "is_self",
	"manage", "source", "image", "image_tag", "uptime", "auto_update", "is_skipped"}

// Error = RemoteError(message, status) và cả ValueError khi kiểm tra dữ liệu nhập (Status 400).
type Error struct {
	Msg    string
	Status int
}

func (e *Error) Error() string { return e.Msg }

func valueErr(msg string) *Error { return &Error{msg, 400} }

// Server là một máy phụ đã lưu.
type Server struct {
	ID, Name, URL, Token string
	Verify               bool
	Created              any // giữ nguyên giá trị đã lưu (thường là số thực time.time())
}

// Service giữ trạng thái trong bộ nhớ (_STATUS, _FAILS) như module Python.
type Service struct {
	DB     *db.DB
	Net    *netx.Net
	Now    func() time.Time
	Notify func(event, title, body string, data jsonx.Ordered)
	Tr     func(key string) string

	mu     sync.Mutex // _LOCK (sửa danh sách)
	smu    sync.Mutex // _STATUS, _FAILS
	status map[string]jsonx.Ordered
	fails  map[string]int
	wmu    sync.Mutex // max_instances=1 của job theo dõi
}

// New tạo dịch vụ.
func New(d *db.DB, n *netx.Net) *Service {
	return &Service{DB: d, Net: n, Now: time.Now, status: map[string]jsonx.Ordered{}, fails: map[string]int{}}
}

func (s *Service) now() float64 { return float64(s.Now().UnixNano()) / 1e9 }

func str(o jsonx.Ordered, k string) string {
	v, _ := o.Get(k)
	x, _ := v.(string)
	return x
}

// load = _load(). Phần tử sai kiểu (không phải object có id / name / url dạng chuỗi) bị bỏ qua (FIX-17: bản
// Python lỗi 500 ở mọi trang Máy chủ).
func (s *Service) load() []Server {
	v, err := jsonx.Loads([]byte(s.DB.GetSetting(Setting, "[]")))
	list, ok := v.([]any)
	if err != nil || !ok {
		return nil
	}
	var out []Server
	for _, it := range list {
		o, ok := it.(jsonx.Ordered)
		if !ok {
			continue
		}
		id, ok1 := mustStr(o, "id")
		name, ok2 := mustStr(o, "name")
		u, ok3 := mustStr(o, "url")
		if !ok1 || !ok2 || !ok3 {
			continue
		}
		sv := Server{ID: id, Name: name, URL: u, Token: str(o, "token"), Verify: true, Created: 0}
		if t, ok := o.Get("token"); ok && t != nil {
			sv.Token = pyx.Str(t)
		}
		if vt, ok := o.Get("verify_tls"); ok {
			sv.Verify = pyx.Truthy(vt)
		}
		if c, ok := o.Get("created"); ok {
			sv.Created = c
		}
		out = append(out, sv)
	}
	return out
}

func mustStr(o jsonx.Ordered, k string) (string, bool) {
	v, ok := o.Get(k)
	x, ok2 := v.(string)
	return x, ok && ok2
}

func (sv Server) ordered() jsonx.Ordered {
	return jsonx.Ordered{{Key: "id", Val: sv.ID}, {Key: "name", Val: sv.Name}, {Key: "url", Val: sv.URL},
		{Key: "token", Val: sv.Token}, {Key: "verify_tls", Val: sv.Verify}, {Key: "created", Val: sv.Created}}
}

func (s *Service) save(items []Server) {
	arr := make([]any, len(items))
	for i, it := range items {
		arr[i] = it.ordered()
	}
	txt, _ := jsonx.Dumps(arr, jsonx.Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "})
	_ = s.DB.SetSetting(Setting, txt)
}

// Status = _STATUS.get(id, {}).
func (s *Service) Status(id string) jsonx.Ordered {
	s.smu.Lock()
	defer s.smu.Unlock()
	if st, ok := s.status[id]; ok {
		return st
	}
	return jsonx.Ordered{}
}

func (s *Service) dropStatus(id string) {
	s.smu.Lock()
	delete(s.status, id)
	s.smu.Unlock()
}

// Public = public(): không có Token (chỉ gợi ý 8 ký tự đầu + 4 cuối).
func (s *Service) Public(sv Server) jsonx.Ordered {
	hint := ""
	if n := utf8.RuneCountInString(sv.Token); n > 12 {
		r := []rune(sv.Token)
		hint = string(r[:8]) + "…" + string(r[n-4:])
	}
	return jsonx.Ordered{
		{Key: "id", Val: sv.ID}, {Key: "name", Val: sv.Name}, {Key: "url", Val: sv.URL}, {Key: "verify_tls", Val: sv.Verify},
		{Key: "has_token", Val: sv.Token != ""}, {Key: "token_hint", Val: hint}, {Key: "created", Val: sv.Created},
		{Key: "https", Val: strings.HasPrefix(sv.URL, "https://")}, {Key: "status", Val: s.Status(sv.ID)},
	}
}

// List = list_servers().
func (s *Service) List() []any {
	out := []any{}
	for _, sv := range s.load() {
		out = append(out, s.Public(sv))
	}
	return out
}

// Get = get(id): lỗi 404 "Server not found".
func (s *Service) Get(id string) (Server, *Error) {
	for _, sv := range s.load() {
		if sv.ID == id {
			return sv, nil
		}
	}
	return Server{}, &Error{"Server not found", 404}
}

// NormalizeURL = normalize_url().
func NormalizeURL(raw string) (string, *Error) {
	u := strings.TrimRight(pyx.Strip(raw), "/")
	if u != "" && !strings.Contains(u, "://") {
		u = "http://" + u
	}
	p := pyx.URLParse(u)
	if p.Err != "" {
		return "", valueErr(p.Err)
	}
	if (p.Scheme != "http" && p.Scheme != "https") || p.Hostname == "" {
		return "", valueErr("Enter the address of the other AppManager, e.g. http://192.168.1.20:8098")
	}
	user, pw := "", ""
	if i := strings.LastIndexByte(p.Netloc, '@'); i >= 0 {
		user, pw, _ = strings.Cut(p.Netloc[:i], ":")
	}
	if p.Query != "" || p.Fragment != "" || user != "" || pw != "" {
		return "", valueErr("The address must not contain a user name, password, ? or #")
	}
	return strings.TrimRight(p.Scheme+"://"+p.Netloc+p.Path, "/"), nil
}

// collapseSpace = re.sub(r"\s+", " ", x.strip()).
func collapseSpace(x string) string {
	var b strings.Builder
	space := false
	for _, r := range pyx.Strip(x) {
		if pyx.IsSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

func newID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Input = ServerPayload.
type Input struct {
	ID, Name, URL, Token string
	Verify               bool
}

// Build = build(data, existing): kiểm tra dữ liệu nhập; Token để trống khi sửa = giữ Token cũ.
func (s *Service) Build(in Input, existing *Server) (Server, *Error) {
	name := collapseSpace(in.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 40 {
		return Server{}, valueErr("Name must be 1-40 characters")
	}
	u, err := NormalizeURL(in.URL)
	if err != nil {
		return Server{}, err
	}
	token := pyx.Strip(in.Token)
	if token == "" && existing != nil {
		token = existing.Token
	}
	if !strings.HasPrefix(token, "amp_") || utf8.RuneCountInString(token) > 100 {
		return Server{}, valueErr("Paste an API Token created on the other AppManager (Settings → API Token), it starts with amp_")
	}
	sv := Server{ID: newID(), Name: name, URL: u, Token: token, Verify: in.Verify, Created: jsonx.PyFloat(s.now())}
	if existing != nil {
		if existing.ID != "" {
			sv.ID = existing.ID
		}
		if pyx.Truthy(existing.Created) {
			sv.Created = existing.Created
		}
	}
	return sv, nil
}

// Upsert = upsert(): thêm / sửa (tên không trùng — không phân biệt hoa thường —, địa chỉ không trùng, tối đa 20).
func (s *Service) Upsert(in Input) (Server, *Error) {
	s.mu.Lock()
	items := s.load()
	var existing *Server
	if in.ID != "" {
		for i := range items {
			if items[i].ID == in.ID {
				existing = &items[i]
				break
			}
		}
		if existing == nil {
			s.mu.Unlock()
			return Server{}, valueErr("Server not found")
		}
	}
	rec, err := s.Build(in, existing)
	if err != nil {
		s.mu.Unlock()
		return Server{}, err
	}
	for _, x := range items {
		if x.ID == rec.ID {
			continue
		}
		if strings.ToLower(x.Name) == strings.ToLower(rec.Name) {
			s.mu.Unlock()
			return Server{}, valueErr("A server with this name already exists")
		}
	}
	for _, x := range items {
		if x.ID != rec.ID && x.URL == rec.URL {
			s.mu.Unlock()
			return Server{}, valueErr("This address is already added")
		}
	}
	if existing == nil && len(items) >= MaxServers {
		s.mu.Unlock()
		return Server{}, valueErr("At most 20 servers")
	}
	var out []Server
	if existing == nil {
		for _, x := range items {
			if x.ID != rec.ID {
				out = append(out, x)
			}
		}
		out = append(out, rec)
	} else {
		for _, x := range items {
			if x.ID == rec.ID {
				x = rec
			}
			out = append(out, x)
		}
	}
	s.save(out)
	s.mu.Unlock()
	s.dropStatus(rec.ID)
	return rec, nil
}

// Delete = delete(id): trả máy đã xoá (nil = không có).
func (s *Service) Delete(id string) *Server {
	s.mu.Lock()
	items := s.load()
	var rec *Server
	var keep []Server
	for i := range items {
		if items[i].ID == id {
			if rec == nil {
				r := items[i]
				rec = &r
			}
			continue
		}
		keep = append(keep, items[i])
	}
	if rec != nil {
		s.save(keep)
	}
	s.mu.Unlock()
	s.dropStatus(id)
	return rec
}
