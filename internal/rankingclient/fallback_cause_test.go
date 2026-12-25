package rankingclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	rankingv1 "github.com/kmradished/GOsapiens/api/ranking/v1"
	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/rankingtest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type pendingDeadlineContext struct {
	context.Context
	deadline time.Time
}

func (c pendingDeadlineContext) Deadline() (time.Time, bool) {
	return c.deadline, true
}

func TestExpiredParentDeadlineDoesNotWaitForContextTimer(t *testing.T) {
	parent := pendingDeadlineContext{
		Context:  context.Background(),
		deadline: time.Now().Add(20 * time.Millisecond),
	}
	client := mustClient(t, func(
		context.Context, []Candidate,
	) ([]domain.UserID, error) {
		timer := time.NewTimer(time.Until(parent.deadline))
		defer timer.Stop()
		<-timer.C
		return nil, status.Error(codes.DeadlineExceeded, "RPC deadline")
	}, time.Second)

	got, err := client.Rank(parent, sampleCandidates())
	if !errors.Is(err, context.DeadlineExceeded) || got.Fallback ||
		got.FallbackCause != nil || got.IDs != nil {
		t.Fatalf("result=%+v, err=%v; want parent deadline without fallback", got, err)
	}
}

func TestRemoteDeadlineWithRemainingParentBudgetUsesFallback(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	client := mustClient(t, func(
		context.Context, []Candidate,
	) ([]domain.UserID, error) {
		return nil, status.Error(codes.DeadlineExceeded, "remote deadline")
	}, 2*time.Second)

	got, err := client.Rank(parent, sampleCandidates())
	requireDiagnosticFallback(t, got, err)
	if parent.Err() != nil || status.Code(got.FallbackCause) != codes.DeadlineExceeded {
		t.Fatalf("parent=%v, fallback cause=%v", parent.Err(), got.FallbackCause)
	}
}

func requireDiagnosticFallback(t *testing.T, got Result, err error) {
	t.Helper()
	if err != nil || !got.Fallback || got.FallbackCause == nil {
		t.Fatalf("result=%+v, err=%v; want successful fallback with a cause",
			got, err)
	}
	want := []domain.UserID{"u3", "u10", "u2"}
	if !slices.Equal(got.IDs, want) {
		t.Fatalf("IDs=%v, want %v", got.IDs, want)
	}
}

func TestFallbackCausePreservesOriginalError(t *testing.T) {
	original := &net.OpError{
		Op: "dial", Net: "tcp", Err: errors.New("connection refused"),
	}
	rpcErr := fmt.Errorf("RPC connection: %w", original)

	client := mustClient(t, func(
		context.Context, []Candidate,
	) ([]domain.UserID, error) {
		return nil, rpcErr
	}, time.Second)

	got, err := client.Rank(context.Background(), sampleCandidates())
	requireDiagnosticFallback(t, got, err)

	if !errors.Is(got.FallbackCause, original) {
		t.Fatalf("original error was lost: %v", got.FallbackCause)
	}
	var recovered *net.OpError
	if !errors.As(got.FallbackCause, &recovered) || recovered != original {
		t.Fatalf("typed original error was lost: %v", got.FallbackCause)
	}
}

func TestFallbackCauseIdentifiesInvalidResponse(t *testing.T) {
	tests := []struct {
		name string
		ids  []domain.UserID
	}{
		{"unknown", []domain.UserID{"u3", "unknown", "u2"}},
		{"duplicate", []domain.UserID{"u3", "u3", "u2"}},
		{"missing", []domain.UserID{"u3", "u10"}},
		{"extra", []domain.UserID{"u3", "u10", "u2", "unknown"}},
		{"empty", nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := mustClient(t, func(
				context.Context, []Candidate,
			) ([]domain.UserID, error) {
				return tc.ids, nil
			}, time.Second)

			got, err := client.Rank(context.Background(), sampleCandidates())
			requireDiagnosticFallback(t, got, err)

			if !errors.Is(got.FallbackCause, ErrInvalidResponse) {
				t.Fatalf("invalid-response cause was lost: %v", got.FallbackCause)
			}
		})
	}
}

