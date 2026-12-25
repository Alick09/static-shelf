// Static Shelf serves a directory of static pages, one folder per page.
package main

import (
	"context"
	"errors"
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

	"github.com/Alick09/static-shelf/internal/server"
	"github.com/Alick09/static-shelf/internal/store"
)

// version is set at build time.
var version = "dev"

type config struct {
	addr     string
	pagesDir string
	dataDir  string
	server   server.Config
}

func main() {
	run := serve
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "healthcheck":
			run = healthcheck
		case "version":
			fmt.Println(version)
			return
		default:
			fmt.Fprintf(os.Stderr, "unknown command %q; available: healthcheck, version\n", os.Args[1])
			os.Exit(2)
		}
	}
	if err := run(); err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}

func serve() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	pages, err := store.Open(cfg.pagesDir, cfg.dataDir)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("%w (the process runs as %d:%d and needs write access)", err, os.Getuid(), os.Getgid())
		}
		return err
	}
	defer pages.Close()

	srv := &http.Server{
		Addr:              cfg.addr,
		Handler:           server.New(pages, cfg.server),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()

	slog.Info("static-shelf started", "version", version, "addr", cfg.addr, "pages", cfg.pagesDir)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	slog.Info("static-shelf stopped")
	return nil
}

func loadConfig() (config, error) {
	cfg := config{
		addr:     env("LISTEN_ADDR", ":8080"),
		pagesDir: env("PAGES_DIR", "/pages"),
		dataDir:  os.Getenv("DATA_DIR"),
	}

	password := os.Getenv("MASTER_PASSWORD")
	if file := os.Getenv("MASTER_PASSWORD_FILE"); file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			return cfg, fmt.Errorf("read MASTER_PASSWORD_FILE: %w", err)
		}
		password = strings.TrimRight(string(raw), "\r\n")
	}
	if password == "" {
		return cfg, errors.New("set MASTER_PASSWORD or MASTER_PASSWORD_FILE; the dashboard cannot run without a password")
	}
	cfg.server.MasterPassword = password

	megabytes, err := strconv.ParseInt(env("MAX_UPLOAD_MB", "512"), 10, 32)
	if err != nil || megabytes < 1 {
		return cfg, errors.New("MAX_UPLOAD_MB must be a positive whole number")
	}
	cfg.server.MaxUpload = megabytes << 20

	if cfg.server.TrustProxy, err = strconv.ParseBool(env("TRUST_PROXY", "false")); err != nil {
		return cfg, errors.New("TRUST_PROXY must be true or false")
	}
	return cfg, nil
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// healthcheck lets Docker probe the server without a shell or curl.
func healthcheck() error {
	host, port, err := net.SplitHostPort(env("LISTEN_ADDR", ":8080"))
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/-/health")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: %s", resp.Status)
	}
	return nil
}
