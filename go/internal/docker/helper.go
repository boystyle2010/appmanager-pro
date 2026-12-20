package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// HelperSpec = các tham số containers.run(...) mà container phụ dùng (detach=True).
type HelperSpec struct {
	Name, Image, WorkingDir string
	Entrypoint, Cmd, Env    []string
	Binds                   []string // "host:container:ro"
	NetworkMode             string
	Labels                  map[string]string
	RestartName             string
	RestartMax              int
}

// RunHelper = client.containers.run(..., detach=True): tạo + chạy, trả ID.
func (c *Client) RunHelper(ctx context.Context, h HelperSpec) (string, error) {
	host := map[string]any{"Binds": h.Binds, "NetworkMode": h.NetworkMode}
	if h.RestartName != "" {
		host["RestartPolicy"] = map[string]any{"Name": h.RestartName, "MaximumRetryCount": h.RestartMax}
	}
	body := map[string]any{"Image": h.Image, "Cmd": h.Cmd, "Labels": h.Labels, "HostConfig": host}
	if h.WorkingDir != "" {
		body["WorkingDir"] = h.WorkingDir
	}
	if len(h.Env) > 0 {
		body["Env"] = h.Env
	}
	if h.Entrypoint != nil {
		body["Entrypoint"] = h.Entrypoint
	}
	resp, err := c.Do(ctx, "POST", "/containers/create", url.Values{"name": {h.Name}}, body)
	if err != nil {
		return "", err
	}
	var out struct {
		ID string `json:"Id"`
	}
	err = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if err != nil {
		return "", err
	}
	r2, err := c.Do(ctx, "POST", "/containers/"+out.ID+"/start", nil, nil)
	if err != nil {
		return out.ID, err
	}
	r2.Body.Close()
	return out.ID, nil
}

// WaitContainer = container.wait(timeout=…): StatusCode khi container dừng; quá giờ = lỗi.
func (c *Client) WaitContainer(ctx context.Context, id string, timeout time.Duration) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := c.Do(ctx, "POST", "/containers/"+url.PathEscape(id)+"/wait", nil, nil)
	if err != nil {
		return -1, err
	}
	defer resp.Body.Close()
	var out struct{ StatusCode int64 }
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return -1, err
	}
	return out.StatusCode, nil
}

// OutputOf = container.logs(stdout=…, stderr=…) của container không TTY: nối các khung của luồng được chọn.
func (c *Client) OutputOf(ctx context.Context, id string, stdout, stderr bool) ([]byte, error) {
	q := url.Values{"stdout": {strconv.FormatBool(stdout)}, "stderr": {strconv.FormatBool(stderr)}}
	resp, err := c.Do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs", q, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	hdr := make([]byte, 8)
	for {
		if _, err := io.ReadFull(resp.Body, hdr); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return buf.Bytes(), nil
			}
			return nil, err
		}
		n := int64(binary.BigEndian.Uint32(hdr[4:]))
		if _, err := io.CopyN(&buf, resp.Body, n); err != nil {
			return nil, err
		}
	}
}
