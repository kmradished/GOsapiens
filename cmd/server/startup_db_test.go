//go:build dbintegration

package main

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kmradished/GOsapiens/internal/postgres"
	"github.com/kmradished/GOsapiens/internal/webserver"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSetupListenerFailureClosesDatabasePool(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Fatal("TEST_DATABASE_URL is required for -tags=dbintegration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	observer, err := postgres.Open(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	connectionConfig, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatal("invalid TEST_DATABASE_URL")
	}
	name := fmt.Sprintf("failed_setup_%d", time.Now().UnixNano())
	connectionConfig.ConnConfig.RuntimeParams["application_name"] = name
	t.Setenv("DATABASE_URL", connectionConfig.ConnString())
	cfg, err := webserver.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	cfg.Addr = occupied.Addr().String()
	r, err := assemble(ctx, cfg)
	if r != nil || err == nil || !strings.Contains(err.Error(), "listen:") {
		t.Fatalf("resources=%v error=%v", r, err)
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var connections int
		if err := observer.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE application_name = $1", name).Scan(&connections); err != nil {
			t.Fatal(err)
		}
		if connections == 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("setup left %d database connections", connections)
		case <-ticker.C:
		}
	}
}
