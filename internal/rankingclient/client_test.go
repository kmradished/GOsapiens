package rankingclient

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/kmradished/GOsapiens/internal/domain"
)

func sampleCandidates() []Candidate {
	return []Candidate{
		{ID: "u2", CommonMoviesCount: 1, CommonMusicCount: 1},
		{ID: "u3", CommonMoviesCount: 3},
		{ID: "u10", CommonBooksCount: 2},
	}
}

func mustClient(t *testing.T, rank RankFunc, timeout time.Duration) *Client {
	t.Helper()
	client, err := New(rank, timeout)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestRankPreservesSuccessfulResponseOrder(t *testing.T) {
	input := sampleCandidates()
	want := []domain.UserID{"u2", "u3", "u10"}
	response := append([]domain.UserID(nil), want...)
	calls := 0

	client := mustClient(t, func(
		ctx context.Context, candidates []Candidate,
	) ([]domain.UserID, error) {
		calls++
		if !reflect.DeepEqual(candidates, input) {
			t.Fatalf("got candidates %+v, want %+v", candidates, input)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("RPC context has no deadline")
		}
		return response, nil
	}, time.Second)

	got, err := client.Rank(context.Background(), input)
	if err != nil || got.Fallback || !reflect.DeepEqual(got.IDs, want) {
		t.Fatalf("got %+v, err %v; want IDs %v without fallback",
			got, err, want)
	}
	if calls != 1 {
		t.Fatalf("got %d calls, want 1", calls)
	}

	response[0] = "changed"
	if !reflect.DeepEqual(got.IDs, want) {
		t.Fatal("result shares its ID slice with the transport")
	}
}

func TestRankFallback(t *testing.T) {
	tests := []struct {
		name string
		ids  []domain.UserID
		err  error
	}{
		{
			name: "unavailable",
			err:  errors.New("ranking unavailable"),
		},
		{
			name: "unknown ID",
			ids:  []domain.UserID{"u3", "unknown", "u2"},
		},
		{
			name: "duplicate ID",
			ids:  []domain.UserID{"u3", "u3", "u2"},
		},
		{
			name: "missing ID",
			ids:  []domain.UserID{"u3", "u10"},
		},
		{
			name: "extra ID",
			ids:  []domain.UserID{"u3", "u10", "u2", "unknown"},
		},
		{name: "empty response", ids: []domain.UserID{}},
		{name: "nil response"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := mustClient(t, func(
				context.Context, []Candidate,
			) ([]domain.UserID, error) {
				return tc.ids, tc.err
			}, time.Second)

			got, err := client.Rank(context.Background(), sampleCandidates())
			want := []domain.UserID{"u3", "u10", "u2"}
			if err != nil || !got.Fallback || !reflect.DeepEqual(got.IDs, want) {
				t.Fatalf("got %+v, err %v; want fallback IDs %v",
					got, err, want)
			}
		})
	}
}

func TestRankRPCTimeoutUsesFallback(t *testing.T) {
	client := mustClient(t, func(
		ctx context.Context, _ []Candidate,
	) ([]domain.UserID, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}, 20*time.Millisecond)

	parent := context.Background()
	got, err := client.Rank(parent, sampleCandidates())
	want := []domain.UserID{"u3", "u10", "u2"}

	if err != nil || !got.Fallback || !reflect.DeepEqual(got.IDs, want) {
		t.Fatalf("got %+v, err %v; want fallback IDs %v", got, err, want)
	}
	if parent.Err() != nil {
		t.Fatal("RPC timeout canceled the parent context")
	}
}

