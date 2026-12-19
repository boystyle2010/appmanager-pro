package docker

import (
	"archive/tar"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
)

// PullImage = client.images.pull(repo, tag): tải image (đọc hết luồng tiến trình; lỗi trong luồng = lỗi).
// Trả ID image sau khi tải.
func (c *Client) PullImage(ctx context.Context, repo, tag string) (string, error) {
	q := url.Values{"fromImage": {repo}, "tag": {tag}}
	resp, err := c.Do(ctx, "POST", "/images/create", q, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var m struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &m) == nil && m.Error != "" {
			return "", &APIError{Status: 500, Message: m.Error}
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	img, err := c.InspectImage(ctx, repo+":"+tag)
	if err != nil {
		return "", err
	}
	id, _ := img["Id"].(string)
	return id, nil
}

// CreateContainer = client.containers.create(image, entrypoint=[…]) (không chạy). Trả ID.
func (c *Client) CreateContainer(ctx context.Context, image string, entrypoint []string) (string, error) {
	resp, err := c.Do(ctx, "POST", "/containers/create", nil, map[string]any{"Image": image, "Entrypoint": entrypoint})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// RemoveContainer = container.remove(force=True).
func (c *Client) RemoveContainer(ctx context.Context, id string) error {
	resp, err := c.Do(ctx, "DELETE", "/containers/"+url.PathEscape(id), url.Values{"force": {"true"}}, nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// RemoveImage = client.images.remove(id, force=False).
func (c *Client) RemoveImage(ctx context.Context, id string) error {
	resp, err := c.Do(ctx, "DELETE", "/images/"+url.PathEscape(id), url.Values{"force": {"false"}}, nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// CopyFileFromContainer = container.get_archive(path) rồi lấy 1 file trong tar (tên = phần cuối của path), ghi vào w.
func (c *Client) CopyFileFromContainer(ctx context.Context, id, path, member string, w io.Writer) error {
	resp, err := c.Do(ctx, "GET", "/containers/"+url.PathEscape(id)+"/archive", url.Values{"path": {path}}, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	tr := tar.NewReader(resp.Body)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("\"filename '%s' not found\"", member) // KeyError của tarfile.getmember
		}
		if err != nil {
			return err
		}
		if h.Name == member {
			_, err = io.Copy(w, tr)
			return err
		}
	}
}
