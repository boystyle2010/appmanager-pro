package httpapi

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/boystyle2010/appmanager-pro/go/internal/auth"
	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/users"
)

// bearer = api_tokens.bearer(): Token trong header Authorization ("Bearer …"); "" nếu không có.
func bearer(r *http.Request) string {
	a := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(a) < 7 || !strings.EqualFold(a[:7], "bearer ") {
		return ""
	}
	return strings.TrimSpace(a[7:])
}

// sessionOnly = _session_only(): chỉ phiên đăng nhập web (Token → 403), vai trò vẫn được kiểm tra.
func (s *Server) sessionOnly(w http.ResponseWriter, r *http.Request) (db.Row, bool) {
	if bearer(r) != "" {
		errorJSON(w, 403, "API tokens cannot manage API tokens; sign in on the web page")
		return nil, false
	}
	return s.requireUser(w, r)
}

func rowsToMaps(rows []db.Row) []map[string]any {
	out := make([]map[string]any, len(rows))
	for i, r := range rows {
		out[i] = r
	}
	return out
}

// GET /api/users
func (s *Server) apiUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	list, err := s.db.ListUsers()
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	pub := make([]any, 0, len(list))
	for _, u := range list {
		pub = append(pub, users.Public(u))
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "users", Val: pub}, {Key: "roles", Val: users.Roles}})
}

var userSpec = []fieldSpec{{name: "username", kind: kStr, required: true}, {name: "role", kind: kStr, def: "viewer"},
	{name: "password", kind: kStr, nullable: true, def: nil}, {name: "disabled", kind: kBool, nullable: true, def: nil},
	{name: "new", kind: kBool, def: false}}

// POST /api/users — thêm (new=true, cần mật khẩu) hoặc sửa: vai trò, khoá / mở khoá, đặt lại mật khẩu.
func (s *Server) apiUserSave(w http.ResponseWriter, r *http.Request) {
	meRow, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, userSpec)
	if !ok {
		return
	}
	me := meRow.Str("username")
	all, err := s.db.ListUsers()
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	role := b.str("role")
	password := b.str("password") // nil → ""
	disabled, hasDisabled := b["disabled"].(bool)
	isNew := b.boolean("new")
	fail := func(msg string) { errorJSON(w, 400, msg) }
	if err := users.ValidateRole(role); err != nil {
		fail(err.Error())
		return
	}
	var name string
	var cur db.Row
	if isNew {
		if name, err = users.ValidateUsername(b.str("username")); err != nil {
			fail(err.Error())
			return
		}
		if ex, err := s.db.UserByName(name); err != nil {
			writeHTTPError(w, err)
			return
		} else if ex != nil {
			fail("This user name already exists")
			return
		}
		if len(all) >= users.MaxUsers {
			fail("At most " + strconv.Itoa(users.MaxUsers) + " accounts")
			return
		}
		if password == "" {
			fail("Enter a password for the new account")
			return
		}
	} else {
		if cur, err = s.db.UserByName(b.str("username")); err != nil {
			writeHTTPError(w, err)
			return
		}
		if cur == nil || cur.Str("username") != b.str("username") {
			errorJSON(w, 404, "Account not found")
			return
		}
		name = cur.Str("username")
		demote := roleOf(cur) == "admin" && (role != "admin" || disabled)
		if demote && users.ActiveAdmins(rowsToMaps(all), name) == 0 {
			fail("Keep at least one active administrator")
			return
		}
		if name == me && disabled {
			fail("You cannot disable your own account")
			return
		}
	}
	if password != "" {
		if err := auth.ValidateNewPassword(password); err != nil {
			writeHTTPError(w, err)
			return
		}
	}
	if isNew {
		if err := s.db.CreateUser(name, auth.HashPassword(password), role, me); err != nil {
			writeHTTPError(w, err)
			return
		}
		s.audit(r, me, "user_add", name, role, true)
		u, _ := s.db.UserByName(name)
		writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "user", Val: users.Public(u)}})
		return
	}
	var changes []string
	var fields []db.Field
	if old := roleOf(cur); role != old {
		fields = append(fields, db.Field{Col: "role", Val: role})
		changes = append(changes, "role "+old+" -> "+role)
	}
	if hasDisabled && disabled != (cur.Int("disabled") != 0) {
		v, c := 0, "enabled"
		if disabled {
			v, c = 1, "disabled"
		}
		fields = append(fields, db.Field{Col: "disabled", Val: v})
		changes = append(changes, c)
	}
	if password != "" {
		fields = append(fields, db.Field{Col: "password_hash", Val: auth.HashPassword(password)})
		changes = append(changes, "password reset")
	}
	if len(fields) > 0 {
		if err := s.db.UpdateUserFields(name, fields...); err != nil {
			writeHTTPError(w, err)
			return
		}
		if err := s.auth.RevokeSessions(name); err != nil { // có hiệu lực ngay trên mọi thiết bị của người đó
			writeHTTPError(w, err)
			return
		}
		if name == me {
			s.auth.SetSessionCookie(w, r, name, true) // tự sửa mình: giữ đăng nhập ở thiết bị này
		}
		s.audit(r, me, "user_edit", name, strings.Join(changes, ", "), true)
	}
	u, _ := s.db.UserByName(name)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}, {Key: "user", Val: users.Public(u)},
		{Key: "self_changed", Val: name == me && len(fields) > 0}})
}