func TestRankUsesParentDeadlineAndValues(t *testing.T) {
	type contextKey struct{}
	parent, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	parent = context.WithValue(parent, contextKey{}, "request-123")
	wantDeadline, _ := parent.Deadline()

	client := mustClient(t, func(
		ctx context.Context, _ []Candidate,
	) ([]domain.UserID, error) {
		deadline, ok := ctx.Deadline()
		if !ok || !deadline.Equal(wantDeadline) {
			t.Fatalf("got deadline %v, want %v", deadline, wantDeadline)
		}
		if ctx.Value(contextKey{}) != "request-123" {
			t.Fatal("parent context value was lost")
		}
		return []domain.UserID{"u3", "u10", "u2"}, nil
	}, time.Hour)

	got, err := client.Rank(parent, sampleCandidates())
	if err != nil || got.Fallback {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestRankParentCancellationDoesNotUseFallback(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan struct{})
	type outcome struct {
		result Result
		err    error
	}
	finished := make(chan outcome, 1)

	client := mustClient(t, func(
		ctx context.Context, _ []Candidate,
	) ([]domain.UserID, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}, time.Hour)

	go func() {
		result, err := client.Rank(parent, sampleCandidates())
		finished <- outcome{result: result, err: err}
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("ranking call did not start")
	}
	cancel()

	select {
	case got := <-finished:
		if !errors.Is(got.err, context.Canceled) ||
			got.result.Fallback || got.result.IDs != nil {
			t.Fatalf("got %+v, err %v; want cancellation without fallback",
				got.result, got.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ranking call did not stop after cancellation")
	}
}

func TestRankExpiredParentDoesNotCallTransport(t *testing.T) {
	ctx, cancel := context.WithDeadline(
		context.Background(), time.Now().Add(-time.Second),
	)
	defer cancel()

	calls := 0
	client := mustClient(t, func(
		context.Context, []Candidate,
	) ([]domain.UserID, error) {
		calls++
		return nil, nil
	}, time.Second)

	got, err := client.Rank(ctx, sampleCandidates())
	if !errors.Is(err, context.DeadlineExceeded) ||
		calls != 0 || got.Fallback || got.IDs != nil {
		t.Fatalf("got %+v, err %v, calls %d", got, err, calls)
	}
}

func TestRankDoesNotModifyInput(t *testing.T) {
	input := sampleCandidates()
	before := append([]Candidate(nil), input...)

	client := mustClient(t, func(
		_ context.Context, candidates []Candidate,
	) ([]domain.UserID, error) {
		candidates[0].ID = "changed"
		candidates[1].CommonMoviesCount = 0
		return nil, errors.New("transport failed")
	}, time.Second)

	got, err := client.Rank(context.Background(), input)
	want := []domain.UserID{"u3", "u10", "u2"}
	if err != nil || !got.Fallback || !reflect.DeepEqual(got.IDs, want) {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if !reflect.DeepEqual(input, before) {
		t.Fatalf("input changed: got %+v, want %+v", input, before)
	}
}

func TestRankFallbackScoreDoesNotOverflow(t *testing.T) {
	const largest int32 = 2_147_483_647
	input := []Candidate{
		{ID: "u2", CommonMoviesCount: largest},
		{
			ID:                "u1",
			CommonMoviesCount: largest,
			CommonMusicCount:  largest,
			CommonBooksCount:  largest,
		},
	}

	client := mustClient(t, func(
		context.Context, []Candidate,
	) ([]domain.UserID, error) {
		return nil, errors.New("ranking unavailable")
	}, time.Second)

	got, err := client.Rank(context.Background(), input)
	want := []domain.UserID{"u1", "u2"}
	if err != nil || !got.Fallback || !reflect.DeepEqual(got.IDs, want) {
		t.Fatalf("got %+v, err %v; want IDs %v", got, err, want)
	}
}

func TestRankEmptyInputDoesNotCallTransport(t *testing.T) {
	calls := 0
	client := mustClient(t, func(
		context.Context, []Candidate,
	) ([]domain.UserID, error) {
		calls++
		return nil, nil
	}, time.Second)

	got, err := client.Rank(context.Background(), nil)
	if err != nil || calls != 0 || got.Fallback ||
		got.IDs == nil || len(got.IDs) != 0 {
		t.Fatalf("got %+v, err %v, calls %d", got, err, calls)
	}
}

func TestRankRejectsInvalidCandidates(t *testing.T) {
	tests := []struct {
		name       string
		candidates []Candidate
	}{
		{"empty ID", []Candidate{{ID: ""}}},
		{"blank ID", []Candidate{{ID: "   "}}},
		{"duplicate ID", []Candidate{{ID: "u1"}, {ID: "u1"}}},
		{"negative movies", []Candidate{{ID: "u1", CommonMoviesCount: -1}}},
		{"negative music", []Candidate{{ID: "u1", CommonMusicCount: -1}}},
		{"negative books", []Candidate{{ID: "u1", CommonBooksCount: -1}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := mustClient(t, func(
				context.Context, []Candidate,
			) ([]domain.UserID, error) {
				calls++
				return nil, nil
			}, time.Second)

			got, err := client.Rank(context.Background(), tc.candidates)
			if !errors.Is(err, ErrInvalidCandidates) ||
				calls != 0 || got.Fallback || got.IDs != nil {
				t.Fatalf("got %+v, err %v, calls %d", got, err, calls)
			}
		})
	}
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
	rank := func(context.Context, []Candidate) ([]domain.UserID, error) {
		return nil, nil
	}
	for _, tc := range []struct {
		name    string
		rank    RankFunc
		timeout time.Duration
	}{
		{"nil transport", nil, time.Second},
		{"zero timeout", rank, 0},
		{"negative timeout", rank, -time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := New(tc.rank, tc.timeout)
			if !errors.Is(err, ErrInvalidConfig) || client != nil {
				t.Fatalf("got client %v, err %v", client, err)
			}
		})
	}
}
