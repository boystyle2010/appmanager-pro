package db

import (
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// CacheStats = cache_stats(): số mục / dung lượng của các bộ đệm trong database (Cài đặt → Bộ nhớ đệm).
func (d *DB) CacheStats() (jsonx.Ordered, error) {
	var n, b int64
	out := jsonx.Ordered{}
	err := d.QueryRow("SELECT COUNT(*), COALESCE(SUM(LENGTH(body)), 0) FROM http_cache").Scan(&n, &b)
	if err != nil {
		if !strings.Contains(err.Error(), "no such table") { // chưa có bảng (chưa gọi mạng lần nào)
			return nil, err
		}
		n, b = 0, 0
	}
	out = append(out, jsonx.KV{Key: "http", Val: jsonx.Ordered{{Key: "count", Val: n}, {Key: "bytes", Val: b}}})
	if err := d.QueryRow("SELECT COUNT(*), COALESCE(SUM(LENGTH(changelog)), 0) FROM update_cache WHERE changelog != ''").Scan(&n, &b); err != nil {
		return nil, err
	}
	out = append(out, jsonx.KV{Key: "updates", Val: jsonx.Ordered{{Key: "count", Val: n}, {Key: "bytes", Val: b}}})
	if err := d.QueryRow("SELECT COUNT(*) FROM resource_samples").Scan(&n); err != nil {
		return nil, err
	}
	out = append(out, jsonx.KV{Key: "resources", Val: jsonx.Ordered{{Key: "count", Val: n}}})
	return out, nil
}

// ClearUpdateNotes = clear_update_notes(): xoá changelog / ghi chú phát hành / lỗi đã lưu — GIỮ phiên bản, digest,
// mốc first_seen (quy tắc "đợi N ngày").
func (d *DB) ClearUpdateNotes() (int64, error) {
	r, err := d.Exec("UPDATE update_cache SET changelog = '', release_tag = '', release_url = '', published_at = '', error = '' " +
		"WHERE changelog != '' OR release_tag != '' OR error != ''")
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// ClearResourceSamples = clear_resource_samples().
func (d *DB) ClearResourceSamples() (int64, error) {
	r, err := d.Exec("DELETE FROM resource_samples")
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}
