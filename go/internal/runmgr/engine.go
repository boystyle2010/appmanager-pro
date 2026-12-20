package runmgr

import (
	"context"
	"errors"
	"sort"

	"github.com/boystyle2010/appmanager-pro/go/internal/docker"
)

var errNoDocker = errors.New("docker is not connected")

// DockerEngine gọi Docker Engine API thật. Test dùng Engine giả, không dùng kiểu này.
type DockerEngine struct{ C *docker.Client }

func (e DockerEngine) Inspect(ctx context.Context, name string) (docker.Obj, error) {
	if e.C == nil {
		return nil, errNoDocker
	}
	return e.C.InspectContainer(ctx, name)
}

func (e DockerEngine) InspectImage(ctx context.Context, ref string) (docker.Obj, error) {
	if e.C == nil {
		return nil, errNoDocker
	}
	return e.C.InspectImage(ctx, ref)
}

func (e DockerEngine) Remove(ctx context.Context, id string, force, volumes bool) error {
	if e.C == nil {
		return errNoDocker
	}
	return e.C.RemoveContainerOpts(ctx, id, force, volumes)
}

func (e DockerEngine) Stop(ctx context.Context, id string, timeout int) error {
	if e.C == nil {
		return errNoDocker
	}
	return e.C.StopWait(ctx, id, timeout)
}

func (e DockerEngine) Rename(ctx context.Context, id, newName string) error {
	if e.C == nil {
		return errNoDocker
	}
	return e.C.Rename(ctx, id, newName)
}

func (e DockerEngine) Start(ctx context.Context, id string) error {
	if e.C == nil {
		return errNoDocker
	}
	return e.C.Action(ctx, id, "start")
}

func (e DockerEngine) Create(ctx context.Context, name string, built Built) (string, error) {
	if e.C == nil {
		return "", errNoDocker
	}
	id, err := e.C.CreateContainerBody(ctx, name, built.Body)
	if err != nil {
		return "", err
	}
	// FIX-26: nối mạng phụ hỏng thì vẫn trả id đã tạo, để rollback xoá được (Python gán id sau khi
	// _create_sync return, nên lỗi connect làm mất id và để lại container mới).
	names := make([]string, 0, len(built.ExtraNetworks))
	for n := range built.ExtraNetworks {
		names = append(names, n)
	}
	sort.Strings(names) // thứ tự JSON của Docker không còn sau khi giải map; nối theo tên cho ổn định
	for _, n := range names {
		if cerr := e.C.ConnectNetwork(ctx, n, id, built.ExtraNetworks[n]); cerr != nil {
			return id, cerr
		}
	}
	return id, nil
}

func (e DockerEngine) List(ctx context.Context) ([]docker.Obj, error) {
	if e.C == nil {
		return nil, errNoDocker
	}
	return e.C.Containers(ctx, true)
}
