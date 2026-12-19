package httpapi

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
	"github.com/boystyle2010/appmanager-pro/go/internal/servers"
)

// Nhiều máy chủ (0.18 / 0.21): máy chính gọi REST API của AppManager máy khác bằng API Token.
// /api/servers* chỉ cho phiên đăng nhập web (_NEVER với Token).

var serverSpec = []fieldSpec{{name: "id", kind: kStr, def: ""}, {name: "name", kind: kStr, def: ""}, {name: "url", kind: kStr, def: ""},
	{name: "token", kind: kStr, def: ""}, {name: "verify_tls", kind: kBool, def: true}}
var serverIDSpec = []fieldSpec{{name: "id", kind: kStr, required: true}}
var updateJobSpec = []fieldSpec{{name: "tag", kind: kStr, def: ""}}
var backupActionSpec = []fieldSpec{{name: "app", kind: kStr, required: true}, {name: "file", kind: kStr, required: true}}

func (s *Server) serverRoutes() {
	m := s.mux
	m.HandleFunc("GET /api/servers", s.apiServers)
	m.HandleFunc("GET /api/servers/status", s.apiServersStatus)
	m.HandleFunc("POST /api/servers/test", s.apiServerTest)
	m.HandleFunc("POST /api/servers", s.apiServerSave)
	m.HandleFunc("POST /api/servers/delete", s.apiServerDelete)
	m.HandleFunc("GET /api/servers/{server_id}/apps", s.apiServerApps)
	m.HandleFunc("POST /api/servers/{server_id}/check", s.apiServerCheck)
	m.HandleFunc("POST /api/servers/{server_id}/update-all", s.apiServerUpdateAll)
	m.HandleFunc("POST /api/servers/{server_id}/apps/{name}/update", s.apiServerUpdate)
	m.HandleFunc("GET /api/servers/{server_id}/jobs/{job_id}", s.apiServerJob)
	m.HandleFunc("POST /api/servers/{server_id}/apps/{name}/{action}", s.apiServerAction)
	m.HandleFunc("GET /api/servers/{server_id}/apps/{name}/logs", s.apiServerLogs)
	m.HandleFunc("GET /api/servers/{server_id}/apps/{name}/logs/download", s.apiServerLogsDownload)
	m.HandleFunc("GET /api/servers/{server_id}/backups", s.apiServerBackups)
	m.HandleFunc("POST /api/servers/{server_id}/backups/restore", s.apiServerRestore)
	m.HandleFunc("GET /api/jobs", s.apiJobs)
	m.HandleFunc("GET /api/jobs/{job_id}", s.apiJob)
}

func remoteFail(w http.ResponseWriter, e *servers.Error) { errorJSON(w, e.Status, e.Msg) }

func (s *Server) serverOr404(w http.ResponseWriter, r *http.Request) (servers.Server, bool) {
	sv, e := s.servers.Get(r.PathValue("server_id"))
	if e != nil {
		remoteFail(w, e)
		return sv, false
	}
	return sv, true
}

func (s *Server) remote(w http.ResponseWriter, r *http.Request, sv servers.Server, method, path string, body any, timeout time.Duration) (any, bool) {
	v, e := s.servers.Call(r.Context(), sv, method, path, body, timeout)
	if e != nil {
		remoteFail(w, e)
		return nil, false
	}
	return v, true
}

func serverInput(b body) servers.Input {
	return servers.Input{ID: b.str("id"), Name: b.str("name"), URL: b.str("url"), Token: b.str("token"), Verify: b.boolean("verify_tls")}
}

// GET /api/servers
func (s *Server) apiServers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "servers", Val: s.servers.List()}})
}

// GET /api/servers/status: kiểm tra mọi máy (song song).
func (s *Server) apiServersStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "servers", Val: s.servers.ProbeAll(r.Context())}})
}

