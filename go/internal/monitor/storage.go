package monitor

import (
	"context"
	"strconv"
	"strings"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
)

// FormatBytes2 = format_bytes() của system_prune.py ("512 B", "1.50 GB").
func FormatBytes2(n int64) string {
	size := float64(max(0, n))
	for _, unit := range []string{"B", "KB", "MB", "GB", "TB"} {
		if size < 1024.0 || unit == "TB" {
			if unit == "B" {
				return strconv.FormatFloat(size, 'f', 0, 64) + " B"
			}
			return strconv.FormatFloat(size, 'f', 2, 64) + " " + unit
		}
		size /= 1024.0
	}
	return "0 B"
}

func list(o docker.Obj, k string) []docker.Obj {
	a, _ := o[k].([]any)
	out := make([]docker.Obj, 0, len(a))
	for _, x := range a {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		} else {
			out = append(out, docker.Obj{})
		}
	}
	return out
}

func nonNeg(v any) int64 { return max(0, docker.Int(v)) }

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	}
	i, f, ok := docker.Num(v)
	if ok {
		return i != 0 || f != 0
	}
	return true
}

// DiskUsage = get_docker_disk_usage(): dung lượng Docker + phần có thể giải phóng.
func DiskUsage(ctx context.Context, dc *docker.Client) (jsonx.Ordered, error) {
	df, err := dc.DiskUsage(ctx)
	if err != nil {
		return nil, err
	}
	images, containers, volumes, cacheItems := list(df, "Images"), list(df, "Containers"), list(df, "Volumes"), list(df, "BuildCache")

	// 1. Image: rác (<none>) và mọi image không container nào dùng
	var imgTotal, dangN, dangSz, unusedN, unusedSz int64
	for _, img := range images {
		sz, shared := nonNeg(img["Size"]), nonNeg(img["SharedSize"])
		eff := max(0, sz-shared)
		if raw, ok := img["SharedSize"]; !ok || raw == nil || docker.Int(raw) < 0 {
			eff = sz // -1 = Docker chưa tính
		}
		if docker.Int(img["Containers"]) == 0 {
			unusedN++
			unusedSz += eff
			tags, _ := img["RepoTags"].([]any)
			if len(tags) == 0 || (len(tags) == 1 && tags[0] == "<none>:<none>") {
				dangN++
				dangSz += eff
			}
		}
	}
	// 2. Container đã dừng
	var stopN, stopSz int64
	for _, c := range containers {
		st, _ := c["State"].(string)
		if strings.ToLower(st) != "running" {
			stopN++
			stopSz += nonNeg(c["SizeRw"])
		}
	}
	// 3. Build cache không dùng
	var cacheN, cacheSz int64
	for _, b := range cacheItems {
		if !truthy(b["InUse"]) {
			cacheN++
			cacheSz += nonNeg(b["Size"])
		}
	}
	// 4. Volume không container nào tham chiếu
	var volN, volSz int64
	for _, v := range volumes {
		u, _ := v["UsageData"].(map[string]any)
		ref := int64(-1)
		if r, ok := u["RefCount"]; ok && r != nil {
			ref = docker.Int(r)
		}
		if ref == 0 {
			volN++
			volSz += nonNeg(u["Size"])
		}
	}
	// Tổng image thật trên đĩa (layer chung tính 1 lần) — giống `docker system df`
	if layers := docker.Int(df["LayersSize"]); layers > 0 {
		imgTotal = layers
	} else {
		for _, img := range images {
			imgTotal += max(0, docker.Int(img["SharedSize"]))
		}
	}
	total := unusedSz + stopSz + cacheSz + volSz
	return jsonx.Ordered{
		{Key: "total_reclaimable_bytes", Val: total},
		{Key: "total_reclaimable", Val: FormatBytes2(total)},
		{Key: "images", Val: jsonx.Ordered{
			{Key: "total_count", Val: len(images)}, {Key: "total_size", Val: FormatBytes2(imgTotal)},
			{Key: "dangling_count", Val: dangN}, {Key: "dangling_bytes", Val: dangSz}, {Key: "dangling_size", Val: FormatBytes2(dangSz)},
			{Key: "unused_count", Val: unusedN}, {Key: "unused_bytes", Val: unusedSz}, {Key: "unused_size", Val: FormatBytes2(unusedSz)},
		}},
		{Key: "build_cache", Val: jsonx.Ordered{
			{Key: "count", Val: cacheN}, {Key: "reclaimable_bytes", Val: cacheSz}, {Key: "reclaimable_size", Val: FormatBytes2(cacheSz)},
		}},
		{Key: "containers", Val: jsonx.Ordered{
			{Key: "total_count", Val: len(containers)}, {Key: "stopped_count", Val: stopN},
			{Key: "reclaimable_bytes", Val: stopSz}, {Key: "reclaimable_size", Val: FormatBytes2(stopSz)},
		}},
		{Key: "volumes", Val: jsonx.Ordered{
			{Key: "total_count", Val: len(volumes)}, {Key: "unused_count", Val: volN},
			{Key: "reclaimable_bytes", Val: volSz}, {Key: "reclaimable_size", Val: FormatBytes2(volSz)},
		}},
	}, nil
}
