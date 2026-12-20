// Package snapshot = compose_snapshot.py: nhớ "bản compose chạy tốt gần nhất" của từng app
// (<data>/compose-good/<container>.yml + .json).
//
// File compose có thể đã bị sửa (CasaOS, Terminal, trình sửa) mà CHƯA áp dụng vào container. Lần cập nhật kế tiếp sẽ
// áp dụng luôn chỗ sửa đó; nếu app hỏng thì phải quay về đúng compose đã tạo ra container đang chạy tốt.
package snapshot

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

var safeRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// Store = compose_snapshot của một thư mục dữ liệu.
type Store struct {
	Dir string // <data>/compose-good
	Now func() time.Time
}

// New: thư mục <data>/compose-good.
func New(dataDir string) *Store {
	return &Store{Dir: filepath.Join(dataDir, "compose-good"), Now: time.Now}
}

func (s *Store) paths(container string) (string, string, error) {
	if !safeRe.MatchString(container) {
		return "", "", errors.New("Invalid container name")
	}
	return filepath.Join(s.Dir, container+".yml"), filepath.Join(s.Dir, container+".json"), nil
}

func readMeta(path string) (jsonx.Ordered, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	v, err := jsonx.Loads(b)
	if err != nil {
		return nil, err
	}
	m, ok := v.(jsonx.Ordered)
	if !ok {
		return nil, errors.New("not an object")
	}
	return m, nil
}

func metaPath(m jsonx.Ordered) any {
	v, _ := m.Get("compose_path")
	return v
}

// SaveGood = save_good(container, compose_path, text): text nil → đọc file. Lỗi chỉ ghi log.
func (s *Store) SaveGood(container, composePath string, text *string) {
	if err := s.saveGood(container, composePath, text); err != nil {
		slog.Error("Cannot save compose snapshot", "app", container, "err", err)
	}
}

func (s *Store) saveGood(container, composePath string, text *string) error {
	var t string
	if text == nil {
		var err error
		if t, err = pyx.ReadText(composePath); err != nil {
			return err
		}
	} else {
		t = *text
	}
	yml, meta, err := s.paths(container)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o777); err != nil {
		return err
	}
	if cur, err := pyx.ReadText(yml); err == nil && cur == t {
		if _, err := os.Stat(meta); err == nil {
			m, err := readMeta(meta)
			if err != nil {
				return err
			}
			if p, ok := metaPath(m).(string); ok && p == composePath {
				return nil
			}
		}
	}
	if err := pyx.WriteText(yml, t); err != nil {
		return err
	}
	js, err := jsonx.Dumps(jsonx.Ordered{{Key: "compose_path", Val: composePath}, {Key: "saved", Val: s.Now().Unix()}},
		jsonx.Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "})
	if err != nil {
		return err
	}
	return pyx.WriteText(meta, js)
}

// GetGood = get_good(): bản compose chạy tốt gần nhất — chỉ khi nó thuộc đúng file compose này.
func (s *Store) GetGood(container, composePath string) (string, bool) {
	yml, meta, err := s.paths(container)
	if err != nil {
		return "", false
	}
	m, err := readMeta(meta)
	if err != nil {
		return "", false
	}
	if p, ok := metaPath(m).(string); !ok || p != composePath {
		return "", false
	}
	t, err := pyx.ReadText(yml)
	if err != nil {
		return "", false
	}
	return t, true
}

// ParseDockerTime = _parse_docker_time(): "2026-11-22T23:20:01.123456789Z" → epoch (bỏ phần lẻ), lỗi → 0.
func ParseDockerTime(v string) float64 {
	base := strings.TrimRight(strings.SplitN(v, ".", 2)[0], "Z")
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02 15:04",
		"2006-01-02T15", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, base, time.UTC); err == nil {
			return float64(t.Unix())
		}
	}
	return 0
}

// ChangedSinceCreated = compose_changed_since_created(): file compose bị sửa SAU lúc tạo container (+2 s).
func ChangedSinceCreated(composePath string, attrs docker.Obj) bool {
	created := ParseDockerTime(docker.S(attrs, "Created"))
	if created == 0 {
		return false
	}
	st, err := os.Stat(composePath)
	if err != nil {
		return false
	}
	return float64(st.ModTime().UnixNano())/1e9 > created+2
}

// RollbackText = rollback_compose_text(): compose để quay về khi cập nhật / sửa hỏng → (nội dung, ghi chú).
func (s *Store) RollbackText(container, composePath, current string, attrs docker.Obj) (string, string) {
	if ChangedSinceCreated(composePath, attrs) {
		if good, ok := s.GetGood(container, composePath); ok && good != current {
			return good, "docker-compose.yml was changed after this container was created; " +
				"a failure will restore the last compose that ran correctly"
		}
	}
	return current, ""
}

// SnapshotRunning = snapshot_running_apps(): lưu compose của app đang chạy ổn (≥ 120 s, không restarting /
// unhealthy) mà file compose chưa bị sửa từ lúc tạo container.
func (s *Store) SnapshotRunning(ctx context.Context, list *apps.Service, dc *docker.Client) {
	l, err := list.ListAll(ctx, false)
	if err != nil {
		return
	}
	for _, a := range l.Apps {
		path := a.ComposePath
		if path == "" || a.Status != "running" {
			continue
		}
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
			continue
		}
		c, err := dc.InspectContainer(ctx, a.Name)
		if err != nil {
			continue
		}
		state := docker.M(c, "State")
		if r, _ := state["Restarting"].(bool); r || docker.S(docker.M(state, "Health"), "Status") == "unhealthy" {
			continue
		}
		if float64(s.Now().UnixNano())/1e9-ParseDockerTime(docker.S(state, "StartedAt")) < 120 {
			continue // vừa khởi động: chưa chắc đã ổn
		}
		if ChangedSinceCreated(path, c) {
			continue
		}
		s.SaveGood(a.Name, path, nil)
	}
}
