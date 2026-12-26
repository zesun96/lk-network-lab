// Command qa runs either the private HTTPS test portal or a bounded media worker.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/go-logr/logr"
	"github.com/livekit/protocol/logger"
	sdk "github.com/livekit/server-sdk-go/v2"

	"lk-network-lab/internal/qa"
	"lk-network-lab/internal/traffic"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
func run() error {
	role := flag.String("role", "portal", "portal or worker")
	flag.Parse()
	sdk.SetLogger(logger.LogRLogger(logr.Discard()))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	get := os.Getenv
	target := traffic.Target{URL: get("QA_SFU"), Key: get("LIVEKIT_API_KEY"), Secret: get("LIVEKIT_API_SECRET")}
	if target.URL == "" || target.Key == "" || len(target.Secret) < 32 {
		return errors.New("missing QA backend configuration")
	}
	pattern, err := traffic.Load("dist/qa.ivf")
	if err != nil {
		return err
	}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 55 * time.Second, MaxHeaderBytes: 32 << 10, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}, ErrorLog: log.New(io.Discard, "", 0)}
	var listener net.Listener
	switch *role {
	case "portal":
		limits, err := qa.LoadLimits(get)
		if err != nil {
			return err
		}
		cfg := qa.Config{Limits: limits, Listen: get("QA_LISTEN"), OperatorIP: get("QA_OPERATOR_IP"), Subnet: get("QA_SUBNET"), State: "state/portal", Bundle: "dist/qa.js",
			OperatorSecret: get("QA_OPERATOR_SECRET"), ReadKey: get("OBSERVER_ADMIN_KEY"), IngestKey: get("OBSERVER_INGEST_KEY"), Collector: get("QA_COLLECTOR"), Lab: get("QA_LAB"),
			MediaPort: 17882, Target: target, Pattern: pattern, KernelSocket: get("QA_KERNEL"), WorkerFile: get("QA_WORKERS"), DeviceListen: get("QA_DEVICE_LISTEN"), DeviceSFU: get("QA_DEVICE_SFU")}
		s, err := qa.New(ctx, cfg)
		if err != nil {
			return err
		}
		srv.Handler = s
		srv.Addr = cfg.Listen
	case "worker":
		secret := get("QA_WORKER_SECRET")
		if len(secret) < 32 {
			return errors.New("worker token required")
		}
		srv.Handler = traffic.Handler(target, pattern, secret)
		srv.Addr = get("QA_WORKER_ADDR")
		if srv.Addr == "" {
			path := "state/worker.sock"
			if f, err := os.Lstat(path); err == nil {
				if f.Mode()&os.ModeSocket == 0 {
					return errors.New("unexpected worker socket path")
				}
				if c, e := net.DialTimeout("unix", path, time.Second); e == nil {
					c.Close()
					return errors.New("worker already running")
				}
				if err := os.Remove(path); err != nil {
					return err
				}
			}
			listener, err = net.Listen("unix", path)
			if err != nil {
				return err
			}
			defer listener.Close()
			if err := os.Chmod(path, 0600); err != nil {
				return err
			}
		} else {
			host, _, err := net.SplitHostPort(srv.Addr)
			if err != nil || !net.ParseIP(host).IsPrivate() {
				return errors.New("worker requires a private TLS address")
			}
		}
	default:
		return fmt.Errorf("unknown role %q", *role)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	if listener == nil {
		certDir := "state/tls"
		err = srv.ListenAndServeTLS(filepath.Join(certDir, "server.crt"), filepath.Join(certDir, "server.key"))
	} else {
		err = srv.Serve(listener)
	}
	if err == http.ErrServerClosed {
		<-done
		return nil
	}
	return err
}
