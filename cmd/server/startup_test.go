package main

import (
	"context"
	"errors"
	"github.com/kmradished/GOsapiens/internal/webserver"
	"net"
	"strings"
	"testing"
	"time"
)

func TestAssembleRejectsMissingDatabaseConfiguration(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	cfg, err := webserver.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	r, err := assemble(context.Background(), cfg)
	if err == nil || r != nil || !strings.Contains(err.Error(), "DATABASE_URL is required") {
		t.Fatalf("resources=%v error=%v", r, err)
	}
}

func TestAssembleDoesNotTransferCanceledSetup(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://gosapiens:example-secret@127.0.0.1:1/gosapiens?sslmode=disable")
	cfg, err := webserver.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := assemble(ctx, cfg)
	if r != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("resources=%v error=%v", r, err)
	}
	if strings.Contains(err.Error(), "example-secret") {
		t.Fatal("startup error exposes password")
	}
}

func TestAssembleLimitsUnavailableDatabaseStartup(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	release := make(chan struct{})
	done := make(chan struct{})
	defer func() { close(release); _ = listener.Close(); <-done }()
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		<-release
	}()
	t.Setenv("DATABASE_URL", "postgres://gosapiens:example-secret@"+listener.Addr().String()+"/gosapiens?sslmode=disable")
	cfg, err := webserver.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.StartupTimeout = 100 * time.Millisecond
	parent, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := time.Now()
	r, err := assemble(parent, cfg)
	if r != nil || err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("resources=%v error=%v", r, err)
	}
	if time.Since(started) >= time.Second {
		t.Fatal("startup ignored its budget")
	}
	if strings.Contains(err.Error(), "example-secret") {
		t.Fatal("startup error exposes password")
	}
}