var userNameSpec = []fieldSpec{{name: "username", kind: kStr, required: true}}

// POST /api/users/delete
func (s *Server) apiUserDelete(w http.ResponseWriter, r *http.Request) {
	meRow, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, userNameSpec)
	if !ok {
		return
	}
	cur, err := s.db.UserByName(b.str("username"))
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	if cur == nil || cur.Str("username") != b.str("username") {
		errorJSON(w, 404, "Account not found")
		return
	}
	name := cur.Str("username")
	if name == meRow.Str("username") {
		errorJSON(w, 400, "You cannot delete your own account")
		return
	}
	if roleOf(cur) == "admin" {
		all, err := s.db.ListUsers()
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		if users.ActiveAdmins(rowsToMaps(all), name) == 0 {
			errorJSON(w, 400, "Keep at least one active administrator")
			return
		}
	}
	if err := s.db.DeleteUser(name); err != nil {
		writeHTTPError(w, err)
		return
	}
	s.audit(r, meRow.Str("username"), "user_delete", name, roleOf(cur), true)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- Nhật ký hoạt động ----

var errIntParsing = errors.New("int_parsing")

// pyInt đọc số nguyên như Pydantic v2 (lax) từ chuỗi query: bỏ khoảng trắng, dấu +/-, "_" giữa các chữ số, đuôi ".0…".
// Số quá lớn được giữ ở ±1e18 (chỉ dùng để kẹp giới hạn).
func pyInt(s string) (int64, error) {
	s = strings.TrimFunc(s, pyIsSpace)
	if i := strings.IndexByte(s, '.'); i >= 0 {
		frac := s[i+1:]
		if frac == "" || strings.Trim(frac, "0") != "" {
			return 0, errIntParsing
		}
		s = s[:i]
	}
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	if s == "" || s[0] == '_' || s[len(s)-1] == '_' || strings.Contains(s, "__") {
		return 0, errIntParsing
	}
	var n int64
	for _, c := range s {
		if c == '_' {
			continue
		}
		if c < '0' || c > '9' {
			return 0, errIntParsing
		}
		if n < 1e17 {
			n = n*10 + int64(c-'0')
		} else {
			n = 1e18
		}
	}
	if neg {
		n = -n
	}
	return n, nil
}

// pyIsSpace = str.isspace() của Python (thêm \x1c–\x1f so với unicode.IsSpace).
func pyIsSpace(r rune) bool { return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f) }

var auditCols = []string{"id", "ts", "username", "ip", "action", "target", "detail", "ok"}

// GET /api/audit?limit=&user= — nhật ký hoạt động (Quản trị). user = chỉ hành động của một người.
func (s *Server) apiAudit(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	limit := int64(200)
	if v, ok := queryLast(r, "limit"); ok {
		n, err := pyInt(v)
		if err != nil {
			validationError(w, []any{verr("int_parsing", []any{"query", "limit"}, "Input should be a valid integer, unable to parse string as an integer", v)})
			return
		}
		limit = n
	}
	limit = max(1, min(1000, limit))
	user, _ := queryLast(r, "user")
	user = strings.TrimFunc(user, pyIsSpace)
	if rs := []rune(user); len(rs) > 80 {
		user = string(rs[:80])
	}
	rows, err := s.db.AuditLog(int(limit), user)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	items := make([]any, 0, len(rows))
	for _, row := range rows {
		o := jsonx.Ordered{}
		seen := map[string]bool{}
		for _, c := range auditCols {
			if v, ok := row[c]; ok {
				o = append(o, jsonx.KV{Key: c, Val: v})
				seen[c] = true
			}
		}
		var extra []string
		for k := range row {
			if !seen[k] {
				extra = append(extra, k)
			}
		}
		sort.Strings(extra)
		for _, k := range extra {
			o = append(o, jsonx.KV{Key: k, Val: row[k]})
		}
		items = append(items, o)
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// queryLast: giá trị cuối của tham số (Starlette lấy giá trị cuối), ok = có tham số.
func queryLast(r *http.Request, k string) (string, bool) {
	vs, ok := r.URL.Query()[k]
	if !ok || len(vs) == 0 {
		return "", false
	}
	return vs[len(vs)-1], true
}
