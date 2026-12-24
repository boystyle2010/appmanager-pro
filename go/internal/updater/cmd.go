package updater

import (
	"bufio"
	"context"
	"io"
	"os/exec"
	"strings"
	"time"
)

// CmdTimeout: lệnh docker / compose không có hạn riêng thì không được treo mãi.
const CmdTimeout = 20 * time.Minute

// AuthHint = AUTH_HINT của run_manager (docker pull từ chối đăng nhập).
const AuthHint = "[HINT] The registry refused access: this image needs a login. Run `docker login <registry>` on the " +
	"host and mount its credentials into AppManager (e.g. /root/.docker/config.json:/root/.docker/config.json:ro).\n"

// NeedsLogin = needs_login().
func NeedsLogin(output string) bool {
	low := strings.ToLower(output)
	for _, k := range []string{"unauthorized", "authentication required", "denied: requested access",
		"pull access denied", "no basic auth credentials", "403 forbidden"} {
		if strings.Contains(low, k) {
			return true
		}
	}
	return false
}

// RunCmd = _run_cmd_stream(): stdout+stderr từng dòng (kể cả \\n), mã thoát. Gợi ý đăng nhập khi bị từ chối.
func (u *Service) RunCmd(ctx context.Context, cmd []string, cwd string, log func(string)) int {
	if u.Run != nil {
		return u.Run(ctx, cmd, cwd, log)
	}
	if len(cmd) == 0 {
		log("exec: no command\n")
		return 127
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, CmdTimeout)
		defer cancel()
	}
	c := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
	c.Dir = cwd
	r, w := io.Pipe()
	c.Stdout, c.Stderr = w, w
	if err := c.Start(); err != nil {
		log(err.Error() + "\n")
		return 127
	}
	done := make(chan struct{})
	go func() {
		_ = c.Wait()
		_ = w.Close()
		close(done)
	}()
	var all strings.Builder
	rd := bufio.NewReader(r)
	for {
		line, err := readLine(rd)
		if line != "" {
			log(line)
			all.WriteString(line)
		}
		if err != nil {
			break
		}
	}
	<-done
	if ctx.Err() == context.DeadlineExceeded {
		log("\n[ERROR] command timed out\n")
		return 124
	}
	rc := 0
	if c.ProcessState != nil {
		rc = c.ProcessState.ExitCode()
	}
	if rc != 0 && NeedsLogin(all.String()) {
		log(AuthHint)
	}
	return rc
}

func readLine(r *bufio.Reader) (string, error) {
	var buf []byte
	for {
		b, err := r.ReadSlice('\n')
		buf = append(buf, b...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if len(buf) == 0 && err != nil {
			return "", err
		}
		return replaceUTF8(buf), err
	}
}
