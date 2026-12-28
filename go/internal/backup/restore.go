package backup

import (
	"context"
	"errors"
	"fmt"
	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/boystyle2010/appmanager-pro/go/internal/compose"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// metaStr = str(meta.get(k) or "") cho giá trị chuỗi; FIX-19: kiểu khác (sửa tay) coi như rỗng.
func metaStr(meta jsonx.Ordered, k string) string {
	v, _ := meta.Get(k)
	s, _ := v.(string)
	return s
}

func metaHas(meta jsonx.Ordered, k string) bool {
	v, ok := meta.Get(k)
	return ok && v != nil
}

// splitRef = _split_ref(ref): (repo, tag) — "" khi không có / là digest.
func splitRef(ref string) (string, string) {
	if ref == "" || strings.Contains(ref, "@") {
		return "", ""
	}
	last := ref[strings.LastIndex(ref, "/")+1:]
	if strings.Contains(last, ":") {
		i := strings.LastIndex(ref, ":")
		return ref[:i], ref[i+1:]
	}
	return ref, "latest"
}

var versionTagRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

// pullPrevious = _pull_previous_image(): image cũ đã bị xoá → tải lại theo digest đã lưu, rồi theo tag phiên bản.
func (s *Service) pullPrevious(ctx context.Context, meta jsonx.Ordered, log *[]string) string {
	repo, _ := splitRef(metaStr(meta, "image_ref"))
	if repo == "" {
		return ""
	}
	var cands []string
	if d := metaStr(meta, "image_digest"); d != "" {
		cands = append(cands, repo+"@"+d)
	}
	version := pyx.Strip(pyx.Str(metaAny(meta, "version")))
	if version != "" && versionTagRe.MatchString(version) && !strings.HasPrefix(version, "build-") {
		cands = append(cands, repo+":"+version)
		if !strings.HasPrefix(version, "v") {
			cands = append(cands, repo+":v"+version)
		}
	}
	for _, ref := range cands {
		*log = append(*log, "Pulling "+ref+" ...")
		cctx, cancel := context.WithTimeout(ctx, 900*time.Second)
		cmd := exec.CommandContext(cctx, "docker", "pull", ref)
		var out, errb strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		cancel()
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) {
			*log = append(*log, "  failed: "+err.Error())
			continue
		}
		if err == nil {
			if id := s.Docker.ImageID(ctx, ref); id != "" {
				*log = append(*log, "  OK ("+cut(id, 19)+")")
				return id
			}
		}
		msg := errb.String()
		if strings.TrimSpace(msg) == "" {
			msg = out.String()
		}
		lines := strings.Split(strings.TrimSpace(msg), "\n")
		last := "?"
		if len(lines) > 0 && lines[len(lines)-1] != "" {
			last = lines[len(lines)-1]
		}
		*log = append(*log, "  failed: "+cut(last, 200))
	}
	return ""
}

func metaAny(meta jsonx.Ordered, k string) any {
	v, _ := meta.Get(k)
	if !pyx.Truthy(v) {
		return ""
	}
	return v
}

