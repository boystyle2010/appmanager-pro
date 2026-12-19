package monitor

import (
	"context"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

// PruneOptions = tham số của prune_docker_resources().
type PruneOptions struct {
	Images, AllUnusedImages, BuildCache, Containers, Volumes bool
}

// Prune = prune_docker_resources(): dọn container đã dừng / image / build cache / volume theo lựa chọn, rồi đọc lại
// dung lượng. Lỗi ở container / image / volume dừng cả lượt (như Python); lỗi build cache chỉ ghi vào details.
func Prune(ctx context.Context, dc *docker.Client, o PruneOptions) (jsonx.Ordered, error) {
	var total int64
	details := jsonx.Ordered{}
	if o.Containers {
		res, err := dc.PruneContainers(ctx)
		if err != nil {
			return nil, err
		}
		total += res.SpaceReclaimed
		details = append(details, jsonx.KV{Key: "containers", Val: jsonx.Ordered{
			{Key: "removed", Val: len(res.ContainersDeleted)}, {Key: "freed", Val: FormatBytes2(res.SpaceReclaimed)}}})
	}
	if o.Images {
		res, err := dc.PruneImages(ctx, !o.AllUnusedImages)
		if err != nil {
			return nil, err
		}
		total += res.SpaceReclaimed
		details = append(details, jsonx.KV{Key: "images", Val: jsonx.Ordered{
			{Key: "removed", Val: len(res.ImagesDeleted)}, {Key: "freed", Val: FormatBytes2(res.SpaceReclaimed)}}})
	}
	if o.BuildCache {
		if res, err := dc.PruneBuilds(ctx); err != nil {
			details = append(details, jsonx.KV{Key: "build_cache", Val: jsonx.Ordered{{Key: "error", Val: pyx.Cut(err.Error(), 120)}}})
		} else {
			total += res.SpaceReclaimed
			details = append(details, jsonx.KV{Key: "build_cache", Val: jsonx.Ordered{{Key: "freed", Val: FormatBytes2(res.SpaceReclaimed)}}})
		}
	}
	if o.Volumes {
		res, err := dc.PruneVolumes(ctx)
		if err != nil {
			return nil, err
		}
		total += res.SpaceReclaimed
		details = append(details, jsonx.KV{Key: "volumes", Val: jsonx.Ordered{
			{Key: "removed", Val: len(res.VolumesDeleted)}, {Key: "freed", Val: FormatBytes2(res.SpaceReclaimed)}}})
	}
	storage, err := DiskUsage(ctx, dc)
	if err != nil {
		return nil, err
	}
	return jsonx.Ordered{{Key: "ok", Val: true}, {Key: "freed_bytes", Val: total}, {Key: "freed_display", Val: FormatBytes2(total)},
		{Key: "details", Val: details}, {Key: "storage", Val: storage}}, nil
}
