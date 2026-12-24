package secrets

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
)

const keyFileName = "key"

// ErrKeyUnavailable: mount ổn nhưng không dùng được khoá (thiếu, rỗng, hoặc không khớp keyid).
// Không tạo khoá mới. Tiến trình vẫn được nghe cổng để khôi phục .ampbak.
var ErrKeyUnavailable = errors.New("secret key is unavailable")

// Load đọc hoặc tạo file khoá. Không tạo khi mount không đạt, khi chưa đọc được mountinfo,
// hoặc khi database đã có ciphertext. Thiếu khoá lúc đã bọc thì trả ErrKeyUnavailable, không sinh khoá mới.
func Load(secretDir, appDataDir string, d *db.DB) (*Box, error) {
	ms, err := readMountinfo()
	if err != nil {
		return nil, fmt.Errorf("cannot check the secret-key mount: %w", err)
	}
	return load(secretDir, appDataDir, d, ms)
}

func load(secretDir, appDataDir string, d *db.DB, ms []mount) (*Box, error) {
	if err := mountOK(ms, secretDir, d.PathDir(), appDataDir); err != nil {
		return nil, needMount(secretDir, err)
	}
	path := filepath.Join(secretDir, keyFileName)
	ids, err := sealedIDs(d)
	if err != nil {
		return nil, err
	}
	b, err := openOrCreate(path, len(ids) == 0)
	if err != nil {
		if len(ids) > 0 {
			return nil, unavailable(err)
		}
		return nil, err
	}
	for id := range ids {
		if !b.HasKey(id) {
			return nil, fmt.Errorf("%w: the secret key does not match this database (missing key %s); refusing to create a new key. Put the original key file back, or restore a configuration backup (.ampbak)", ErrKeyUnavailable, id)
		}
	}
	return b, nil
}

func unavailable(err error) error {
	return fmt.Errorf("%w: %v. Put the original key file back, or restore a configuration backup (.ampbak)", ErrKeyUnavailable, err)
}

func needMount(secretDir string, cause error) error {
	return fmt.Errorf("%w\n\nThe key must be a separate mount, outside /DATA/AppData, for example /DATA/appmanager-pro-secret mounted at %s. "+
		"Create that directory on the host before starting (Docker would otherwise create it as root and the check still fails if it is not a distinct mount). "+
		"Losing the key file loses every sealed secret; the only recovery is a configuration backup (.ampbak). "+
		"Overwriting a file with zeros and VACUUM do not erase old blocks on a copy-on-write filesystem such as btrfs", cause, secretDir)
}

// openOrCreate tạo file bằng O_EXCL. Process thua gặp EEXIST thì đọc, không xoá và không ghi đè.
// File ngắn (bên kia đang ghi) thì chờ rồi dừng.
func openOrCreate(path string, allowCreate bool) (*Box, error) {
	b, err := readKey(path)
	if err == nil {
		return b, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		if !allowCreate {
			return nil, fmt.Errorf("secret key file cannot be read: %w", err)
		}
		return waitKey(path)
	}
	if !allowCreate {
		return nil, fmt.Errorf("the database is already encrypted but %s is missing; refusing to create a new key. Restore the key file or a configuration backup (.ampbak)", path)
	}
	b, cerr := newRing()
	if cerr != nil {
		return nil, cerr
	}
	f, cerr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(cerr, os.ErrExist) {
		return waitKey(path)
	}
	if cerr != nil {
		return nil, cerr
	}
	if _, cerr = io.WriteString(f, b.marshal()); cerr != nil {
		f.Close()
		return nil, cerr
	}
	if cerr = f.Sync(); cerr != nil {
		f.Close()
		return nil, cerr
	}
	f.Close()
	_ = os.Chmod(path, 0o600)
	if dir, oerr := os.Open(filepath.Dir(path)); oerr == nil {
		_ = dir.Sync()
		dir.Close()
	}
	return b, nil
}

func waitKey(path string) (*Box, error) {
	var last error
	for i := 0; i < 20; i++ {
		b, err := readKey(path)
		if err == nil {
			return b, nil
		}
		last = err
		time.Sleep(50 * time.Millisecond)
	}
	return nil, fmt.Errorf("secret key file %s is not ready: %v", path, last)
}

func readKey(path string) (*Box, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil, fmt.Errorf("secret key file is empty")
	}
	return parseKeyFile(string(b))
}

// sealedIDs là mọi keyid đang nằm trong database. Lỗi đọc → không được đoán.
func sealedIDs(d *db.DB) (map[string]bool, error) {
	ids := map[string]bool{}
	add := func(stored string) error {
		if !IsSealed(stored) {
			return nil
		}
		id, ok := KeyID(stored)
		if !ok {
			return fmt.Errorf("a sealed value is damaged")
		}
		ids[id] = true
		return nil
	}
	rows, err := d.Query("SELECT key, value FROM settings")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		if !SettingKeys[k] || MarkerKeys[k] {
			continue
		}
		if err := add(v); err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows2, err := d.Query("SELECT totp_secret, totp_pending FROM users")
	if err != nil {
		return nil, err
	}
	defer rows2.Close()
	for rows2.Next() {
		var a, b sql.NullString
		if err := rows2.Scan(&a, &b); err != nil {
			return nil, err
		}
		if err := add(a.String); err != nil {
			return nil, err
		}
		if err := add(b.String); err != nil {
			return nil, err
		}
	}
	return ids, rows2.Err()
}

// KeyForRestore lấy khoá để bọc lại một bản .ampbak. File chưa có thì tạo.
// File có nhưng không đọc được thì không xoá và không tạo đè. created = true chỉ khi chính lần này tạo file.
func KeyForRestore(secretDir string) (b *Box, created bool, err error) {
	path := filepath.Join(secretDir, keyFileName)
	b, err = readKey(path)
	if err == nil {
		return b, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, false, fmt.Errorf("the key file is present but cannot be used (%v). Move it aside to restore onto a new key", err)
	}
	b, err = openOrCreate(path, true)
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

// DiscardKey xoá file khoá vừa tạo khi khôi phục thất bại trước lúc commit.
func DiscardKey(secretDir string) {
	_ = os.Remove(filepath.Join(secretDir, keyFileName))
}
