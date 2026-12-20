package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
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

// ExecCode = container.exec_run(cmd).exit_code. Lỗi tạo / chạy exec → trả lỗi (người gọi coi như mã 1).
func (c *Client) ExecCode(ctx context.Context, id string, cmd []string) (int, error) {
	resp, err := c.Do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/exec", nil, map[string]any{
		"AttachStdout": false, "AttachStderr": false, "Cmd": cmd,
	})
	if err != nil {
		return 1, err
	}
	var created struct {
		ID string
	}
	err = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	if err != nil {
		return 1, err
	}
	resp, err = c.Do(ctx, http.MethodPost, "/exec/"+url.PathEscape(created.ID)+"/start", nil, map[string]any{"Detach": true})
	if err != nil {
		return 1, err
	}
	resp.Body.Close()
	deadline := time.Now().Add(12 * time.Second)
	for {
		var ins struct {
			Running  bool
			ExitCode int
		}
		if err := c.getJSON(ctx, "/exec/"+url.PathEscape(created.ID)+"/json", nil, &ins); err != nil {
			return 1, err
		}
		if !ins.Running {
			return ins.ExitCode, nil
		}
		if time.Now().After(deadline) {
			return 1, context.DeadlineExceeded
		}
		time.Sleep(200 * time.Millisecond)
	}
}
