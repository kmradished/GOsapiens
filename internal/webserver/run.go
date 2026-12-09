package webserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

type Shutdown struct {
	Logger         *slog.Logger
	Admission      *Admission
	Readiness      *Readiness
	CancelRequests context.CancelFunc
	StopMonitor    context.CancelFunc
	MonitorDone    <-chan struct{}
}

func Run(stop context.Context, srv *http.Server, listener net.Listener, grace time.Duration) error {
	return RunManaged(stop, srv, listener, grace, Shutdown{})
}

func RunManaged(stop context.Context, srv *http.Server, listener net.Listener,
	grace time.Duration, shutdown Shutdown,
) error {
	served := make(chan error, 1)
	go func() { served <- srv.Serve(listener) }()
	var serveErr error
	alreadyStopped := false
	select {
	case serveErr = <-served:
		alreadyStopped = true
	case <-stop.Done():
	}

	if shutdown.Readiness != nil {
		shutdown.Readiness.Drain()
	}
	if shutdown.Admission != nil {
		shutdown.Admission.Drain()
	}
	if shutdown.StopMonitor != nil {
		shutdown.StopMonitor()
	}
	if shutdown.Logger != nil {
		shutdown.Logger.Info("drain started")
	}
	// Сигнал не отменяет активные запросы: сначала даём им завершиться.
	drain, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	var shutdownErr error
	if !alreadyStopped {
		shutdownErr = srv.Shutdown(drain)
	}
	if shutdownErr != nil && shutdown.Logger != nil {
		shutdown.Logger.Warn("grace period expired; canceling requests", "error", shutdownErr)
	}
	if shutdown.CancelRequests != nil {
		shutdown.CancelRequests()
	}
	if shutdownErr != nil || alreadyStopped {
		shutdownErr = errors.Join(shutdownErr, srv.Close())
	}
	if !alreadyStopped {
		serveErr = <-served
	}
	// Close не ждёт выхода обработчиков: это обязанность владельца.
	if shutdown.Admission != nil {
		shutdown.Admission.Wait()
	}
	if shutdown.MonitorDone != nil {
		<-shutdown.MonitorDone
	}
	if shutdown.Logger != nil {
		shutdown.Logger.Info("request handlers and monitor stopped")
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	if shutdownErr != nil {
		shutdownErr = fmt.Errorf("shutdown: %w", shutdownErr)
	}
	return errors.Join(serveErr, shutdownErr)
}
