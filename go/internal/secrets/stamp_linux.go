package secrets

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// bakName trùng selfupdate.DBBakFile. Gói này không import selfupdate.
const (
	bakName  = "self-update-db.bak"
	jobName  = "self-update-job.json"
	progName = "self-update-progress.json"
)

type fileID struct {
	ino, size int64
	mtime     int64
}

func filepathDir(d interface{ PathDir() string }) string { return d.PathDir() }

func bakPath(dataDir string) string { return filepath.Join(dataDir, bakName) }

func osNotExist(err error) bool { return errors.Is(err, os.ErrNotExist) }

func statFile(path string) (fileID, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return fileID{}, err
	}
	return fileID{ino: int64(st.Ino), size: st.Size, mtime: mtimeOf(&st)}, nil
}

func mtimeOf(st *syscall.Stat_t) int64 {
	return int64(st.Mtim.Sec)*1e9 + int64(st.Mtim.Nsec)
}

func formatStamp(id fileID) string {
	return strconv.FormatInt(id.ino, 10) + ":" + strconv.FormatInt(id.size, 10) + ":" + strconv.FormatInt(id.mtime, 10)
}

func parseStamp(s string) (fileID, bool) {
	a, b, ok := strings.Cut(s, ":")
	if !ok {
		return fileID{}, false
	}
	c, d, ok := strings.Cut(b, ":")
	if !ok {
		return fileID{}, false
	}
	ino, e1 := strconv.ParseInt(a, 10, 64)
	size, e2 := strconv.ParseInt(c, 10, 64)
	mt, e3 := strconv.ParseInt(d, 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || size < 0 {
		return fileID{}, false
	}
	return fileID{ino: ino, size: size, mtime: mt}, true
}