func TestFallbackCausePreservesRPCTimeout(t *testing.T) {
	for _, returnError := range []bool{true, false} {
		t.Run(fmt.Sprintf("transport_error_%t", returnError), func(t *testing.T) {
			client := mustClient(t, func(
				ctx context.Context, _ []Candidate,
			) ([]domain.UserID, error) {
				<-ctx.Done()
				if returnError {
					return nil, fmt.Errorf("RPC: %w", ctx.Err())
				}
				return []domain.UserID{"u3", "u10", "u2"}, nil
			}, 20*time.Millisecond)

			got, err := client.Rank(context.Background(), sampleCandidates())
			requireDiagnosticFallback(t, got, err)

			if !errors.Is(got.FallbackCause, context.DeadlineExceeded) {
				t.Fatalf("deadline cause was lost: %v", got.FallbackCause)
			}
		})
	}
}

func TestFallbackCauseAbsentForSuccessAndParentCancellation(t *testing.T) {
	for _, cancelParent := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel_parent_%t", cancelParent), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			client := mustClient(t, func(
				context.Context, []Candidate,
			) ([]domain.UserID, error) {
				if cancelParent {
					cancel()
					return nil, errors.New("RPC canceled")
				}
				return []domain.UserID{"u3", "u10", "u2"}, nil
			}, time.Second)

			got, err := client.Rank(ctx, sampleCandidates())
			if got.Fallback || got.FallbackCause != nil {
				t.Fatalf("unexpected fallback diagnostic: %+v", got)
			}
			if cancelParent {
				if !errors.Is(err, context.Canceled) || got.IDs != nil {
					t.Fatalf("result=%+v, err=%v; want parent cancellation",
						got, err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFallbackCauseIsExcludedFromJSON(t *testing.T) {
	result := Result{
		IDs:           []domain.UserID{"u1"},
		Fallback:      true,
		FallbackCause: errors.New("private upstream diagnostic"),
	}

	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}

	var body map[string]json.RawMessage
	if err := json.Unmarshal(data, &body); err != nil {
		t.Fatal(err)
	}
	if _, exists := body["FallbackCause"]; exists {
		t.Fatalf("internal cause was included in JSON: %s", data)
	}
}

func TestFallbackCauseOverGRPC(t *testing.T) {
	tests := []struct {
		name        string
		server      rankingv1.RankingServiceServer
		timeout     time.Duration
		wantCode    codes.Code
		wantInvalid bool
		wantTimeout bool
	}{
		{
			name:    "unavailable",
			server:  rankingtest.UnavailableServer{},
			timeout: 5 * time.Second, wantCode: codes.Unavailable,
		},
		{
			name: "invalid response",
			server: responseServer{
				rank: func(
					context.Context,
					*rankingv1.RankRequest,
				) (*rankingv1.RankResponse, error) {
					return &rankingv1.RankResponse{
						CandidateIds: []string{"u3", "u3", "u2"},
					}, nil
				},
			},
			timeout: 5 * time.Second, wantInvalid: true,
		},
		{
			name:     "timeout",
			server:   rankingtest.NewBlockingServer(),
			timeout:  500 * time.Millisecond,
			wantCode: codes.DeadlineExceeded, wantTimeout: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newTestGRPCClient(t, tc.server, tc.timeout)
			got, err := client.Rank(context.Background(), sampleCandidates())
			requireDiagnosticFallback(t, got, err)

			if tc.wantCode != codes.OK &&
				status.Code(got.FallbackCause) != tc.wantCode {
				t.Fatalf("cause=%v, code=%v, want %v",
					got.FallbackCause,
					status.Code(got.FallbackCause),
					tc.wantCode)
			}
			if tc.wantInvalid &&
				!errors.Is(got.FallbackCause, ErrInvalidResponse) {
				t.Fatalf("invalid-response cause was lost: %v", got.FallbackCause)
			}
			if tc.wantTimeout &&
				!errors.Is(got.FallbackCause, context.DeadlineExceeded) {
				t.Fatalf("timeout cause was lost: %v", got.FallbackCause)
			}
		})
	}
}