// cut = s[:n] (theo ký tự).
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// restoreVersion = _restore_version(): đưa compose + image về đúng lúc sao lưu. Trả (đã tạo lại container, thông báo).
func (s *Service) restoreVersion(ctx context.Context, meta jsonx.Ordered, name, currentImageID string, log *[]string) (bool, string, error) {
	imageID := metaStr(meta, "image_id")
	imageRef := metaStr(meta, "image_ref")
	composePath := metaStr(meta, "compose_path")
	service := metaStr(meta, "service")
	composeV, hasCompose := meta.Get("compose_text")
	composeText, isText := composeV.(string)
	hasCompose = hasCompose && isText
	if pyx.Truthy(metaAny(meta, "run_snapshot")) && composePath == "" {
		if s.RunRestore == nil {
			return false, "", errors.New("restoring a docker run container's version is not available in this build yet")
		}
		return s.RunRestore(ctx, meta, currentImageID, log)
	}
	if composePath == "" || !isFile(composePath) || service == "" {
		if imageID != "" && imageID != currentImageID {
			return false, "Image was not changed: docker-compose.yml of the app is unknown.", nil
		}
		return false, "", nil
	}
	// App chạy từ nhiều file compose: phải đọc được đủ các file rồi mới tạo lại (thiếu một file là mất cấu hình trong đó)
	var saved []string // các file lúc sao lưu
	if files, _ := metaAny(meta, "compose_files").([]any); len(files) > 0 {
		for _, f := range files {
			saved = append(saved, pyx.Str(f))
		}
	}
	const unchanged = "Image and docker-compose.yml were not changed: "
	var now []string // các file app đang chạy
	if s.Lookup != nil {
		path, manage, found, err := s.Lookup(ctx, name)
		if err != nil {
			return false, "", err
		}
		if found && path != "" {
			now = []string{path}
			if s.ComposeFiles != nil {
				if many := s.ComposeFiles(name); len(many) > 1 {
					now = many
				}
			}
			i := slices.IndexFunc(now, func(f string) bool { return pyx.Realpath(f) == pyx.Realpath(composePath) })
			if i < 0 {
				return false, unchanged + "the backup is for " + composePath + ", but this app now runs from " + strings.Join(now, ", "), nil
			}
			composePath = now[i]
		}
		if found && path == "" && manage == "compose" || !found && len(saved) > 0 {
			names := saved
			if len(names) == 0 {
				names = []string{composePath}
			}
			return false, unchanged + "this app runs from several compose files and they cannot all be used: " + strings.Join(names, ", "), nil
		}
	}
	base, err := s.ComposeCmd(composePath, name)
	if err != nil {
		return false, unchanged + err.Error(), nil
	}
	if len(now) == 0 {
		now = []string{composePath}
	}
	if len(saved) == 0 {
		saved = []string{composePath}
	}
	if !sameFiles(saved, now) {
		*log = append(*log, "The app runs from other compose files than when it was backed up; using the current ones: "+strings.Join(now, ", "))
	}
	current, err := pyx.ReadText(composePath)
	if err != nil {
		return false, "", err
	}
	composeDiffers := hasCompose && composeText != current
	imageDiffers := imageID != "" && imageID != currentImageID
	if !composeDiffers && !imageDiffers {
		*log = append(*log, "Image and docker-compose.yml already match the backup.")
		return false, "", nil
	}
	var notes []string
	if imageDiffers {
		repo, tag := splitRef(imageRef)
		version := pyx.Str(metaAny(meta, "version"))
		if version == "" {
			version = imageRef
		}
		source := s.Docker.ImageID(ctx, imageID)
		if source != "" {
			source = imageID
		} else {
			*log = append(*log, fmt.Sprintf("Image %s (%s) is not on this host.", cut(imageID, 19), version))
			source = s.pullPrevious(ctx, meta, log)
		}
		switch {
		case source != "" && repo != "":
			if err := s.Docker.TagImage(ctx, source, repo, tag); err != nil {
				return false, "", err
			}
			*log = append(*log, fmt.Sprintf("Tagged %s as %s:%s", cut(source, 19), repo, tag))
			notes = append(notes, "image "+version+" restored")
		case !composeDiffers:
			*log = append(*log, "Previous image could not be restored.")
			return false, fmt.Sprintf("Image %s is not available (removed from host and not pullable from the registry).", version), nil
		default:
			notes = append(notes, "image "+version+" unavailable")
		}
	}
	if composeDiffers {
		if err := pyx.WriteOver(bakPath(composePath), current); err != nil {
			return false, "", err
		}
		if err := pyx.WriteText(composePath, composeText); err != nil {
			return false, "", err
		}
		*log = append(*log, "docker-compose.yml restored (current file saved as .bak)")
		notes = append(notes, "docker-compose.yml restored")
	} else if imageDiffers {
		changed, err := setComposeImage(composePath, service, imageRef)
		if err != nil {
			return false, "", err
		}
		if changed {
			*log = append(*log, "Image reference in docker-compose.yml reverted (previous file saved as .bak)")
		}
	}
	if err := apps.CheckComposeFiles(base, name); err != nil {
		return false, "", err
	}
	args := append(base, "up", "-d", "--force-recreate", "--no-deps", service)
	*log = append(*log, "$ "+strings.Join(args, " "))
	cctx, cancel := context.WithTimeout(ctx, 600*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, args[0], args[1:]...)
	cmd.Dir = filepath.Dir(composePath)
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	if text := strings.TrimSpace(out.String() + errb.String()); text != "" {
		r := []rune(text)
		*log = append(*log, string(r[max(0, len(r)-1500):]))
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return false, "", fmt.Errorf("Recreating the container failed (exit %d).", ee.ExitCode())
	} else if err != nil {
		return false, "", err
	}
	msg := strings.Join(notes, "; ")
	if msg != "" {
		r, n := utf8.DecodeRuneInString(msg)
		msg = string(unicode.ToUpper(r)) + msg[n:] + "."
	}
	return true, msg, nil
}

