package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/users"
)

// Hằng số giống auth.py.
const (
	CookieName        = "amp_session"
	SessionShortAge   = 12 * time.Hour      // không "Ghi nhớ đăng nhập"
	SessionLongAge    = 30 * 24 * time.Hour // "Ghi nhớ đăng nhập"
	MaxFailedAttempts = 5
	LockoutSeconds    = 15 * 60 // khoá IP 15 phút khi sai 5 lần
	sessionSalt       = "appmanager-pro-auth"
)

// Service gom phần xác thực cần database.
type Service struct {
	DB      *db.DB
	Proxies *Proxies
	Now     func() time.Time // đồng hồ (test thay được)

	gates sync.Map // ip → *sync.Mutex, giữ xuyên suốt một lần thử
}

// New tạo Service.
func New(d *db.DB, p *Proxies) *Service { return &Service{DB: d, Proxies: p, Now: time.Now} }

// HTTPError mang mã trạng thái + câu lỗi (`detail`) như HTTPException của FastAPI.
type HTTPError struct {
	Status int
	Detail string
	Header http.Header
}

func (e *HTTPError) Error() string { return e.Detail }

// Errf tạo HTTPError.
func Errf(status int, detail string) *HTTPError { return &HTTPError{Status: status, Detail: detail} }

// ---- Khoá IP (lưu bền vững trong bảng login_attempts) ----

// IPLocked = is_ip_locked(): số giây còn bị khoá (0 = không khoá).
func (s *Service) IPLocked(ip string) int {
	n, first, err := s.DB.CountRecentFailures(ip, LockoutSeconds)
	if err != nil || n < MaxFailedAttempts {
		return 0
	}
	now := float64(s.Now().UnixNano()) / 1e9
	rem := int(LockoutSeconds - (now - first))
	if rem < 1 {
		rem = 1
	}
	return rem
}

// LockIP giữ khoá của một IP từ lúc kiểm tra đến lúc ghi nhận (kể cả lúc băm).
// Request song song cùng IP phải chờ, nên không cùng lọt qua cửa khi số lần sai chưa được ghi.
// unlock luôn phải được gọi. rem > 0 nghĩa là IP đang bị khoá.
func (s *Service) LockIP(ip string) (rem int, unlock func()) {
	if ip == "" {
		ip = "-"
	}
	v, _ := s.gates.LoadOrStore(ip, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return s.IPLocked(ip), mu.Unlock
}
func (s *Service) RecordFailedAttempt(ip string) { s.DB.AddLoginFailure(ip) }
func (s *Service) ClearFailedAttempts(ip string) { s.DB.ClearLoginFailures(ip) }

// ---- Phiên ----

func (s *Service) secret() string { return s.DB.GetSetting("session_secret", "") }

// SessionUser = session_user(): bản ghi người dùng của cookie phiên (nil nếu phiên sai / hết hạn / tài khoản bị khoá /
// phiên đã bị thu hồi bằng session_ver).
func (s *Service) SessionUser(token string) db.Row {
	if token == "" {
		return nil
	}
	if ok, _ := s.DB.HasAdminUser(); !ok {
		return nil
	}
	raw, err := UnsignTimed(s.secret(), sessionSalt, token, SessionLongAge, s.Now())
	if err != nil {
		return nil
	}
	var data map[string]any
	if json.Unmarshal(raw, &data) != nil {
		return nil
	}
	username, _ := data["u"].(string)
	if username == "" {
		return nil
	}
	u, err := s.DB.UserByName(username)
	if err != nil || u == nil || u.Str("username") != username || u.Int("disabled") != 0 {
		return nil
	}
	if verOr1(data["v"]) != verOr1(u["session_ver"]) { // đổi vai trò / mật khẩu / bị khoá → phiên cũ hết hiệu lực
		return nil
	}
	return u
}

// verOr1 = int(x or 1) của Python.
func verOr1(v any) int64 {
	switch x := v.(type) {
	case float64:
		if x != 0 {
			return int64(x)
		}
	case int64:
		if x != 0 {
			return x
		}
	case bool:
		if x {
			return 1
		}
	case string:
		if x != "" {
			var n int64
			for _, c := range x {
				if c < '0' || c > '9' {
					return -1
				}
				n = n*10 + int64(c-'0')
			}
			return n
		}
	}
	return 1
}

// CurrentUser = get_current_user_optional(): tên người dùng của cookie phiên ("" nếu không có).
func (s *Service) CurrentUser(r *http.Request) string {
	c, err := r.Cookie(CookieName)
	if err != nil {
		return ""
	}
	if u := s.SessionUser(c.Value); u != nil {
		return u.Str("username")
	}
	return ""
}

// SetSessionCookie = set_session_cookie(): payload {"u","r","v"} (thứ tự như Python), HttpOnly, SameSite=Lax, Secure khi HTTPS.
func (s *Service) SetSessionCookie(w http.ResponseWriter, r *http.Request, username string, remember bool) {
	maxAge := SessionShortAge
	if remember {
		maxAge = SessionLongAge
	}
	ver := int64(1)
	if u, _ := s.DB.UserByName(username); u != nil {
		ver = verOr1(u["session_ver"])
	}
	payload, _ := jsonx.Dumps(jsonx.Ordered{{Key: "u", Val: username}, {Key: "r", Val: remember}, {Key: "v", Val: ver}},
		jsonx.Options{ItemSep: ",", KeySep: ":"})
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: SignTimed(s.secret(), sessionSalt, []byte(payload), s.Now()),
		MaxAge: int(maxAge / time.Second), HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: IsHTTPS(r), Path: "/",
	})
}

