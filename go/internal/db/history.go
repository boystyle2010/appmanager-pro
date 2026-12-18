package db

// UpdateLogMaxChars: giữ phần cuối nhật ký (chỗ báo lỗi) nếu quá dài.
const UpdateLogMaxChars = 60_000

// HistoryHook được gọi sau mỗi dòng lịch sử mới (thông báo Telegram / Discord… — gắn ở đợt 3).
var HistoryHook func(container, title, from, to, mode, status, message string)

// AddUpdateHistory = add_update_history().
func (d *DB) AddUpdateHistory(container, title, from, to, mode, status, message string) error {
	_, err := d.Exec(`INSERT INTO update_history (container_name, app_title, from_version, to_version, mode, status, message)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, container, title, from, to, mode, status, message)
	if err != nil {
		return err
	}
	if HistoryHook != nil {
		func() {
			defer func() { _ = recover() }() // thông báo hỏng không được làm hỏng việc ghi lịch sử
			HistoryHook(container, title, from, to, mode, status, message)
		}()
	}
	return nil
}

// UpdateHistory = get_update_history(limit): không kèm nhật ký, chỉ báo has_log.
func (d *DB) UpdateHistory(limit int) ([]Row, error) {
	rows, err := d.QueryRows(`SELECT id, container_name, app_title, from_version, to_version, mode, status, message, created_at,
		(COALESCE(log, '') != '') AS has_log FROM update_history ORDER BY id DESC LIMIT ?`, limit)
	for _, r := range rows {
		r["has_log"] = r.Int("has_log") != 0
	}
	return rows, err
}

// LastUpdateHistoryID = get_last_update_history_id().
func (d *DB) LastUpdateHistoryID() (int64, error) {
	var n int64
	err := d.QueryRow("SELECT COALESCE(MAX(id), 0) FROM update_history").Scan(&n)
	return n, err
}

// AttachUpdateLog = attach_update_log(): gắn nhật ký vào các dòng vừa ghi; chỉ giữ nhật ký của 50 lần gần nhất.
func (d *DB) AttachUpdateLog(container string, afterID int64, log string) error {
	if len(log) > UpdateLogMaxChars {
		r := []rune(log)
		if len(r) > UpdateLogMaxChars {
			log = "…(truncated)…\n" + string(r[len(r)-UpdateLogMaxChars:])
		}
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE update_history SET log = ? WHERE container_name = ? AND id > ?", log, container, afterID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE update_history SET log = '' WHERE log != '' AND id NOT IN
		(SELECT id FROM update_history WHERE log != '' ORDER BY id DESC LIMIT 50)`); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateLog = get_update_log(id) (nil nếu không có).
func (d *DB) UpdateLog(id int64) (Row, error) {
	return d.QueryRow1(`SELECT id, app_title, status, message, created_at, COALESCE(log, '') AS log
		FROM update_history WHERE id = ?`, id)
}
