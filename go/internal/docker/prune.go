package docker

import (
	"context"
	"encoding/json"
	"net/url"
)

// PruneResult = câu trả lời của POST /…/prune (SpaceReclaimed + danh sách đã xoá).
type PruneResult struct {
	SpaceReclaimed    int64
	ContainersDeleted []any
	ImagesDeleted     []any
	VolumesDeleted    []any
}

func (c *Client) prune(ctx context.Context, path string, q url.Values) (PruneResult, error) {
	var out PruneResult
	resp, err := c.Do(ctx, "POST", path, q, nil)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out, err
}

// PruneContainers = client.containers.prune().
func (c *Client) PruneContainers(ctx context.Context) (PruneResult, error) {
	return c.prune(ctx, "/containers/prune", nil)
}

// PruneImages = client.images.prune(filters={"dangling": dangling}) (docker-py viết bool thành "true" / "false").
func (c *Client) PruneImages(ctx context.Context, dangling bool) (PruneResult, error) {
	v := "false"
	if dangling {
		v = "true"
	}
	return c.prune(ctx, "/images/prune", url.Values{"filters": {`{"dangling": ["` + v + `"]}`}})
}

// PruneBuilds = client.api.prune_builds().
func (c *Client) PruneBuilds(ctx context.Context) (PruneResult, error) {
	return c.prune(ctx, "/build/prune", nil)
}

// PruneVolumes = client.volumes.prune() (không bộ lọc: Docker ≥ 23 chỉ xoá volume ẩn danh không dùng).
func (c *Client) PruneVolumes(ctx context.Context) (PruneResult, error) {
	return c.prune(ctx, "/volumes/prune", nil)
}
