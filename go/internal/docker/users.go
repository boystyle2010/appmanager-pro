package docker

import (
	"context"
	"os"
	"strings"
)

// ImageUser = một phần tử của image_users_sync(): container đang dùng một image.
type ImageUser struct {
	Name, Status, Project string
	IsSelf                bool
}

// ImageUsers = image_users_sync(image_id, exclude): container (trừ exclude) đang dùng image này.
// Thứ tự = thứ tự daemon (mới tạo trước), như containers.list(all=True).
func (c *Client) ImageUsers(ctx context.Context, imageID, exclude string) ([]ImageUser, error) {
	if c == nil || imageID == "" {
		return nil, nil
	}
	host, _ := os.Hostname()
	list, err := c.Containers(ctx, true)
	if err != nil {
		return nil, err
	}
	var out []ImageUser
	for _, o := range list {
		name := Name(o)
		if name == exclude || S(o, "Image") != imageID {
			continue
		}
		labels := Labels(M(M(o, "Config"), "Labels"))
		id := S(o, "Id")
		out = append(out, ImageUser{
			Name: name, Status: S(M(o, "State"), "Status"), Project: labels["com.docker.compose.project"],
			IsSelf: (host != "" && strings.HasPrefix(id, host)) || name == "appmanager-pro",
		})
	}
	return out, nil
}

func bindCovers(src, path string) bool {
	src = strings.TrimRight(src, "/")
	path = strings.TrimRight(path, "/")
	if src == "" || path == "" {
		return false
	}
	return src == path || strings.HasPrefix(src, path+"/") || strings.HasPrefix(path, src+"/")
}

// MountUsers = mount_users_sync(path, exclude): container khác đang bind-mount đúng thư mục, con hoặc cha.
func (c *Client) MountUsers(ctx context.Context, path, exclude string) ([]string, error) {
	if c == nil || path == "" {
		return nil, nil
	}
	list, err := c.Containers(ctx, true)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, o := range list {
		name := Name(o)
		if name == exclude {
			continue
		}
		mounts, _ := o["Mounts"].([]any)
		for _, raw := range mounts {
			m, _ := raw.(Obj)
			if S(m, "Type") == "bind" && bindCovers(S(m, "Source"), path) {
				out = append(out, name)
				break
			}
		}
	}
	return out, nil
}
