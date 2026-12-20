package docker

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// StopWait = container.stop(timeout=t) của docker-py (POST /containers/{id}/stop?t=…).
func (c *Client) StopWait(ctx context.Context, id string, seconds int) error {
	resp, err := c.Do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/stop", url.Values{"t": {strconv.Itoa(seconds)}}, nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// TagImage = image.tag(repo, tag=tag) (POST /images/{id}/tag).
func (c *Client) TagImage(ctx context.Context, id, repo, tag string) error {
	resp, err := c.Do(ctx, http.MethodPost, "/images/"+url.PathEscape(id)+"/tag", url.Values{"repo": {repo}, "tag": {tag}}, nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// ImageID = client.images.get(ref).id ("" nếu không có / lỗi) — _image_exists của app_backup.
func (c *Client) ImageID(ctx context.Context, ref string) string {
	if ref == "" {
		return ""
	}
	img, err := c.InspectImage(ctx, ref)
	if err != nil {
		return ""
	}
	id, _ := img["Id"].(string)
	return id
}
