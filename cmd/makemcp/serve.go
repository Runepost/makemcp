package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/runepost/makemcp/internal/gateway"
	"github.com/runepost/makemcp/internal/makefile"
	"github.com/runepost/makemcp/internal/pin"
	"github.com/runepost/makemcp/internal/sandbox"
	"github.com/runepost/makemcp/internal/server"
)

const (
	minTokenLen = 32
	// shutdownGrace is how long running calls may finish after SIGINT/SIGTERM.
	shutdownGrace = 10 * time.Second
	// stopRunsTimeout bounds the wait for stopped runs to exit; it covers the
	// runner's SIGTERM-to-SIGKILL grace plus its pipe and leftover handling.
	stopRunsTimeout = 15 * time.Second
)

func isLoopback(bind string) bool {
	h := strings.Trim(bind, "[]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func runServe(o *options, path string, stderr io.Writer) error {
	logOut := stderr
	if o.logFile != "" {
		f, err := os.OpenFile(o.logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		logOut = f
	}
	logger := slog.New(slog.NewTextHandler(logOut, nil))

	token := os.Getenv("MAKEMCP_TOKEN")
	_ = os.Unsetenv("MAKEMCP_TOKEN")
	if token != "" && len(token) < minTokenLen {
		return fmt.Errorf("MAKEMCP_TOKEN must be at least %d characters (try: openssl rand -hex 32)", minTokenLen)
	}
	loopback := isLoopback(o.bind)
	if !loopback && token == "" {
		return errors.New("MAKEMCP_TOKEN is required when binding to a non-loopback address")
	}
	if (o.tlsCert == "") != (o.tlsKey == "") {
		return errors.New("--tls-cert and --tls-key must be given together")
	}
	mode, err := pin.ParseMode(o.pin)
	if err != nil {
		return err
	}
	if mode == pin.Working && !loopback {
		return errors.New("--pin working is only allowed on a loopback bind address")
	}
	if o.defaultNetwork != "host" && o.defaultNetwork != "none" {
		return fmt.Errorf("invalid --default-network %q (use host or none)", o.defaultNetwork)
	}
	if loopback && token == "" {
		logger.Warn("no MAKEMCP_TOKEN set: requests are not authenticated")
	}
	if !loopback && o.tlsCert == "" {
		logger.Warn("serving plain HTTP on a non-loopback address: the bearer token crosses the network in clear text; use a TLS proxy or --tls-cert/--tls-key")
	}

	src, err := makefile.Resolve(path)
	if err != nil {
		return err
	}
	sb, err := sandbox.Select(o.sandbox)
	if err != nil {
		return err
	}
	store, err := pin.DefaultStore()
	if err != nil {
		return err
	}
	gw, err := gateway.New(gateway.Config{
		Source: src, Pin: mode, Store: store, Sandbox: sb,
		DefaultNetwork: o.defaultNetwork, AllowUnenforced: o.allowUnenforced, Logger: logger,
	})
	if err != nil {
		return err
	}
	for _, t := range gw.AllTools() {
		if t.Hidden != "" {
			logger.Warn("tool hidden", "tool", t.Name, "reason", t.Hidden)
		}
	}

	srv := server.New(server.Config{
		Gateway: gw, Token: token, AllowOrigins: o.allowOrigins, Version: version, Logger: logger,
	})
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// No WriteTimeout: a call may legitimately run for up to an hour.
	}
	httpSrv.RegisterOnShutdown(srv.CloseStreams)

	ln, err := net.Listen("tcp", net.JoinHostPort(strings.Trim(o.bind, "[]"), strconv.Itoa(o.port)))
	if err != nil {
		return err
	}
	scheme := "http"
	if o.tlsCert != "" {
		scheme = "https"
	}
	logger.Info("listening", "url", scheme+"://"+ln.Addr().String()+"/mcp",
		"makefile", src.File, "pin", string(mode), "sandbox", sb.Name(), "tools", len(gw.Tools()))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)

	errc := make(chan error, 1)
	go func() {
		if o.tlsCert != "" {
			errc <- httpSrv.ServeTLS(ln, o.tlsCert, o.tlsKey)
		} else {
			errc <- httpSrv.Serve(ln)
		}
	}()

	for {
		select {
		case <-hup:
			if err := gw.Reload(); err != nil {
				logger.Error("reload failed; keeping the previous tool set", "error", err)
				continue
			}
			logger.Info("reloaded", "tools", len(gw.Tools()))
			srv.NotifyToolsChanged()
		case <-ctx.Done():
			logger.Info("shutting down")
			// Stop accepting connections and give running calls time to finish.
			sctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
			defer cancel()
			if err := httpSrv.Shutdown(sctx); err != nil {
				logger.Warn("calls still running; stopping them")
			}
			// Stop whatever is still running and wait for it, so no target
			// outlives the gateway. Runs get SIGTERM, then SIGKILL after 5s.
			kctx, kcancel := context.WithTimeout(context.Background(), stopRunsTimeout)
			defer kcancel()
			if err := gw.Shutdown(kctx); err != nil {
				logger.Error("could not stop every run", "error", err)
			}
			_ = httpSrv.Close()
			return nil
		case err := <-errc:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		}
	}
}
