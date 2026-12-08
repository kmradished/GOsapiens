package webserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestReadinessRecoveryExpiryAndDrain(t *testing.T) {
	r := NewReadiness(3*time.Second, 2)
	now := time.Now()
	failure := errors.New("dependency stopped")
	if r.Snapshot(now).Ready {
		t.Fatal("ready before observation")
	}
	r.Observe(now, nil, nil)
	if r.Snapshot(now).Ready {
		t.Fatal("recovery threshold bypassed")
	}
	r.Observe(now, nil, failure)
	if s := r.Snapshot(now); !s.Ready || s.Ranking {
		t.Fatalf("optional ranking: %+v", s)
	}
	r.Observe(now, failure, nil)
	if r.Snapshot(now).Ready {
		t.Fatal("ready after database failure")
	}
	r.Observe(now, nil, nil)
	if r.Snapshot(now).Ready {
		t.Fatal("recovery threshold bypassed")
	}
	r.Observe(now, nil, nil)
	if !r.Snapshot(now).Ready {
		t.Fatal("did not recover")
	}
	later := now.Add(4 * time.Second)
	if r.Snapshot(later).Ready {
		t.Fatal("stale snapshot is ready")
	}
	r.Observe(later, nil, nil)
	if r.Snapshot(later).Ready {
		t.Fatal("stale snapshot bypassed recovery")
	}
	r.Observe(later, nil, nil)
	r.Drain()
	r.Observe(later, nil, nil)
	if s := r.Snapshot(later); s.Ready || !s.Draining {
		t.Fatalf("drain reopened: %+v", s)
	}
}

func TestManagedRoutesUseSnapshotAndKeepLiveness(t *testing.T) {
	r := NewReadiness(time.Minute, 1)
	a, err := NewAdmission(1, 0)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	h := NewManagedHandler(Config{CommandTimeout: time.Second}, slog.New(slog.NewTextHandler(io.Discard, nil)), map[string]http.Handler{
		"GET /business": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls++; w.WriteHeader(204) }),
	}, r, a)
	request := func(path string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Demo-User", "u1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	if request("/healthz") != 200 || request("/readyz") != 503 || request("/business") != 503 || calls != 0 {
		t.Fatal("initial state allows work")
	}
	r.Observe(time.Now(), nil, errors.New("ranking unavailable"))
	if request("/readyz") != 200 || request("/business") != 204 || calls != 1 {
		t.Fatal("optional ranking gates work")
	}
	r.Drain()
	a.Drain()
	r.Observe(time.Now(), nil, nil)
	if request("/healthz") != 200 || request("/readyz") != 503 || request("/business") != 503 || calls != 1 {
		t.Fatal("drain admitted work")
	}
}

func TestMonitorForwardsCancellationAndWaitsForProbe(t *testing.T) {
	r := NewReadiness(time.Second, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Monitor(ctx, time.Hour, time.Hour, func(probe context.Context) (error, error) {
			close(started)
			<-probe.Done()
			return probe.Err(), probe.Err()
		}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("probe did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("monitor did not stop")
	}
	if r.Snapshot(time.Now()).Ready {
		t.Fatal("canceled probe made server ready")
	}
}
