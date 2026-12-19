// Package docker = client Docker Engine API tối giản qua /var/run/docker.sock (net/http thuần, không kéo SDK) —
// thay docker-py của bản Python. Kết quả inspect giữ dạng JSON thô (map) như `attrs` của docker-py.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// APIVersion: phiên bản API gọi (Docker ≥ 20.10 hỗ trợ 1.41; daemon mới vẫn nhận).
const APIVersion = "v1.41"

// Client gọi Docker Engine API.
type Client struct {
	http *http.Client
	base string // http://docker (unix) hoặc http://host:port (tcp)
}

// ErrNotFound = docker.errors.NotFound (404 từ daemon).
var ErrNotFound = errors.New("not found")

// APIError = lỗi daemon trả về (mã ≠ 2xx), Message là câu của Docker.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("%d %s", e.Status, e.Message) }

// New theo DOCKER_HOST (unix:///…, tcp://host:port) như docker.from_env(); mặc định unix:///var/run/docker.sock.
func New() *Client {
	host := os.Getenv("DOCKER_HOST")
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	tr := &http.Transport{MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second}
	c := &Client{http: &http.Client{Transport: tr}}
	if strings.HasPrefix(host, "unix://") {
		sock := strings.TrimPrefix(host, "unix://")
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}
		c.base = "http://docker"
	} else {
		c.base = "http://" + strings.TrimPrefix(strings.TrimPrefix(host, "tcp://"), "http://")
	}
	return c
}

// Do gửi request; body != nil → JSON. Trả *http.Response đã kiểm tra mã (người gọi đóng Body).
func (c *Client) Do(ctx context.Context, method, path string, q url.Values, body any) (*http.Response, error) {
	u := c.base + "/" + APIVersion + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var m struct {
			Message string `json:"message"`
		}
		msg := strings.TrimSpace(string(b))
		if json.Unmarshal(b, &m) == nil && m.Message != "" {
			msg = m.Message
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, msg)
		}
		return nil, &APIError{Status: resp.StatusCode, Message: msg}
	}
	return resp, nil
}

func (c *Client) getJSON(ctx context.Context, path string, q url.Values, out any) error {
	resp, err := c.Do(ctx, http.MethodGet, path, q, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}

// Obj = một đối tượng JSON thô (attrs của docker-py).
type Obj = map[string]any

// M lấy map con (nil → map rỗng an toàn để đọc).
func M(o Obj, k string) Obj {
	if v, ok := o[k].(map[string]any); ok {
		return v
	}
	return Obj{}
}

// S lấy chuỗi ("" nếu không có / không phải chuỗi).
func S(o Obj, k string) string {
	v, _ := o[k].(string)
	return v
}

// Labels đọc map nhãn (giá trị chuỗi).
func Labels(o Obj) map[string]string {
	out := map[string]string{}
	for k, v := range o {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

// ContainerIDs = GET /containers/json?all=… (thứ tự của daemon: mới tạo trước).
func (c *Client) ContainerIDs(ctx context.Context, all bool) ([]string, error) {
	var list []struct{ Id string }
	q := url.Values{}
	if all {
		q.Set("all", "1")
	}
	if err := c.getJSON(ctx, "/containers/json", q, &list); err != nil {
		return nil, err
	}
	ids := make([]string, len(list))
	for i, x := range list {
		ids[i] = x.Id
	}
	return ids, nil
}

// Containers = client.containers.list(all=True): mỗi container đã inspect (container bị xoá giữa chừng thì bỏ qua).
func (c *Client) Containers(ctx context.Context, all bool) ([]Obj, error) {
	ids, err := c.ContainerIDs(ctx, all)
	if err != nil {
		return nil, err
	}
	out := make([]Obj, 0, len(ids))
	for _, id := range ids {
		o, err := c.InspectContainer(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

// InspectContainer = GET /containers/{id}/json.
func (c *Client) InspectContainer(ctx context.Context, id string) (Obj, error) {
	var o Obj
	err := c.getJSON(ctx, "/containers/"+url.PathEscape(id)+"/json", nil, &o)
	return o, err
}

// InspectImage = GET /images/{id}/json.
func (c *Client) InspectImage(ctx context.Context, id string) (Obj, error) {
	var o Obj
	err := c.getJSON(ctx, "/images/"+url.PathEscape(id)+"/json", nil, &o)
	return o, err
}

// Name = container.name (bỏ "/" đầu).
func Name(o Obj) string { return strings.TrimLeft(S(o, "Name"), "/") }

// ShortID = 12 ký tự đầu của Id.
func ShortID(o Obj) string {
	id := S(o, "Id")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// ImageTags = image.tags (bỏ "<none>:<none>").
func ImageTags(img Obj) []string {
	var out []string
	if a, ok := img["RepoTags"].([]any); ok {
		for _, t := range a {
			if s, ok := t.(string); ok && s != "<none>:<none>" {
				out = append(out, s)
			}
		}
	}
	return out
}

// ImageShortID = image.short_id ("sha256:" + 12 ký tự).
func ImageShortID(img Obj) string {
	id := S(img, "Id")
	if strings.HasPrefix(id, "sha256:") && len(id) >= 19 {
		return id[:19]
	}
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// Action = start / stop / restart / kill (stop / restart chờ 15 s như bản Python).
func (c *Client) Action(ctx context.Context, id, action string) error {
	q := url.Values{}
	switch action {
	case "stop", "restart":
		q.Set("t", "15")
	case "start", "kill":
	default:
		return fmt.Errorf("Unsupported action: %s", action)
	}
	resp, err := c.Do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/"+action, q, nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
