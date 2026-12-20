package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
)

// Rename = container.rename(name) (POST /containers/{id}/rename).
func (c *Client) Rename(ctx context.Context, id, name string) error {
	resp, err := c.Do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/rename", url.Values{"name": {name}}, nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// RemoveContainerOpts = container.remove(force=, v=). RemoveContainer vẫn luôn force=true (chỗ cũ đang dùng).
func (c *Client) RemoveContainerOpts(ctx context.Context, id string, force, volumes bool) error {
	q := url.Values{"force": {strconv.FormatBool(force)}, "v": {strconv.FormatBool(volumes)}}
	resp, err := c.Do(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id), q, nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// CreateContainerBody = POST /containers/create?name= với đúng body docker inspect đã lọc. Trả Id.
func (c *Client) CreateContainerBody(ctx context.Context, name string, body map[string]any) (string, error) {
	resp, err := c.Do(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, body)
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

// ConnectNetwork = api.connect_container_to_network (không gửi MAC — python _create_sync cũng không gửi).
func (c *Client) ConnectNetwork(ctx context.Context, network, container string, ep map[string]any) error {
	cfg := map[string]any{}
	if xs := stringList(ep["Aliases"]); len(xs) > 0 {
		cfg["Aliases"] = xs
	}
	if xs := stringList(ep["Links"]); len(xs) > 0 {
		cfg["Links"] = xs
	}
	if ipam, ok := ep["IPAMConfig"].(map[string]any); ok {
		out := map[string]any{}
		if s, _ := ipam["IPv4Address"].(string); s != "" {
			out["IPv4Address"] = s
		}
		if s, _ := ipam["IPv6Address"].(string); s != "" {
			out["IPv6Address"] = s
		}
		if len(out) > 0 {
			cfg["IPAMConfig"] = out
		}
	}
	if opts, ok := ep["DriverOpts"].(map[string]any); ok && len(opts) > 0 {
		cfg["DriverOpts"] = opts
	}
	resp, err := c.Do(ctx, http.MethodPost, "/networks/"+url.PathEscape(network)+"/connect", nil, map[string]any{
		"Container": container, "EndpointConfig": cfg,
	})
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func stringList(v any) []string {
	switch xs := v.(type) {
	case []any:
		var out []string
		for _, x := range xs {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return xs
	default:
		return nil
	}
}
