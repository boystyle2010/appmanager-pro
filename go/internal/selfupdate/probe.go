package selfupdate

import (
	"fmt"
	"time"
)

// probePy = PROBE trong self_update_helper.py (exec python -c trong container mới).
const probePy = "import urllib.request,sys\n" +
	"try:\n" +
	"    r=urllib.request.urlopen('http://127.0.0.1:8000/login',timeout=5)\n" +
	"    sys.exit(0 if r.status<500 else 1)\n" +
	"except Exception:\n" +
	"    sys.exit(1)\n"

// ProbeView = một lần nhìn container (inspect + exit code của probe /login).
type ProbeView struct {
	Status     string
	Health     string
	Restarting bool
	Restarts   int
	ExitCode   int
	Probe      int // 0 = /login trả < 500
}

// WaitHealthy = wait_healthy(). sleep của người gọi phải làm now() tiến lên, nếu không vòng lặp không dừng.
func WaitHealthy(window int, now func() time.Time, sleep func(time.Duration), look func() (ProbeView, error)) (bool, string) {
	if now == nil {
		now = time.Now
	}
	if sleep == nil {
		sleep = time.Sleep
	}
	start := now()
	var firstOK time.Time
	last := "unknown"
	for now().Sub(start) < time.Duration(window)*time.Second {
		sleep(3 * time.Second)
		v, err := look()
		if err != nil {
			last = "container not found (" + err.Error() + ")"
			continue
		}
		health := v.Health
		if health == "" {
			health = "-"
		}
		last = fmt.Sprintf("status=%s health=%s restarts=%d", v.Status, health, v.Restarts)
		if v.Restarting || v.Restarts > 0 {
			return false, "Container keeps restarting (" + last + ")"
		}
		if v.Status == "exited" || v.Status == "dead" {
			return false, fmt.Sprintf("Container stopped with exit code %d", v.ExitCode)
		}
		if v.Health == "unhealthy" {
			return false, "Healthcheck reports unhealthy"
		}
		if v.Status != "running" {
			continue
		}
		if v.Probe == 0 {
			if firstOK.IsZero() {
				firstOK = now()
			} else if now().Sub(firstOK) >= 5*time.Second {
				return true, "Web UI answers"
			}
		} else {
			firstOK = time.Time{}
		}
	}
	return false, fmt.Sprintf("Web UI did not answer within %ds (%s)", window, last)
}
