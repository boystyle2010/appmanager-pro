package secrets

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/boystyle2010/appmanager-pro/go/internal/db"
)

// BakMu khoá chung với BackupDB. BackupDB chạy trước khi có file job, nên vắng job không đủ.
var BakMu sync.Mutex

// HelperLook là kết quả hỏi Docker về container helper.
type HelperLook int

const (
	// HelperUnknown = không hỏi được. Không xoá.
	HelperUnknown HelperLook = iota
	// HelperRunning = container còn. Không xoá.
	HelperRunning
	// HelperGone = đã kiểm chứng là không còn.
	HelperGone
)

const sqliteHeader = "SQLite format 3\x00"

// ScrubBak zero rồi xoá đúng file bak đã stamp lúc scrubbed.
// Không chắc (Docker, stamp, job, progress) thì bỏ qua. Crash giữa zero và unlink thì lần sau làm lại:
// nhận lại bằng inode và size, không bằng mtime.
func ScrubBak(dataDir string, d *db.DB, helper func() HelperLook) {
	if d == nil || helper == nil {
		return
	}
	phase, err := rawSetting(d, "secrets_phase")
	if err != nil || phase != phaseScrubbed {
		return
	}
	stamp, err := rawSetting(d, "secrets_bak_stamp")
	if err != nil || stamp == "" || stamp == stampNone {
		return
	}
	want, ok := parseStamp(stamp)
	if !ok {
		return
	}
	bak := filepath.Join(dataDir, bakName)
	job := filepath.Join(dataDir, jobName)
	prog := filepath.Join(dataDir, progName)
	if !absent(job) || !absent(prog) {
		return
	}
	if helper() != HelperGone {
		return
	}
	BakMu.Lock()
	defer BakMu.Unlock()
	if !absent(job) || !absent(prog) || helper() != HelperGone {
		return
	}
	f, err := os.OpenFile(bak, os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return
	}
	defer f.Close()
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
		return
	}
	if uint64(st.Ino) != uint64(want.ino) || st.Size != want.size {
		return
	}
	if mtimeOf(&st) != want.mtime {
		hdr := make([]byte, len(sqliteHeader))
		_, _ = f.ReadAt(hdr, 0)
		if string(hdr) == sqliteHeader {
			return // sửa tại chỗ, vẫn là file sqlite, không phải lần zero dở của ta
		}
	}
	if err := zeroFile(f, st.Size); err != nil {
		return
	}
	var now syscall.Stat_t
	if err := syscall.Stat(bak, &now); err != nil || uint64(now.Ino) != uint64(st.Ino) {
		return
	}
	_ = os.Remove(bak)
}

func absent(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, os.ErrNotExist)
}

func zeroFile(f *os.File, n int64) error {
	buf := make([]byte, 1<<20)
	var off int64
	for off < n {
		c := n - off
		if c > int64(len(buf)) {
			c = int64(len(buf))
		}
		if _, err := f.WriteAt(buf[:c], off); err != nil {
			return err
		}
		off += c
	}
	return f.Sync()
}
