package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/runmgr"
)

// RestoreRun = _restore_run_version(): đưa image + cấu hình container docker run về đúng lúc sao lưu.
func (s *Service) RestoreRun(ctx context.Context, meta jsonx.Ordered, currentImageID string, log *[]string) (bool, string, error) {
	if s.Docker == nil {
		return false, "", errors.New("docker is not connected")
	}
	if log == nil {
		buf := []string{}
		log = &buf
	}
	raw, _ := meta.Get("run_snapshot")
	snap := runmgrSnap(raw)
	attrs := asObj(snap["attrs"])
	name := strings.TrimLeft(strOf(attrs["Name"]), "/")
	imageID := metaStr(meta, "image_id")
	imageRef := metaStr(meta, "image_ref")
	if imageRef == "" {
		imageRef = strOf(asObj(attrs["Config"])["Image"])
	}
	version := metaStr(meta, "version")
	if version == "" {
		version = imageRef
	}
	_, ierr := s.Docker.InspectContainer(ctx, name)
	exists := ierr == nil
	if exists && imageID != "" && imageID == currentImageID {
		cur, err := s.Docker.InspectContainer(ctx, name)
		if err == nil && !runmgr.SettingsDiffer(cur, attrs) {
			*log = append(*log, "Image and container settings already match the backup.")
			return false, "", nil
		}
		*log = append(*log, "Container settings differ from the backup; recreating with the backed-up settings")
	}
	sourceID := ""
	if imageID != "" && s.Docker.ImageID(ctx, imageID) != "" {
		sourceID = imageID
	}
	if imageID != "" && sourceID == "" {
		*log = append(*log, fmt.Sprintf("Image %s (%s) is not on this host.", cut(imageID, 19), version))
		sourceID = s.pullPrevious(ctx, meta, log)
	}
	if sourceID == "" {
		return false, fmt.Sprintf("Image %s is not available (removed from host and not pullable from the registry).", version), nil
	}
	repo, tag := splitRef(imageRef)
	if repo != "" {
		if err := s.Docker.TagImage(ctx, sourceID, repo, tag); err != nil {
			return false, "", err
		}
		*log = append(*log, fmt.Sprintf("Tagged %s as %s:%s", cut(sourceID, 19), repo, tag))
	}
	ref := imageRef
	if ref == "" {
		ref = sourceID
	}
	ok, msg := runmgr.RecreateFromSnapshot(ctx, runmgr.DockerEngine{C: s.Docker}, s.DataDir, name, snap, ref, log, nil)
	if !ok {
		return false, "", errors.New(msg)
	}
	return true, fmt.Sprintf("Image %s and container settings restored.", version), nil
}

func runmgrSnap(v any) map[string]any { return asObj(v) }

func asObj(v any) map[string]any {
	if v == nil {
		return map[string]any{}
	}
	if m, ok := v.(map[string]any); ok {
		return m
	}
	b, err := json.Marshal(v)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func strOf(v any) string {
	s, _ := v.(string)
	return s
}
