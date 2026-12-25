package webserver

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// NewHTTPClient создаётся один раз при сборке приложения и используется повторно.
func NewHTTPClient(cfg Config) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: cfg.DialTimeout}).DialContext
	transport.ResponseHeaderTimeout = cfg.ResponseHeaderTimeout
	transport.TLSHandshakeTimeout = cfg.TLSHandshakeTimeout
	return &http.Client{
		Transport: transport,
		Timeout:   cfg.ClientTimeout,
	}
}

func NewHandlerWithRoutes(cfg Config, logger *slog.Logger, routes map[string]http.Handler) http.Handler {
	return NewManagedHandler(cfg, logger, routes, nil, nil)
}

func NewManagedHandler(cfg Config, logger *slog.Logger, routes map[string]http.Handler,
	ready *Readiness, admission *Admission,
) http.Handler {
	mux := http.NewServeMux()
	for pattern, handler := range routes {
		if handler != nil {
			if ready != nil && admission != nil {
				handler = admission.Wrap(ready, handler)
			}
			mux.Handle(pattern, demoUser(withBudget(cfg.CommandTimeout, handler)))
		}
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	if ready != nil {
		mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
			snapshot := ready.Snapshot(time.Now())
			active, queued := 0, 0
			if admission != nil {
				active, queued = admission.Counts()
			}
			w.Header().Set("Content-Type", "application/json")
			if !snapshot.Ready {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			_ = json.NewEncoder(w).Encode(struct {
				Snapshot
				Active int `json:"active"`
				Queued int `json:"queued"`
			}{snapshot, active, queued})
		})
	}
	return requestLog(logger, mux)
}

func NewHTTPServer(cfg Config, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadTimeout:       cfg.CommandTimeout,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		MaxHeaderBytes:    16 * 1024,
	}
}