// POST /api/servers/test: thử kết nối trước khi lưu (Token để trống khi sửa = dùng Token đã lưu).
func (s *Server) apiServerTest(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	b, ok := readBody(w, r, serverSpec)
	if !ok {
		return
	}
	in := serverInput(b)
	var existing *servers.Server
	if in.ID != "" {
		sv, e := s.servers.Get(in.ID)
		if e != nil {
			remoteFail(w, e)
			return
		}
		existing = &sv
	}
	rec, e := s.servers.Build(in, existing)
	if e != nil {
		remoteFail(w, e)
		return
	}
	writeJSON(w, 200, s.servers.Probe(r.Context(), rec, false))
}

// POST /api/servers: thêm / sửa.
func (s *Server) apiServerSave(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, serverSpec)
	if !ok {
		return
	}
	in := serverInput(b)
	rec, e := s.servers.Upsert(in)
	if e != nil {
		remoteFail(w, e)
		return
	}
	action := "server_add"
	if in.ID != "" {
		action = "server_edit"
	}
	s.audit(r, user.Str("username"), action, rec.Name, rec.URL, true)
	st := s.servers.Probe(r.Context(), rec, true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "server", Val: s.servers.Public(rec)}, {Key: "status", Val: st}})
}

// POST /api/servers/delete {id}
func (s *Server) apiServerDelete(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, serverIDSpec)
	if !ok {
		return
	}
	rec := s.servers.Delete(b.str("id"))
	if rec == nil {
		errorJSON(w, 404, "Server not found")
		return
	}
	s.audit(r, user.Str("username"), "server_delete", rec.Name, rec.URL, true)
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}})
}

func notAppManager(w http.ResponseWriter, sv servers.Server) {
	errorJSON(w, 502, sv.URL+" did not answer like AppManager (is it the right address and port?)")
}

// GET /api/servers/{id}/apps
func (s *Server) apiServerApps(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	sv, ok := s.serverOr404(w, r)
	if !ok {
		return
	}
	v, ok := s.remote(w, r, sv, "GET", "/api/apps", nil, 60*time.Second)
	if !ok {
		return
	}
	data, isObj := v.(jsonx.Ordered)
	if !isObj { // FIX-17: bản Python lỗi 500
		notAppManager(w, sv)
		return
	}
	apps := []any{}
	if list, ok := or(data, "apps", nil).([]any); ok {
		for _, a := range list {
			if o, ok := a.(jsonx.Ordered); ok { // FIX-17: phần tử sai kiểu bỏ qua
				apps = append(apps, servers.TrimApp(o, sv.URL))
			}
		}
	}
	lc, has := data.Get("last_checked")
	if !has {
		lc = ""
	}
	cu, _ := data.Get("checking_updates")
	writeJSON(w, 200, jsonx.Ordered{{Key: "server", Val: s.servers.Public(sv)}, {Key: "apps", Val: apps},
		{Key: "summary", Val: or(data, "summary", jsonx.Ordered{})}, {Key: "last_checked", Val: lc},
		{Key: "checking", Val: pyx.Truthy(cu)}})
}

func or(o jsonx.Ordered, k string, def any) any {
	if v, ok := o.Get(k); ok && pyx.Truthy(v) {
		return v
	}
	return def
}

// POST /api/servers/{id}/check
func (s *Server) apiServerCheck(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	sv, ok := s.serverOr404(w, r)
	if !ok {
		return
	}
	s.audit(r, user.Str("username"), "remote_check", sv.Name, "", true)
	if _, ok := s.remote(w, r, sv, "POST", "/api/updates/check", jsonx.Ordered{}, 300*time.Second); !ok {
		return
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}})
}

// POST /api/servers/{id}/update-all
func (s *Server) apiServerUpdateAll(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	sv, ok := s.serverOr404(w, r)
	if !ok {
		return
	}
	s.audit(r, user.Str("username"), "remote_update_all", sv.Name, "", true)
	if v, ok := s.remote(w, r, sv, "POST", "/api/update-all", jsonx.Ordered{}, 20*time.Second); ok {
		writeJSON(w, 200, v)
	}
}

