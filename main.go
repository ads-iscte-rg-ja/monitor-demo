// Command monitor-demo is an application monitored by the Monitor, for live
// demos. Its page sets how many records it writes per level through the Go SDK
// and shows what happened to each: stored by the remote, waiting in the app
// while the remote is down, or dropped. /health answers central's probe.
package main

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	monitorsdk "github.com/ads-iscte-rg-ja/monitor-go-sdk"

	"monitor-demo/internal/config"
	"monitor-demo/internal/traffic"
	"monitor-demo/internal/web"
)

//go:embed frontend
var embedded embed.FS

// keptRecords is how many records the page lists.
const keptRecords = 200

func main() { os.Exit(run()) }

func run() int {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	events := &traffic.Events{}
	// If the remote is not running yet, Open still succeeds: the client
	// registers in the background and queues the records meanwhile.
	client, err := monitorsdk.Open(ctx, monitorsdk.Config{
		AgentSocket: cfg.AgentSocket, App: cfg.App, Environment: cfg.Environment,
		QueueLimit: cfg.QueueLimit, OnError: events.Record,
	})
	if err != nil {
		logger.Error("open the SDK client", "error", err)
		return 1
	}
	generator := traffic.NewGenerator(client, traffic.NewJournal(keptRecords), events)
	frontend, err := fs.Sub(embedded, "frontend")
	if err != nil {
		return closeClient(logger, client, 1)
	}
	handler, err := web.New(web.Options{
		Frontend: frontend, Traffic: generator, Crash: crash, Logger: logger,
		App: cfg.App, Environment: cfg.Environment, AgentSocket: cfg.AgentSocket, DashboardURL: cfg.DashboardURL,
		SDKVersion: monitorsdk.Version, QueueLimit: cfg.QueueLimit,
	})
	if err != nil {
		logger.Error("prepare the page", "error", err)
		return closeClient(logger, client, 1)
	}
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		logger.Error("listen", "address", cfg.Addr, "error", err)
		return closeClient(logger, client, 1)
	}
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: time.Minute,
	}
	logger.Info("monitor-demo started", "page", pageURL(listener.Addr()), "health", pageURL(listener.Addr())+"health",
		"agent_socket", cfg.AgentSocket, "central", cfg.DashboardURL, "app", cfg.App, "environment", cfg.Environment)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var workers sync.WaitGroup
	workers.Go(func() { generator.Run(runCtx) })
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()

	exit := 0
	select {
	case <-ctx.Done():
	case err := <-served:
		logger.Error("the page server stopped", "error", err)
		exit = 1
	}
	stop() // a second Ctrl-C quits at once
	cancel()
	logger.Info("stopping: the page goes away, then the client closes cleanly, so no death is reported")
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 2*time.Second)
	if err := server.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Warn("stop the page server", "error", err)
	}
	cancelShutdown()
	workers.Wait()
	return closeClient(logger, client, exit)
}

// closeClient delivers what it can within a few seconds and ends the instance,
// so the remote reports no death.
func closeClient(logger *slog.Logger, client *monitorsdk.Client, exit int) int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Close(ctx); err != nil {
		logger.Warn("closed, but not everything reached the remote", "error", err)
		return exit
	}
	logger.Info("closed: every record reached the remote")
	return exit
}

// crash ends the process with an unrecovered panic, from its own goroutine
// (web runs it so): the Go runtime writes the crash output that the SDK set up,
// and the remote reports an app_crash.
func crash() {
	time.Sleep(300 * time.Millisecond) // let the page's request finish
	panic("monitor-demo: crash requested from the page")
}

// pageURL is the page's address on this machine.
func pageURL(addr net.Addr) string {
	if tcp, ok := addr.(*net.TCPAddr); ok {
		return "http://localhost:" + strconv.Itoa(tcp.Port) + "/"
	}
	return "http://" + addr.String() + "/"
}
