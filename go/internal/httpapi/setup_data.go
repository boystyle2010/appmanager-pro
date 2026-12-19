package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/datasetup"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// Thiết lập thư mục Data (data_setup.py): /api/setup/data-*.
func (s *Server) setupDataRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/setup/data-status", s.apiDataStatus)
	m.HandleFunc("POST /api/setup/data-dismiss", s.apiDataDismiss)
	m.HandleFunc("POST /api/setup/data-scan", s.apiDataScan)
	m.HandleFunc("GET /api/setup/data-scan", s.apiDataScanState)
	m.HandleFunc("POST /api/setup/data-check", s.apiDataCheck)
	m.HandleFunc("POST /api/setup/data-apply", s.apiDataApply)
	m.HandleFunc("POST /api/setup/data-update", s.apiDataUpdate)
}

func (s *Server) apiDataStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	st, err := s.data.DataStatus(r.Context())
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	dismissed := s.db.GetSetting(datasetup.DismissedKey, "") == "1"
	ns, _ := st.Get("needs_setup")
	st = append(st, jsonx.KV{Key: "dismissed", Val: dismissed},
		jsonx.KV{Key: "prompt", Val: pyx.Truthy(ns) && !dismissed && s.data.EnvFlag()})
	writeJSON(w, 200, st)
}

func (s *Server) apiDataDismiss(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "dismissed", kind: kBool, def: true}})
	if !ok {
		return
	}
	v := ""
	if b.boolean("dismissed") {
		v = "1"
	}
	if err := s.db.SetSetting(datasetup.DismissedKey, v); err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, jsonx.Ordered{{Key: "ok", Val: true}})
}

// POST /api/setup/data-scan?mode=quick|deep — quick: nhãn Docker (tức thì); deep: container phụ quét ổ đĩa (chạy nền).
func (s *Server) apiDataScan(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	mode := r.URL.Query().Get("mode")
	if mode == "" {
		mode = "deep"
	}
	if mode == "quick" {
		c, err := s.data.QuickCandidates(r.Context())
		if err != nil {
			errorJSON(w, 500, pyx.Cut(err.Error(), 200))
			return
		}
		list := make([]any, len(c))
		for i, x := range c {
			list[i] = x
		}
		writeJSON(w, 200, jsonx.Ordered{{Key: "running", Val: false}, {Key: "candidates", Val: list}, {Key: "error", Val: ""}})
		return
	}
	s.audit(r, user.Str("username"), "data_scan", "", "deep", true)
	writeJSON(w, 200, s.data.StartDeepScan(r.Context()))
}

func (s *Server) apiDataScanState(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, 200, s.data.ScanState())
}

func (s *Server) apiDataCheck(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "path", kind: kStr, required: true}})
	if !ok {
		return
	}
	res, err := s.data.CheckPath(r.Context(), b.str("path"))
	if err != nil {
		errorJSON(w, 500, "Cannot check the folder: "+pyx.Cut(err.Error(), 200))
		return
	}
	if v, _ := res.Get("ok"); v != true {
		e, _ := res.Get("error")
		msg := pyx.Str(e)
		if msg == "" {
			msg = "Invalid folder"
		}
		errorJSON(w, 400, msg)
		return
	}
	writeJSON(w, 200, res)
}

// dataChangeError: ValueError → 400 với đúng câu; lỗi khác → 500 "Cannot update AppManager: …".
func dataChangeError(w http.ResponseWriter, err error) {
	var ie *datasetup.InputError
	if errors.As(err, &ie) {
		errorJSON(w, 400, ie.Msg)
		return
	}
	errorJSON(w, 500, "Cannot update AppManager: "+pyx.Cut(err.Error(), 200))
}

func (s *Server) apiDataApply(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "paths", kind: kStrList, required: true}})
	if !ok {
		return
	}
	paths := strList(b["paths"])
	res, err := s.data.ApplyPaths(r.Context(), paths)
	if err != nil {
		s.audit(r, user.Str("username"), "data_mount_add", pyx.Cut(strings.Join(paths, ","), 300), err.Error(), false)
		dataChangeError(w, err)
		return
	}
	added, _ := res.Get("added")
	var names []string
	for _, a := range added.([]any) {
		names = append(names, a.(string))
	}
	s.audit(r, user.Str("username"), "data_mount_add", pyx.Cut(strings.Join(names, ","), 300), "", true)
	_ = s.db.SetSetting(datasetup.DismissedKey, "")
	writeJSON(w, 200, append(res, jsonx.KV{Key: "self_update", Val: true}))
}

func (s *Server) apiDataUpdate(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	b, ok := readBody(w, r, []fieldSpec{{name: "add", kind: kStrList, def: []any{}}, {name: "remove", kind: kStrList, def: []any{}}})
	if !ok {
		return
	}
	add, remove := strList(b["add"]), strList(b["remove"])
	detail := pyx.Cut("remove="+strings.Join(remove, ",")+" add="+strings.Join(add, ","), 300)
	res, err := s.data.UpdatePaths(r.Context(), add, remove)
	if err != nil {
		s.audit(r, user.Str("username"), "data_mount_change", detail, err.Error(), false)
		dataChangeError(w, err)
		return
	}
	s.audit(r, user.Str("username"), "data_mount_change", detail, "", true)
	writeJSON(w, 200, append(res, jsonx.KV{Key: "self_update", Val: true}))
}
