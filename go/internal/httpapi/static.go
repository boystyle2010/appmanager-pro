package httpapi

import (
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func itoa(n int) string { return strconv.Itoa(n) }

// computeBuildID = _build_id() của main.py: sha1(APP_VERSION + tên + nội dung các file giao diện)[:12].
// Cùng thư mục giao diện → cùng mã với bản Python (trang đang mở biết mình đã cũ khi mã đổi).
func computeBuildID(version, webDir string) string {
	h := sha1.New()
	h.Write([]byte(version))
	for _, g := range [][2]string{{"static/js", "*.js"}, {"static/css", "*.css"}, {"templates", "*.html"}, {"static/i18n", "*.json"}} {
		files, _ := filepath.Glob(filepath.Join(webDir, g[0], g[1]))
		sort.Strings(files)
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			h.Write([]byte(filepath.Base(f)))
			h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Kiểu nội dung giống mimetypes của Python (Starlette StaticFiles) cho các đuôi có trong giao diện.
var mimeTypes = map[string]string{
	".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8", ".html": "text/html; charset=utf-8", ".txt": "text/plain; charset=utf-8",
	".json": "application/json", ".map": "application/json", ".webmanifest": "application/manifest+json",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".svg": "image/svg+xml",
	".ico": "image/vnd.microsoft.icon", ".webp": "image/webp",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
}

type staticFiles struct {
	staticDir, assetsDir, build string
}

func newStaticFiles(staticDir, assetsDir, build string) *staticFiles {
	return &staticFiles{staticDir: staticDir, assetsDir: assetsDir, build: build}
}

// handler phục vụ file trong root như StaticFiles của Starlette: 404 JSON khi không có / là thư mục / thoát ra ngoài,
// ETag + Last-Modified + 304 + Range.
// FIX-01: file kèm ?v=<mã build hiện tại> → lưu đệm 1 năm (immutable); không có ?v (hoặc ?v cũ) → no-cache (hỏi lại
// bằng ETag, trả 304). Bản Python không gửi Cache-Control → trình duyệt tự đoán thời gian lưu đệm.
func (sf *staticFiles) handler(prefix, root string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, prefix)
		clean := path.Clean("/" + rel)
		if rel == "" || strings.Contains(rel, "\x00") || clean != "/"+rel && clean+"/" != "/"+rel {
			errorJSON(w, http.StatusNotFound, "Not Found")
			return
		}
		full := filepath.Join(root, filepath.FromSlash(clean))
		f, err := os.Open(full)
		if err != nil {
			errorJSON(w, http.StatusNotFound, "Not Found")
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || st.IsDir() {
			errorJSON(w, http.StatusNotFound, "Not Found")
			return
		}
		ct := mimeTypes[strings.ToLower(filepath.Ext(full))]
		if ct == "" {
			ct = "text/plain; charset=utf-8"
		}
		h := w.Header()
		h.Set("Content-Type", ct)
		sum := md5.Sum([]byte(fmt.Sprintf("%v-%d", float64(st.ModTime().UnixNano())/1e9, st.Size())))
		h.Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
		if v := r.URL.Query().Get("v"); v != "" && v == sf.build {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		http.ServeContent(w, r, "", st.ModTime(), f)
	})
}
