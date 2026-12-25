package webserver

import (
	"context"
	"errors"
	"testing"
	"time"
)

func waitCounts(t *testing.T, a *Admission, active, queued int) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		x, y := a.Counts()
		if x == active && y == queued {
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("active=%d queued=%d; want %d/%d", x, y, active, queued)
		case <-ticker.C:
		}
	}
}

func TestAdmissionQueueCancellationAndReuse(t *testing.T) {
	a, err := NewAdmission(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	first, err := a.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		release, err := a.Acquire(ctx)
		if release != nil {
			release()
		}
		done <- err
	}()
	waitCounts(t, a, 1, 1)
	if release, err := a.Acquire(context.Background()); release != nil || !errors.Is(err, ErrOverloaded) {
		t.Fatalf("third request=%v", err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued cancellation did not finish")
	}
	waitCounts(t, a, 1, 0)
	first()
	next, err := a.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	next()
	waitCounts(t, a, 0, 0)
	a.Drain()
	a.Wait()
	if _, err := a.Acquire(context.Background()); !errors.Is(err, ErrDraining) {
		t.Fatal(err)
	}
}

type cancelAfterPermit struct {
	context.Context
	cancel context.CancelFunc
	calls  int
}

func (c *cancelAfterPermit) Err() error {
	c.calls++
	if c.calls == 2 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestAdmissionChecksCancellationAfterPermit(t *testing.T) {
	a, err := NewAdmission(1, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release, err := a.Acquire(&cancelAfterPermit{Context: ctx, cancel: cancel})
	if release != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("release=%v err=%v", release != nil, err)
	}
	waitCounts(t, a, 0, 0)
	next, err := a.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Acquire(context.Background()); !errors.Is(err, ErrOverloaded) {
		t.Fatal(err)
	}
	next()
}
