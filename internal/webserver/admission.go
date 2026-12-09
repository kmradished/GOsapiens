package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

var (
	ErrOverloaded = errors.New("request capacity is full")
	ErrDraining   = errors.New("server is draining")
)

type Admission struct {
	mu       sync.Mutex
	requests sync.WaitGroup
	active   chan struct{}
	queued   chan struct{}
	draining chan struct{}
}

func NewAdmission(active, queued int) (*Admission, error) {
	if active <= 0 || queued < 0 {
		return nil, fmt.Errorf("active must be positive and queued must be non-negative")
	}
	return &Admission{active: make(chan struct{}, active), queued: make(chan struct{}, queued), draining: make(chan struct{})}, nil
}

func (a *Admission) Acquire(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a.mu.Lock()
	select {
	case <-a.draining:
		a.mu.Unlock()
		return nil, ErrDraining
	default:
	}
	a.requests.Add(1)
	a.mu.Unlock()
	release := func() {
		<-a.active
		a.requests.Done()
	}
	select {
	case a.active <- struct{}{}:
	default:
		select {
		case a.queued <- struct{}{}:
		default:
			a.requests.Done()
			return nil, ErrOverloaded
		}
		select {
		case a.active <- struct{}{}:
			<-a.queued
		case <-ctx.Done():
			<-a.queued
			a.requests.Done()
			return nil, ctx.Err()
		case <-a.draining:
			<-a.queued
			a.requests.Done()
			return nil, ErrDraining
		}
	}
	// При одновременной готовности места и отмены одного select недостаточно.
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	select {
	case <-a.draining:
		release()
		return nil, ErrDraining
	default:
		return release, nil
	}
}

func (a *Admission) Drain() {
	a.mu.Lock()
	defer a.mu.Unlock()
	select {
	case <-a.draining:
	default:
		close(a.draining)
	}
}

func (a *Admission) Draining() <-chan struct{}    { return a.draining }
func (a *Admission) Wait()                        { a.requests.Wait() }
func (a *Admission) Counts() (active, queued int) { return len(a.active), len(a.queued) }

func (a *Admission) Wrap(ready *Readiness, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ready.Snapshot(time.Now()).Ready {
			unavailable(w, "not_ready", "Backend is not ready")
			return
		}
		release, err := a.Acquire(r.Context())
		if err != nil {
			switch {
			case errors.Is(err, ErrOverloaded):
				unavailable(w, "overloaded", "Request capacity is full")
			case errors.Is(err, ErrDraining):
				unavailable(w, "draining", "Backend is stopping")
			default:
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusGatewayTimeout)
				_ = json.NewEncoder(w).Encode(map[string]string{"code": "request_timeout", "message": "Request budget expired"})
			}
			return
		}
		defer release()
		if !ready.Snapshot(time.Now()).Ready {
			unavailable(w, "not_ready", "Backend is not ready")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func unavailable(w http.ResponseWriter, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": message})
}
