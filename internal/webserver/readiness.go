package webserver

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

type Snapshot struct {
	Ready    bool `json:"ready"`
	Database bool `json:"database"`
	Ranking  bool `json:"ranking"`
	Draining bool `json:"draining"`
}

type Readiness struct {
	mu        sync.Mutex
	ttl       time.Duration
	threshold int
	successes int
	observed  time.Time
	database  bool
	ranking   bool
	draining  bool
}

func NewReadiness(ttl time.Duration, threshold int) *Readiness {
	return &Readiness{ttl: ttl, threshold: threshold}
}

func (r *Readiness) Observe(now time.Time, databaseErr, rankingErr error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.draining {
		return
	}
	if !r.observed.IsZero() && now.Sub(r.observed) > r.ttl {
		r.successes = 0
		r.database = false
	}
	r.observed = now
	r.ranking = rankingErr == nil
	if databaseErr != nil {
		r.successes = 0
		r.database = false
		return
	}
	if r.successes < r.threshold {
		r.successes++
	}
	r.database = r.successes >= r.threshold
}

func (r *Readiness) Drain() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.draining = true
}

func (r *Readiness) Snapshot(now time.Time) Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	fresh := !r.observed.IsZero() && now.Sub(r.observed) <= r.ttl
	return Snapshot{Ready: !r.draining && r.database && fresh,
		Database: r.database && fresh, Ranking: r.ranking && fresh, Draining: r.draining}
}

// Проверки последовательные; владелец Monitor ожидает его выхода перед cleanup.
func (r *Readiness) Monitor(ctx context.Context, interval, timeout time.Duration,
	check func(context.Context) (error, error), logger *slog.Logger,
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		probe, cancel := context.WithTimeout(ctx, timeout)
		databaseErr, rankingErr := check(probe)
		cancel()
		if ctx.Err() != nil {
			return
		}
		r.Observe(time.Now(), databaseErr, rankingErr)
		if databaseErr != nil {
			logger.WarnContext(ctx, "database probe failed", "error", databaseErr)
		}
		if rankingErr != nil {
			logger.WarnContext(ctx, "ranking probe failed", "error", rankingErr)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