// sameFiles: cùng một bộ file (không kể thứ tự).
func sameFiles(a, b []string) bool {
	in := func(x, y []string) bool {
		return !slices.ContainsFunc(x, func(f string) bool { return !slices.Contains(y, f) })
	}
	return in(a, b) && in(b, a)
}

func bakPath(p string) string { return filepath.Join(filepath.Dir(p), filepath.Base(p)+".bak") }

// setComposeImage = _set_compose_image(): sửa image của service trong compose (file cũ lưu .bak). Có đổi → true.
func setComposeImage(path, service, ref string) (bool, error) {
	text, err := pyx.ReadText(path)
	if err != nil {
		return false, err
	}
	out, changed := compose.SetServiceImage(text, service, ref)
	if !changed {
		return false, nil
	}
	if err := pyx.WriteOver(bakPath(path), text); err != nil {
		return false, err
	}
	return true, pyx.WriteText(path, out)
}

func move(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	return exec.Command("mv", "-f", src, dst).Run() // khác ổ đĩa: shutil.move
}

// restoreSelected = _restore_selected(): chỉ thay các file thuộc diện sao lưu; file log hiện có giữ nguyên.
func restoreSelected(f, dest, previous string, meta jsonx.Ordered) error {
	var roots []string
	if v, ok := meta.Get("roots"); ok {
		if xs, ok := v.([]any); ok {
			for _, x := range xs {
				if s, ok := x.(string); ok {
					roots = append(roots, s)
				}
			}
		}
	}
	fileMax := int64(DefaultFileMaxMB * 1024 * 1024)
	if n, ok := pyx.Int(metaAny(meta, "file_max_bytes")); ok && n != 0 {
		fileMax = n
	}
	if lexists(previous) {
		if err := os.RemoveAll(previous); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(previous, 0o777); err != nil {
		return err
	}
	members, err := safeMembers(f, dest)
	if err != nil {
		return err
	}
	inBackup := map[string]bool{}
	var order []string
	for _, m := range members {
		if !m.isDir() {
			n := filepath.Clean(m.name)
			if !inBackup[n] {
				order = append(order, n)
			}
			inBackup[n] = true
		}
	}
	type mv struct{ saved, original string }
	var moved []mv
	undo := func() {
		for i := len(moved) - 1; i >= 0; i-- {
			_ = move(moved[i].saved, moved[i].original)
		}
	}
	// 1) File hiện tại thuộc diện sao lưu: chuyển sang pre-restore (sẽ được thay bằng bản trong sao lưu)
	for _, e := range walkWanted(dest, roots, fileMax, nil) {
		if e.Dir || IsLog(e.Rel) {
			continue
		}
		rel := filepath.Clean(e.Rel)
		if exists(e.Path) || isSymlink(e.Path) {
			if err := move(e.Path, filepath.Join(previous, rel)); err != nil {
				undo()
				return err
			}
			moved = append(moved, mv{filepath.Join(previous, rel), e.Path})
		}
	}
	// 2) File trong sao lưu hiện có ở chỗ khác diện (vd đã lớn hơn giới hạn): cũng giữ lại bản hiện tại
	keepLogs := map[string]bool{}
	for _, rel := range order {
		p := filepath.Join(dest, rel)
		if (exists(p) || isSymlink(p)) && !isDir(p) {
			if IsLog(rel) {
				keepLogs[rel] = true // log hiện có → giữ nguyên, không lấy bản cũ
				continue
			}
			if err := move(p, filepath.Join(previous, rel)); err != nil {
				undo()
				return err
			}
			moved = append(moved, mv{filepath.Join(previous, rel), p})
		}
	}
	if err := extract(f, dest, func(m member) bool { return !keepLogs[filepath.Clean(m.name)] }); err != nil {
		undo()
		return err
	}
	return nil
}

// restoreWholeFolder = _restore_whole_folder(): bản sao lưu cũ (không có "roots") = cả thư mục.
func restoreWholeFolder(f, dest, previous string) error {
	if lexists(previous) {
		if err := os.RemoveAll(previous); err != nil {
			return err
		}
	}
	if lexists(dest) {
		if err := os.Rename(dest, previous); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(dest, 0o777); err != nil {
		return err
	}
	_, err := safeMembers(f, dest)
	if err == nil {
		err = extract(f, dest, func(member) bool { return true })
	}
	if err != nil {
		os.RemoveAll(dest)
		if lexists(previous) {
			_ = os.Rename(previous, dest)
		}
		return err
	}
	return nil
}