// optionalBody = Optional[Model] = None của FastAPI: thân rỗng / null -> mặc định.
func optionalBody(w http.ResponseWriter, r *http.Request, spec []fieldSpec) (body, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		errorJSON(w, http.StatusBadRequest, "Cannot read request body")
		return nil, false
	}
	if len(raw) == 0 || string(raw) == "null" {
		out := body{}
		for _, f := range spec {
			out[f.name] = f.def
		}
		return out, true
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return readBody(w, r, spec)
}

// POST /api/servers/{id}/apps/{name}/update {tag?}
func (s *Server) apiServerUpdate(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	b, ok := optionalBody(w, r, updateJobSpec)
	if !ok {
		return
	}
	sv, ok := s.serverOr404(w, r)
	if !ok {
		return
	}
	name, tag := r.PathValue("name"), b.str("tag")
	s.audit(r, user.Str("username"), "remote_update", sv.Name+"/"+name, tag, true)
	path := "/api/apps/" + pyx.Quote(name, "", false) + "/update"
	if v, ok := s.remote(w, r, sv, "POST", path, jsonx.Ordered{{Key: "tag", Val: tag}}, 20*time.Second); ok {
		writeJSON(w, 200, v)
	}
}

var jobIDRe = regexp.MustCompile(`^[0-9a-f]{6,32}$`)

// GET /api/servers/{id}/jobs/{job_id}
func (s *Server) apiServerJob(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	sv, ok := s.serverOr404(w, r)
	if !ok {
		return
	}
	id := r.PathValue("job_id")
	if !jobIDRe.MatchString(id) {
		errorJSON(w, 400, "Invalid job id")
		return
	}
	if v, ok := s.remote(w, r, sv, "GET", "/api/jobs/"+id, nil, 20*time.Second); ok {
		writeJSON(w, 200, v)
	}
}

// POST /api/servers/{id}/apps/{name}/{start|stop|restart}
func (s *Server) apiServerAction(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	action := r.PathValue("action")
	if action != "start" && action != "stop" && action != "restart" {
		errorJSON(w, 400, "Invalid action")
		return
	}
	sv, ok := s.serverOr404(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	s.audit(r, user.Str("username"), "remote_"+action, sv.Name+"/"+name, "", true)
	path := "/api/apps/" + pyx.Quote(name, "", false) + "/" + action
	if v, ok := s.remote(w, r, sv, "POST", path, jsonx.Ordered{}, 60*time.Second); ok {
		writeJSON(w, 200, v)
	}
}

var logRangeRe = regexp.MustCompile(`^(15m|1h|6h|24h|7d|all)$`)

// logQuery = _log_query(range, q, level, limit): "" + false = 400 Invalid log filter.
func logQuery(rng, q, level string, limit int64) (string, bool) {
	if !logRangeRe.MatchString(stripNL(rng)) || (level != "" && level != "warn" && level != "error") {
		return "", false
	}
	pairs := [][2]string{{"range", rng}, {"q", pyx.Cut(q, 200)}, {"level", level}}
	if limit != 0 {
		pairs = append(pairs, [2]string{"limit", strconv.FormatInt(max(50, min(limit, 5000)), 10)})
	}
	return pyx.URLEncode(pairs), true
}

// re.match(r"^…$") của Python cho phép 1 dấu xuống dòng cuối: "1h\n" vẫn khớp.
func stripNL(x string) string {
	if len(x) > 0 && x[len(x)-1] == '\n' {
		return x[:len(x)-1]
	}
	return x
}

// GET /api/servers/{id}/apps/{name}/logs
func (s *Server) apiServerLogs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	limit, _, ok := queryInt(w, r, "limit", 2000)
	if !ok {
		return
	}
	sv, ok := s.serverOr404(w, r)
	if !ok {
		return
	}
	qs, ok := logQuery(queryDef(r, "range", "1h"), queryDef(r, "q", ""), queryDef(r, "level", ""), limit)
	if !ok {
		errorJSON(w, 400, "Invalid log filter")
		return
	}
	path := "/api/apps/" + pyx.Quote(r.PathValue("name"), "", false) + "/logs?" + qs
	if v, ok := s.remote(w, r, sv, "GET", path, nil, 60*time.Second); ok {
		writeJSON(w, 200, v)
	}
}

