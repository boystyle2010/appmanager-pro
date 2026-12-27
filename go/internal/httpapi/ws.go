package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/boystyle2010/appmanager-pro/go/internal/auth"
	"github.com/boystyle2010/appmanager-pro/go/internal/logs"
	"github.com/boystyle2010/appmanager-pro/go/internal/monitor"
	"github.com/boystyle2010/appmanager-pro/go/internal/users"
)

// isWebSocket = yêu cầu nâng cấp WebSocket (Starlette chỉ khớp route WebSocket với yêu cầu loại này;
// GET thường tới /ws/… → 404 như bản Python).
func isWebSocket(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") &&
		strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade")
}

// wsRoutes: route WebSocket (mux riêng để không lẫn vào bảng 404 / 405 của API HTTP).
func (s *Server) wsRoutes() {
	s.ws = http.NewServeMux()
	s.ws.HandleFunc("GET /ws/logs/{container_id}", s.wsLogs)
	s.ws.HandleFunc("GET /ws/task-manager", s.wsTaskManager)
	s.ws.HandleFunc("GET /ws/update/{container_name}", s.wsUpdateApp)
	s.ws.HandleFunc("GET /ws/update-all", s.wsUpdateAll)
	s.ws.HandleFunc("GET /ws/deploy", s.wsDeploy)
}

// wsAccept = verify_websocket_user() + accept(): sai Origin / chưa đăng nhập → đóng mã 4401; đăng nhập nhưng vai trò
// không được dùng → 4403 (giao diện không đẩy về trang đăng nhập). Trả conn nil khi đã đóng.
func (s *Server) wsAccept(w http.ResponseWriter, r *http.Request) (*websocket.Conn, string) {
	user, denied := "", false
	if s.proxies.OriginAllowed(r) {
		if c, err := r.Cookie(auth.CookieName); err == nil {
			if u := s.auth.SessionUser(c.Value); u != nil {
				if users.RoleAllows(roleOf(u), "GET", r.URL.Path) {
					user = u.Str("username")
				} else {
					denied = true
				}
			}
		}
	}
	// Kiểm Origin ở trên (origin_allowed, gồm ALLOWED_ORIGINS / proxy tin cậy) nên thư viện không kiểm lại.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return nil, ""
	}
	if user == "" {
		code := websocket.StatusCode(4401)
		if denied {
			code = 4403
		}
		conn.Close(code, "")
		return nil, ""
	}
	return conn, user
}

// /ws/logs/{container_id} — log trực tiếp: 150 dòng cuối rồi theo dõi; container dừng → đóng.
func (s *Server) wsLogs(w http.ResponseWriter, r *http.Request) {
	conn, _ := s.wsAccept(w, r)
	if conn == nil {
		return
	}
	defer conn.CloseNow()
	// Phát hiện trình duyệt đóng kết nối ngay cả khi container không in log nào
	ctx := conn.CloseRead(context.Background())
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Hàng đợi tối đa 2000 đoạn: quá thì bỏ đoạn mới (như bản Python) để không tốn RAM khi trình duyệt chậm
	// (và tối đa 8 MB: một đoạn có thể dài tới 64 KB — FIX-50)
	queue := make(chan string, 2001)
	var queued atomic.Int64
	done := make(chan struct{})
	go func() {
		defer close(done)
		id := r.PathValue("container_id")
		st, err := logs.Follow(ctx, s.docker, id)
		if err != nil {
			if ctx.Err() == nil {
				queue <- "\n[AppManager Pro] Stream closed: " + err.Error() + "\n"
			}
			return
		}
		defer st.Close()
		for {
			b, err := st.Next()
			if len(b) > 0 && queued.Load() < 8<<20 {
				line := logs.DecodeReplace(b)
				queued.Add(int64(len(line)))
				select {
				case queue <- line:
				default:
					queued.Add(-int64(len(line)))
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) && ctx.Err() == nil {
					select {
					case queue <- "\n[AppManager Pro] Stream closed: " + err.Error() + "\n":
					default:
					}
				}
				return
			}
		}
	}()
	send := func(line string) bool {
		queued.Add(-int64(len(line)))
		return conn.Write(ctx, websocket.MessageText, []byte(line)) == nil
	}
	for {
		select {
		case line := <-queue:
			if !send(line) {
				return
			}
		case <-done:
			for { // gửi nốt phần còn trong hàng đợi rồi đóng bình thường
				select {
				case line := <-queue:
					if !send(line) {
						return
					}
				default:
					conn.Close(websocket.StatusNormalClosure, "")
					return
				}
			}
		case <-ctx.Done():
			return
		}
	}
}

// /ws/task-manager — ảnh chụp CPU / RAM / mạng / ổ đĩa mọi container, 2 giây / lần.
func (s *Server) wsTaskManager(w http.ResponseWriter, r *http.Request) {
	conn, _ := s.wsAccept(w, r)
	if conn == nil {
		return
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(context.Background())
	for {
		snap, err := monitor.Snapshot(ctx, s.docker, s.apps)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("task manager snapshot", "err", err)
				conn.Close(websocket.StatusNormalClosure, "")
			}
			return
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false) // như send_json của Starlette (json.dumps không đổi < > &)
		if enc.Encode(snap) != nil || conn.Write(ctx, websocket.MessageText, bytes.TrimRight(buf.Bytes(), "\n")) != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}
