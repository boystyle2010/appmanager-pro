// amp — AppManager Pro bản Go (đang chuyển từ Python, xem docs/go/PLAN.md).
//
//	amp                 chạy máy chủ web (mặc định :8000, đổi bằng AMP_LISTEN hoặc -listen)
//	amp healthcheck     kiểm tra máy chủ đang chạy (cho HEALTHCHECK của Docker)
//	amp version         in số phiên bản
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "time/tzdata" // TZ=Asia/Ho_Chi_Minh chạy được cả khi image không có tzdata (distroless)

	"github.com/boystyle2010/appmanager-pro/go/internal/config"
	"github.com/boystyle2010/appmanager-pro/go/internal/datasetup"
	"github.com/boystyle2010/appmanager-pro/go/internal/db"
	"github.com/boystyle2010/appmanager-pro/go/internal/httpapi"
	"github.com/boystyle2010/appmanager-pro/go/internal/jsonx"
	"github.com/boystyle2010/appmanager-pro/go/internal/secrets"
	"github.com/boystyle2010/appmanager-pro/go/internal/selfupdate"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve(args)
	case "healthcheck":
		err = healthcheck(args)
	case "data-scan": // container phụ quét thư mục Data (host "/" ở /host, chỉ đọc)
		depth := 6
		if len(args) > 0 {
			if depth, err = strconv.Atoi(args[0]); err != nil {
				break
			}
		}
		err = printJSON(anyList(datasetup.ScanHost("/host", depth)))
	case "data-check":
		if len(args) == 0 {
			err = fmt.Errorf("data-check: missing path")
			break
		}
		err = printJSON(datasetup.CheckHost("/host", args[0]))
	case "version":
		cfg, e := config.Load()
		if e != nil {
			fmt.Println(config.Version)
			return
		}
		fmt.Println(cfg.Version)
	case "self-update-helper":
		os.Exit(selfupdate.HelperMain())
	default:
		err = fmt.Errorf("unknown command %q (serve, healthcheck, version, data-scan, data-check, self-update-helper)", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "amp:", err)
		os.Exit(1)
	}
}

func serve(args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	fs.StringVar(&cfg.Listen, "listen", cfg.Listen, "address to listen on (host:port)")
	tlsCert := fs.String("tls-cert", "", "PEM certificate; with -tls-key the server speaks HTTPS")
	tlsKey := fs.String("tls-key", "", "PEM private key")
	fs.Parse(args)
	if (*tlsCert == "") != (*tlsKey == "") {
		return fmt.Errorf("tls-cert and tls-key must be set together")
	}

	if err := cfg.EnsureDataDir(); err != nil {
		return err
	}
	d, err := db.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Init(cfg.ResetAuth); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	box, err := secrets.Load(cfg.SecretDir, cfg.AppDataDir, d)
	recovery := ""
	if err != nil && errors.Is(err, secrets.ErrKeyUnavailable) {
		recovery = err.Error()
		d.Secrets = secrets.Locked{}
		slog.Error("secret key unavailable; open /secret-recovery to restore a configuration backup", "err", err)
	} else if err != nil {
		return err
	} else {
		d.Secrets = box
		if err := secrets.Migrate(d); err != nil {
			return fmt.Errorf("seal secrets: %w", err)
		}
	}
	if d.ResetApplied {
		slog.Warn("RESET_AUTH=true: all accounts were removed and every session signed out — create a new administrator on the login page, then remove RESET_AUTH")
	} else if cfg.ResetAuth {
		slog.Warn("RESET_AUTH=true is still set but was already applied once; accounts were NOT removed again (remove the variable)")
	}
	srv, err := httpapi.New(cfg, d)
	if err != nil {
		return err
	}
	hs := &http.Server{Addr: cfg.Listen, Handler: srv, ReadHeaderTimeout: 20 * time.Second}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	slog.Info("AppManager Pro started", "version", cfg.Version, "build", srv.BuildID, "listen", ln.Addr().String(),
		"data", cfg.DataDir, "web", cfg.WebDir)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if recovery != "" {
		srv.EnableRecovery(recovery, ctx)
	} else {
		srv.Start(ctx)
	}
	defer srv.Stop()
	errc := make(chan error, 1)
	go func() {
		if *tlsCert != "" {
			errc <- hs.ServeTLS(ln, *tlsCert, *tlsKey)
			return
		}
		errc <- hs.Serve(ln)
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		slog.Info("shutting down")
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := hs.Shutdown(sctx); err != nil {
			slog.Warn("shutdown", "err", err)
		}
	}
	return nil
}

func healthcheck(args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ExitOnError)
	url := fs.String("url", "http://127.0.0.1:8000/login", "URL to check")
	fs.Parse(args)
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get(*url)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

func anyList(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

// printJSON in một dòng như json.dumps của Python.
func printJSON(v any) error {
	out, err := jsonx.Dumps(v, jsonx.Options{EnsureASCII: true, ItemSep: ", ", KeySep: ": "})
	if err == nil {
		fmt.Println(out)
	}
	return err
}