// GET /api/servers/{id}/apps/{name}/logs/download: chuyển thẳng luồng dữ liệu, không giữ cả file trong RAM.
func (s *Server) apiServerLogsDownload(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	sv, ok := s.serverOr404(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	rng := queryDef(r, "range", "24h")
	qs, ok := logQuery(rng, queryDef(r, "q", ""), queryDef(r, "level", ""), 0)
	if !ok {
		errorJSON(w, 400, "Invalid log filter")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	resp, e := s.servers.OpenStream(ctx, sv, "/api/apps/"+pyx.Quote(name, "", false)+"/logs/download?"+qs)
	if e != nil {
		remoteFail(w, e)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		remoteFail(w, servers.ErrorFor(sv, resp.StatusCode, resp.Header, data))
		return
	}
	s.audit(r, user.Str("username"), "remote_logs_download", sv.Name+"/"+name, rng, true)
	disp := resp.Header.Get("Content-Disposition")
	if disp == "" {
		disp = `attachment; filename="` + name + `-logs.txt"`
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", disp)
	w.WriteHeader(200)
	buf := make([]byte, 64<<10)
	fl, _ := w.(http.Flusher)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// GET /api/servers/{id}/backups?app_name=
func (s *Server) apiServerBackups(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sessionOnly(w, r); !ok {
		return
	}
	sv, ok := s.serverOr404(w, r)
	if !ok {
		return
	}
	v, ok := s.remote(w, r, sv, "GET", "/api/backups", nil, 30*time.Second)
	if !ok {
		return
	}
	data, isObj := v.(jsonx.Ordered)
	if !isObj { // FIX-17
		notAppManager(w, sv)
		return
	}
	appName := queryDef(r, "app_name", "")
	items := []any{}
	if list, ok := or(data, "items", nil).([]any); ok {
		for _, b := range list {
			if appName != "" {
				o, isObj := b.(jsonx.Ordered)
				if !isObj { // FIX-17
					continue
				}
				if a, _ := o.Get("app"); a != appName {
					continue
				}
			}
			items = append(items, b)
		}
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "items", Val: items}})
}

// POST /api/servers/{id}/backups/restore {app, file}: khôi phục cấu hình app trên máy phụ.
func (s *Server) apiServerRestore(w http.ResponseWriter, r *http.Request) {
	user, ok := s.sessionOnly(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, backupActionSpec)
	if !ok {
		return
	}
	sv, ok := s.serverOr404(w, r)
	if !ok {
		return
	}
	target := sv.Name + "/" + b.str("app")
	res, e := s.servers.Call(r.Context(), sv, "POST", "/api/backups/restore",
		jsonx.Ordered{{Key: "app", Val: b.str("app")}, {Key: "file", Val: b.str("file")}}, 900*time.Second)
	if e != nil {
		s.audit(r, user.Str("username"), "remote_backup_restore", target, b.str("file"), false)
		remoteFail(w, e)
		return
	}
	okRes := true
	if o, isObj := res.(jsonx.Ordered); isObj {
		if v, has := o.Get("ok"); has {
			okRes = pyx.Truthy(v)
		}
	}
	s.audit(r, user.Str("username"), "remote_backup_restore", target, b.str("file"), okRes)
	writeJSON(w, 200, res)
}

// GET /api/jobs: việc chạy nền gần đây (cập nhật qua API).
func (s *Server) apiJobs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "jobs", Val: s.jobs.Recent(20)}})
}

// GET /api/jobs/{id}
func (s *Server) apiJob(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	j := s.jobs.Get(r.PathValue("job_id"), true)
	if j == nil {
		errorJSON(w, 404, "Job not found (jobs are kept in memory until AppManager restarts)")
		return
	}
	writeJSON(w, 200, j)
}
