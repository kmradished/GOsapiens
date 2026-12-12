package webserver_test

import (
	"strings"
	"testing"
	"time"

	"github.com/kmradished/GOsapiens/internal/webserver"
)

func TestLoadConfig(t *testing.T) {
	t.Setenv("HTTP_ADDR", "127.0.0.1:9090")
	t.Setenv("PROFILE_URL", "http://127.0.0.1:9091")
	t.Setenv("COMMAND_TIMEOUT", "950ms")
	t.Setenv("PROFILE_MAX_BYTES", "2048")
	t.Setenv("RECOMMENDATION_WORKERS", "1")
	cfg, err := webserver.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "127.0.0.1:9090" || cfg.ProfileURL != "http://127.0.0.1:9091" ||
		cfg.CommandTimeout != 950*time.Millisecond || cfg.ProfileMaxBytes != 2048 || cfg.RecommendationWorkers != 1 {
		t.Fatalf("environment settings were lost: %+v", cfg)
	}
}

func TestLoadConfigRejectsInvalidSettings(t *testing.T) {
	for _, tc := range []struct{ name, value string }{
		{"HTTP_ADDR", "wrong address"},
		{"PROFILE_URL", "file:///tmp/profiles"},
		{"PROFILE_URL", "http://"},
		{"COMMAND_TIMEOUT", "0s"},
		{"CLIENT_TIMEOUT", "later"},
		{"SHUTDOWN_TIMEOUT", "-1s"},
		{"PROFILE_MAX_BYTES", "0"},
		{"MAX_ACTIVE_REQUESTS", "0"},
		{"MAX_QUEUED_REQUESTS", "-1"},
		{"DB_MAX_CONNS", "0"},
		{"DB_MAX_CONNS", "2147483648"},
		{"RECOMMENDATION_WORKERS", "0"},
		{"RECOMMENDATION_WORKERS", "5"},
		{"RECOVERY_THRESHOLD", "0"},
		{"STARTUP_TIMEOUT", "0s"},
		{"RANKING_TIMEOUT", "0s"},
		{"PROBE_INTERVAL", "0s"},
		{"READY_TTL", "500ms"},
		{"RANKING_ADDR", ""},
	} {
		t.Run(tc.name+"/"+tc.value, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)
			_, err := webserver.LoadConfig()
			if err == nil || !strings.Contains(err.Error(), tc.name) {
				t.Fatalf("LoadConfig error = %v; want error naming %s", err, tc.name)
			}
		})
	}
}

func TestLoadConfigAllowsNoQueue(t *testing.T) {
	t.Setenv("MAX_QUEUED_REQUESTS", "0")
	t.Setenv("PROBE_INTERVAL", "2s")
	t.Setenv("READY_TTL", "4s")
	cfg, err := webserver.LoadConfig()
	if err != nil || cfg.MaxQueuedRequests != 0 || cfg.ProbeInterval != 2*time.Second || cfg.ReadyTTL != 4*time.Second {
		t.Fatalf("config=%+v err=%v", cfg, err)
	}
}
