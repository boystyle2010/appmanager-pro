package vulnscan

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/pyx"
)

var (
	versionRe = regexp.MustCompile(`(?m)^Version:\s*(\S+)`)
	dbRe      = regexp.MustCompile(`(?s)Vulnerability DB:.*?UpdatedAt:\s*(\S+ \S+)`)
)

func (s *Service) runVersion(ctx context.Context) jsonx.Ordered {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, s.bin(), "--version", "--cache-dir", s.cache()).Output()
	ver, upd := "", ""
	if m := versionRe.FindSubmatch(out); m != nil {
		ver = string(m[1])
	}
	if m := dbRe.FindSubmatch(out); m != nil {
		upd = pyx.Cut(string(m[1]), 16)
	}
	return jsonx.Ordered{{Key: "version", Val: ver}, {Key: "db_updated", Val: upd}}
}

// writeBin ghi binary qua file tạm .new rồi đổi tên (0755).
func (s *Service) writeBin(src io.Reader) error {
	tmp := s.bin() + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, src); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, s.bin())
}

// splitRef = repo, tag của TRIVY_IMAGE (dấu ":" chỉ tính ở phần sau "/" cuối).
func splitRef(ref string) (string, string) {
	last := ref
	if i := strings.LastIndexByte(ref, '/'); i >= 0 {
		last = ref[i+1:]
	}
	if strings.Contains(last, ":") {
		i := strings.LastIndexByte(ref, ':')
		repo, tag := ref[:i], ref[i+1:]
		if tag == "" {
			tag = "latest"
		}
		return repo, tag
	}
	return ref, "latest"
}

// fromImage = _from_image(): amd64 / arm64 — chép binary từ image aquasec/trivy, xoá image sau khi chép.
func (s *Service) fromImage(ctx context.Context) (string, error) {
	ref := s.Getenv("TRIVY_IMAGE")
	if ref == "" {
		ref = "aquasec/trivy:latest"
	}
	s.setState(func(st *state) { st.InstallStep = "pull" })
	repo, tag := splitRef(ref)
	id, err := s.Docker.PullImage(ctx, repo, tag)
	if err != nil {
		return "", err
	}
	s.setState(func(st *state) { st.InstallStep = "extract" })
	cid, err := s.Docker.CreateContainer(ctx, id, []string{"/bin/true"})
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	err = s.Docker.CopyFileFromContainer(ctx, cid, "/usr/local/bin/trivy", "trivy", &buf)
	_ = s.Docker.RemoveContainer(context.WithoutCancel(ctx), cid)
	if err != nil {
		return "", err
	}
	if err := s.writeBin(&buf); err != nil {
		return "", err
	}
	_ = s.Docker.RemoveImage(ctx, id) // ~200 MB, không cần nữa
	return ref, nil
}

// fromGitHub = _from_github(): armv7 — bản Linux-ARM từ GitHub Releases, kiểm SHA-256 theo file checksums.
func (s *Service) fromGitHub(ctx context.Context) (string, error) {
	hc := &http.Client{Timeout: 120 * time.Second}
	get := func(u string, hdr map[string]string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return nil, err
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("Client error '%d %s' for url '%s'", resp.StatusCode, http.StatusText(resp.StatusCode), u)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 512<<20))
	}
	raw, err := get("https://api.github.com/repos/aquasecurity/trivy/releases/latest", map[string]string{"Accept": "application/vnd.github+json"})
	if err != nil {
		return "", err
	}
	var rel struct {
		Tag string `json:"tag_name"`
	}
	if err := json.Unmarshal(raw, &rel); err != nil || rel.Tag == "" {
		return "", errors.New("'tag_name'")
	}
	ver := strings.TrimLeft(rel.Tag, "v")
	name := "trivy_" + ver + "_Linux-ARM.tar.gz"
	base := "https://github.com/aquasecurity/trivy/releases/download/" + rel.Tag + "/"
	s.setState(func(st *state) { st.InstallStep = "download" })
	sums, err := get(base+"trivy_"+ver+"_checksums.txt", nil)
	if err != nil {
		return "", err
	}
	want := ""
	for _, ln := range strings.Split(string(sums), "\n") {
		if t := strings.TrimSpace(ln); strings.HasSuffix(t, name) {
			if f := strings.Fields(t); len(f) > 0 {
				want = f[0]
			}
			break
		}
	}
	blob, err := get(base+name, nil)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(blob)
	if want == "" || hex.EncodeToString(sum[:]) != want {
		return "", errors.New("Checksum of the downloaded Trivy does not match — not installed")
	}
	gz, err := gzip.NewReader(bytes.NewReader(blob))
	if err != nil {
		return "", err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			return "", fmt.Errorf("\"filename 'trivy' not found\"")
		}
		if h.Name == "trivy" {
			if err := s.writeBin(tr); err != nil {
				return "", err
			}
			return base + name, nil
		}
	}
}

// Install = install(): cài / cập nhật Trivy + tải cơ sở dữ liệu lỗ hổng (chạy nền). Lỗi ghi vào state.install_error.
func (s *Service) Install(ctx context.Context) {
	s.mu.Lock()
	if s.state.Installing {
		s.mu.Unlock()
		return
	}
	s.state.Installing, s.state.InstallError, s.state.InstallStep = true, "", "start"
	s.mu.Unlock()
	defer s.setState(func(st *state) { st.Installing, st.InstallStep = false, "" })
	err := func() error {
		if err := os.MkdirAll(s.cache(), 0o755); err != nil {
			return err
		}
		var source string
		var err error
		if s.Arch() == "arm" {
			source, err = s.fromGitHub(ctx)
		} else {
			source, err = s.fromImage(ctx)
		}
		if err != nil {
			return err
		}
		s.setState(func(st *state) { st.InstallStep = "database" })
		dctx, cancel := context.WithTimeout(ctx, 900*time.Second)
		defer cancel()
		cmd := exec.CommandContext(dctx, s.bin(), "image", "--download-db-only", "--cache-dir", s.cache(), "--quiet")
		var so, se bytes.Buffer
		cmd.Stdout, cmd.Stderr = &so, &se
		if err := cmd.Run(); err != nil {
			var ee *exec.ExitError
			if !errors.As(err, &ee) {
				return err
			}
			msg := se.String()
			if msg == "" {
				msg = so.String()
			}
			if msg == "" {
				msg = "Could not download the vulnerability database"
			}
			r := []rune(pyx.Strip(msg))
			if len(r) > 300 {
				r = r[len(r)-300:]
			}
			return errors.New(string(r))
		}
		info := s.runVersion(ctx)
		info = append(info, jsonx.KV{Key: "source", Val: source}, jsonx.KV{Key: "installed_at", Val: s.unix()})
		txt, _ := jsonx.Dumps(info, jsonx.Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "})
		return s.DB.SetSetting(InfoSetting, txt)
	}()
	if err != nil {
		slog.Error("trivy install failed", "err", err)
		s.setState(func(st *state) { st.InstallError = pyx.Cut(err.Error(), 300) })
	}
}

// Uninstall = uninstall(): xoá thư mục trivy + thông tin.
func (s *Service) Uninstall() error {
	_ = os.RemoveAll(s.Dir)
	return s.DB.SetSetting(InfoSetting, "{}")
}