// ClearSessionCookie = clear_session_cookie().
func ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", MaxAge: -1, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Expires: time.Unix(0, 0)})
}

// RevokeSessions = revoke_sessions(): đăng xuất mọi thiết bị của MỘT người.
func (s *Service) RevokeSessions(username string) error {
	u, err := s.DB.UserByName(username)
	if err != nil || u == nil {
		return err
	}
	err = s.DB.UpdateUserFields(u.Str("username"), db.Field{Col: "session_ver", Val: verOr1(u["session_ver"]) + 1})
	if errors.Is(err, db.ErrNoUser) { // vừa bị xoá: không còn phiên nào để thu hồi
		return nil
	}
	return err
}

// ---- 2FA khi đăng nhập ----

// CheckSecondFactor = check_second_factor(): mã TOTP 6 số (lưu bước đã dùng) hoặc mã dự phòng (dùng 1 lần).
func (s *Service) CheckSecondFactor(u db.Row, code string) bool {
	code = strings.TrimSpace(code)
	if code == "" {
		return false
	}
	digits := onlyDigits(code)
	if len(digits) == TOTPDigits && len(strings.ReplaceAll(code, " ", "")) == TOTPDigits {
		step := VerifyTOTP(u.Str("totp_secret"), digits, u.Int("totp_last_step"), s.Now())
		if step > 0 {
			s.DB.UpdateUserFields(u.Str("username"), db.Field{Col: "totp_last_step", Val: step})
			return true
		}
		return false
	}
	rest, ok := takeBackupCode(u.Str("backup_codes"), code)
	if ok {
		s.DB.UpdateUserFields(u.Str("username"), db.Field{Col: "backup_codes", Val: rest})
	}
	return ok
}

// ---- Quản trị đầu tiên ----

// ErrAdminExists = "Admin already configured".
var ErrAdminExists = Errf(400, "Admin already configured")

// SetupFirstAdmin = setup_first_admin(): chỉ khi chưa có tài khoản nào. Trả tên đã chuẩn hoá.
func (s *Service) SetupFirstAdmin(username, password string) (string, error) {
	if ok, _ := s.DB.HasAdminUser(); ok {
		return "", ErrAdminExists
	}
	username = strings.TrimSpace(username)
	if len([]rune(username)) < 3 || len([]rune(password)) < 8 {
		return "", Errf(400, "Username must be at least 3 chars and password at least 8 chars")
	}
	// FIX-04: bản Python cho Quản trị đầu tiên MỌI tên ≥ 3 ký tự (khoảng trắng, "<", tên bắt đầu "token:" — trùng với
	// cách ghi người dùng của API Token trong nhật ký). Bản Go dùng đúng quy tắc tên như khi Quản trị tạo tài khoản.
	if _, err := users.ValidateUsername(username); err != nil {
		return "", Errf(400, err.Error())
	}
	ok, err := s.DB.CreateFirstAdmin(username, HashPassword(password))
	if err != nil {
		return "", err
	}
	if !ok { // có người vừa tạo trước (yêu cầu song song)
		return "", ErrAdminExists
	}
	return username, nil
}

// AsHTTPError chuyển lỗi thường thành HTTPError 500.
func AsHTTPError(err error) *HTTPError {
	var he *HTTPError
	if errors.As(err, &he) {
		return he
	}
	return Errf(500, "Internal Server Error")
}

// ValidateNewPassword = validate_new_password(): ít nhất 8 ký tự (đếm ký tự như len() của Python, không đếm byte).
func ValidateNewPassword(password string) error {
	if utf8.RuneCountInString(password) < 8 {
		return Errf(400, "Password must be at least 8 characters")
	}
	return nil
}
