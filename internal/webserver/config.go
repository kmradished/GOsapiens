package webserver

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"time"
)

type Config struct {
	Addr                  string
	ProfileURL            string
	CommandTimeout        time.Duration
	ClientTimeout         time.Duration
	DialTimeout           time.Duration
	ResponseHeaderTimeout time.Duration
	TLSHandshakeTimeout   time.Duration
	ProfileMaxBytes       int64
	ReadHeaderTimeout     time.Duration
	IdleTimeout           time.Duration
	ShutdownTimeout       time.Duration
	RankingAddr           string
	RankingTimeout        time.Duration
	StartupTimeout        time.Duration
	ProbeInterval         time.Duration
	ProbeTimeout          time.Duration
	ReadyTTL              time.Duration
	RecoveryThreshold     int
	MaxActiveRequests     int
	MaxQueuedRequests     int
	DBMaxConns            int
	RecommendationWorkers int
}

func LoadConfig() (Config, error) {
	cfg := Config{
		Addr:                  "127.0.0.1:8080",
		ProfileURL:            "http://127.0.0.1:8081",
		CommandTimeout:        700 * time.Millisecond,
		ClientTimeout:         600 * time.Millisecond,
		DialTimeout:           200 * time.Millisecond,
		ResponseHeaderTimeout: 400 * time.Millisecond,
		TLSHandshakeTimeout:   300 * time.Millisecond,
		ProfileMaxBytes:       4096,
		ReadHeaderTimeout:     2 * time.Second,
		IdleTimeout:           30 * time.Second,
		ShutdownTimeout:       3 * time.Second,
		RankingAddr:           "127.0.0.1:9091",
		RankingTimeout:        200 * time.Millisecond,
		StartupTimeout:        3 * time.Second,
		ProbeInterval:         time.Second,
		ProbeTimeout:          300 * time.Millisecond,
		ReadyTTL:              3 * time.Second,
		RecoveryThreshold:     2,
		MaxActiveRequests:     4,
		MaxQueuedRequests:     8,
		DBMaxConns:            8,
		RecommendationWorkers: 2,
	}
	if value, ok := os.LookupEnv("HTTP_ADDR"); ok {
		cfg.Addr = value
	}
	if _, _, err := net.SplitHostPort(cfg.Addr); err != nil {
		return Config{}, fmt.Errorf("HTTP_ADDR: %w", err)
	}
	if value, ok := os.LookupEnv("PROFILE_URL"); ok {
		cfg.ProfileURL = value
	}
	if value, ok := os.LookupEnv("RANKING_ADDR"); ok {
		cfg.RankingAddr = value
	}
	if host, port, err := net.SplitHostPort(cfg.RankingAddr); err != nil || host == "" || port == "" {
		return Config{}, fmt.Errorf("RANKING_ADDR must be host:port")
	}
	baseURL, err := url.Parse(cfg.ProfileURL)
	if err != nil || baseURL.Hostname() == "" || (baseURL.Scheme != "http" && baseURL.Scheme != "https") {
		return Config{}, fmt.Errorf("PROFILE_URL must be an http or https URL with a host")
	}

	durations := []struct {
		name  string
		value *time.Duration
	}{
		{"COMMAND_TIMEOUT", &cfg.CommandTimeout},
		{"CLIENT_TIMEOUT", &cfg.ClientTimeout},
		{"DIAL_TIMEOUT", &cfg.DialTimeout},
		{"RESPONSE_HEADER_TIMEOUT", &cfg.ResponseHeaderTimeout},
		{"TLS_HANDSHAKE_TIMEOUT", &cfg.TLSHandshakeTimeout},
		{"READ_HEADER_TIMEOUT", &cfg.ReadHeaderTimeout},
		{"IDLE_TIMEOUT", &cfg.IdleTimeout},
		{"SHUTDOWN_TIMEOUT", &cfg.ShutdownTimeout},
		{"RANKING_TIMEOUT", &cfg.RankingTimeout},
		{"STARTUP_TIMEOUT", &cfg.StartupTimeout},
		{"PROBE_INTERVAL", &cfg.ProbeInterval},
		{"PROBE_TIMEOUT", &cfg.ProbeTimeout},
		{"READY_TTL", &cfg.ReadyTTL},
	}
	for _, setting := range durations {
		if value, ok := os.LookupEnv(setting.name); ok {
			parsed, err := time.ParseDuration(value)
			if err != nil || parsed <= 0 {
				return Config{}, fmt.Errorf("%s must be a positive duration, for example 700ms", setting.name)
			}
			*setting.value = parsed
		}
	}
	integers := []struct {
		name  string
		value *int
		min   int
	}{
		{"RECOVERY_THRESHOLD", &cfg.RecoveryThreshold, 1},
		{"MAX_ACTIVE_REQUESTS", &cfg.MaxActiveRequests, 1},
		{"MAX_QUEUED_REQUESTS", &cfg.MaxQueuedRequests, 0},
		{"DB_MAX_CONNS", &cfg.DBMaxConns, 1},
		{"RECOMMENDATION_WORKERS", &cfg.RecommendationWorkers, 1},
	}
	for _, setting := range integers {
		if value, ok := os.LookupEnv(setting.name); ok {
			parsed, err := strconv.Atoi(value)
			if err != nil || parsed < setting.min {
				return Config{}, fmt.Errorf("%s must be an integer >= %d", setting.name, setting.min)
			}
			*setting.value = parsed
		}
	}
	if cfg.DBMaxConns > 1<<31-1 {
		return Config{}, fmt.Errorf("DB_MAX_CONNS is too large")
	}
	if cfg.RecommendationWorkers > 4 {
		return Config{}, fmt.Errorf("RECOMMENDATION_WORKERS must be between 1 and 4")
	}
	if cfg.ReadyTTL <= cfg.ProbeInterval {
		return Config{}, fmt.Errorf("READY_TTL must be greater than PROBE_INTERVAL")
	}
	if value, ok := os.LookupEnv("PROFILE_MAX_BYTES"); ok {
		cfg.ProfileMaxBytes, err = strconv.ParseInt(value, 10, 64)
		if err != nil || cfg.ProfileMaxBytes <= 0 {
			return Config{}, fmt.Errorf("PROFILE_MAX_BYTES must be a positive integer")
		}
	}
	return cfg, nil
}
