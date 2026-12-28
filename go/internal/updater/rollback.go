package updater

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/apps"
	"github.com/boystyle2010/appmanager-pro/go/internal/backup"
	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// rollback = _rollback_to_previous. Giữ nguyên thứ tự log của bản Python.
func (u *Service) rollback(ctx context.Context, composePath, composeDir, service, name, imageRef, oldID, rollbackText string, log func(string), window int, dataBackup string, base []string) (bool, string) {
	log("\n==> New version is unhealthy. Rolling back to the previous version (app data is kept)...\n")
	composeChanged := false
	cur, err := pyx.ReadText(composePath)
	if err != nil {
		log(fmt.Sprintf("[ERROR] Cannot restore docker-compose.yml: %s\n", err.Error()))
	} else if cur != rollbackText {
		if werr := pyx.WriteText(composePath, rollbackText); werr != nil {
			log(fmt.Sprintf("[ERROR] Cannot restore docker-compose.yml: %s\n", werr.Error()))
		} else {
			composeChanged = true
			log("==> docker-compose.yml restored to the previous working version.\n")
		}
	}
	if oldID != "" {
		errText := u.retag(ctx, oldID, imageRef)
		if errText != "" {
			log(fmt.Sprintf("[WARN] Cannot re-tag previous image: %s\n", errText))
			// FIX-23: bản Python vẫn `compose up` khi gắn tag lỗi nhưng còn bản sao lưu. Tag (vd latest)
			// lúc đó vẫn trỏ vào image mới, nên lần "quay lui" chạy lại đúng bản hỏng. Chỉ tiếp tục khi
			// file compose đã trả về một tag khác (tag cũ vẫn còn trên máy).
			if !composeChanged {
				return false, "Cannot restore previous image: " + errText
			}
		} else {
			log(fmt.Sprintf("==> Previous image %s re-tagged as %s\n", cut19(oldID), imageRef))
		}
	} else if !composeChanged && dataBackup == "" {
		return false, "Previous image is unknown"
	}

	// base: lệnh đã dựng lúc bắt đầu cập nhật. Dựng lại ở đây có thể ra lệnh khác nếu danh sách app vừa được đọc lại
	cmd := append(slices.Clone(base), "up", "-d", "--force-recreate", "--no-deps")
	if service != "" {
		cmd = append(cmd, service)
	}
	recreate := func() (bool, string) {
		if err := apps.CheckComposeFiles(base, name); err != nil {
			return false, "Rollback was not started: " + err.Error()
		}
		log("$ " + strings.Join(cmd, " ") + "\n")
		rc := u.RunCmd(ctx, cmd, composeDir, log)
		if rc != 0 {
			return false, fmt.Sprintf("Rollback up failed (exit %d)", rc)
		}
		return u.WaitHealthy(ctx, name, log, window, nil)
	}
	ok, reason := recreate()
	if ok {
		log("==> Previous version is running with the current app data (nothing was restored).\n")
		return ok, reason
	}
	log(fmt.Sprintf("==> Previous version does not start with the current data: %s\n", reason))
	log(u.diag(ctx, name))
	if dataBackup == "" {
		return ok, reason
	}
	log(fmt.Sprintf("==> Restoring the app configuration backed up before the update (%s)...\n", dataBackup))
	res := u.restoreBackup(ctx, name, dataBackup)
	if !truthy(res, "ok") {
		log(fmt.Sprintf("[ERROR] Configuration restore failed: %s\n", strField(res, "error")))
		return false, reason + "; configuration restore failed"
	}
	log(fmt.Sprintf("==> %s\n", strField(res, "message")))
	ok, reason = recreate()
	if !ok {
		log(fmt.Sprintf("==> Previous version is not healthy either: %s\n", reason))
		log(u.diag(ctx, name))
	}
	return ok, reason
}

func (u *Service) retag(ctx context.Context, imageID, ref string) string {
	if u.Retag != nil {
		return u.Retag(ctx, imageID, ref)
	}
	repo, tag := SplitImageRef(ref)
	if repo == "" {
		return "Image is pinned by digest; cannot retag"
	}
	if u.Docker == nil {
		return "docker is not connected"
	}
	if err := u.Docker.TagImage(ctx, imageID, repo, tag); err != nil {
		return err.Error()
	}
	return ""
}

func (u *Service) restoreBackup(ctx context.Context, name, file string) any {
	if u.RestoreFn != nil {
		return u.RestoreFn(ctx, name, file)
	}
	if u.Backup == nil {
		return map[string]any{"ok": false, "error": "backup is not configured"}
	}
	res, err := u.Backup.Restore(ctx, name, file, backup.RestoreOptions{Start: false, Version: false})
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return res
}

func (u *Service) diag(ctx context.Context, name string) string {
	if u.Diag != nil {
		return u.Diag(ctx, name)
	}
	return u.Diagnostics(ctx, name)
}

func (u *Service) composeCmd(path, name string) ([]string, error) {
	if u.ComposeCmd != nil {
		return u.ComposeCmd(path, name)
	}
	if u.Apps != nil {
		return u.Apps.ComposeCmd(path, name)
	}
	return []string{"docker", "compose", "-f", path}, nil
}

func (u *Service) prune(ctx context.Context, oldID, newID string) string {
	if oldID == "" || oldID == newID {
		return ""
	}
	users, err := u.users(ctx, oldID)
	if err != nil {
		return ""
	}
	if len(users) > 0 {
		parts := make([]string, len(users))
		for i, usr := range users {
			parts[i] = fmt.Sprintf("%s (%s)", usr.Name, usr.Status)
		}
		return fmt.Sprintf("Old image %s kept: still used by %s", cut19(oldID), strings.Join(parts, ", "))
	}
	if err := u.removeImage(ctx, oldID); err != nil {
		return ""
	}
	return fmt.Sprintf("Removed unused old image %s", cut19(oldID))
}

func (u *Service) users(ctx context.Context, imageID string) ([]docker.ImageUser, error) {
	if u.Users != nil {
		return u.Users(ctx, imageID)
	}
	if u.Docker == nil {
		return nil, fmt.Errorf("docker is not connected")
	}
	return u.Docker.ImageUsers(ctx, imageID, "")
}

func (u *Service) removeImage(ctx context.Context, imageID string) error {
	if u.RemoveImage != nil {
		return u.RemoveImage(ctx, imageID)
	}
	if u.Docker == nil {
		return fmt.Errorf("docker is not connected")
	}
	return u.Docker.RemoveImage(ctx, imageID)
}
