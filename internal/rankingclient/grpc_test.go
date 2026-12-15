package rankingclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	rankingv1 "github.com/kmradished/GOsapiens/api/ranking/v1"
	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/ranking"
	"github.com/kmradished/GOsapiens/internal/rankingtest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type responseServer struct {
	rankingv1.UnimplementedRankingServiceServer
	rank func(context.Context, *rankingv1.RankRequest) (*rankingv1.RankResponse, error)
}

func (s responseServer) Rank(
	ctx context.Context,
	request *rankingv1.RankRequest,
) (*rankingv1.RankResponse, error) {
	return s.rank(ctx, request)
}

func newTestGRPCClient(
	t *testing.T,
	service rankingv1.RankingServiceServer,
	timeout time.Duration,
) (*GRPCClient, *atomic.Int32) {
	t.Helper()

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	rankingv1.RegisterRankingServiceServer(server, service)

	stopped := make(chan error, 1)
	go func() {
		stopped <- server.Serve(listener)
	}()

	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
		select {
		case err := <-stopped:
			if err != nil && !errors.Is(err, grpc.ErrServerStopped) {
				t.Errorf("serve ranking: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("ranking server did not stop")
		}
	})

	dials := new(atomic.Int32)
	client, err := NewGRPC(
		"passthrough:///ranking",
		timeout,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			dials.Add(1)
			return listener.DialContext(ctx)
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("close ranking client: %v", err)
		}
	})

	return client, dials
}

func TestGRPCSuccessfulResponseAndRequestFields(t *testing.T) {
	received := make(chan []Candidate, 1)
	service := responseServer{
		rank: func(
			ctx context.Context,
			request *rankingv1.RankRequest,
		) (*rankingv1.RankResponse, error) {
			candidates := make([]Candidate, len(request.GetCandidates()))
			for i, candidate := range request.GetCandidates() {
				candidates[i] = Candidate{
					ID:                domain.UserID(candidate.GetCandidateId()),
					CommonMoviesCount: candidate.GetCommonMoviesCount(),
					CommonMusicCount:  candidate.GetCommonMusicCount(),
					CommonBooksCount:  candidate.GetCommonBooksCount(),
				}
			}
			received <- candidates
			return (ranking.Server{}).Rank(ctx, request)
		},
	}

	client, _ := newTestGRPCClient(t, service, 5*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	input := sampleCandidates()
	got, err := client.Rank(ctx, input)
	want := []domain.UserID{"u3", "u10", "u2"}
	if err != nil || got.Fallback || !slices.Equal(got.IDs, want) {
		t.Fatalf("got %+v, err %v; want IDs %v without fallback",
			got, err, want)
	}

	select {
	case candidates := <-received:
		if !reflect.DeepEqual(candidates, input) {
			t.Fatalf("RPC received %+v, want %+v", candidates, input)
		}
	case <-ctx.Done():
		t.Fatal("server did not receive the request")
	}
}

func TestGRPCPreservesServerOrderAcrossRecovery(t *testing.T) {
	var unavailable atomic.Bool
	service := responseServer{
		rank: func(context.Context, *rankingv1.RankRequest) (*rankingv1.RankResponse, error) {
			if unavailable.Load() {
				return nil, status.Error(codes.Unavailable, "ranking unavailable")
			}
			return &rankingv1.RankResponse{CandidateIds: []string{"u2", "u3", "u10"}}, nil
		},
	}
	client, dials := newTestGRPCClient(t, service, 5*time.Second)
	input := sampleCandidates()
	before := append([]Candidate(nil), input...)
	for _, step := range []struct {
		name     string
		fallback bool
		want     []domain.UserID
	}{
		{"server_order", false, []domain.UserID{"u2", "u3", "u10"}},
		{"fallback_order", true, []domain.UserID{"u3", "u10", "u2"}},
		{"server_order_after_recovery", false, []domain.UserID{"u2", "u3", "u10"}},
	} {
		t.Run(step.name, func(t *testing.T) {
			unavailable.Store(step.fallback)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			got, err := client.Rank(ctx, input)
			if err != nil || got.Fallback != step.fallback || !slices.Equal(got.IDs, step.want) {
				t.Fatalf("got %+v, err %v; want IDs %v, fallback=%v", got, err, step.want, step.fallback)
			}
			if step.fallback && status.Code(got.FallbackCause) != codes.Unavailable {
				t.Fatalf("fallback cause = %v, want Unavailable", got.FallbackCause)
			}
			if !step.fallback && got.FallbackCause != nil {
				t.Fatalf("successful RPC has fallback cause: %v", got.FallbackCause)
			}
			if !slices.Equal(input, before) {
				t.Fatal("ranking changed input candidates")
			}
		})
	}
	if got := dials.Load(); got != 1 {
		t.Fatalf("got %d connections, want 1", got)
	}
}

func TestGRPCCorruptedResponseUsesFallback(t *testing.T) {
	tests := []struct {
		name string
		ids  []string
	}{
		{"unknown ID", []string{"u3", "unknown", "u2"}},
		{"duplicate ID", []string{"u3", "u3", "u2"}},
		{"missing ID", []string{"u3", "u10"}},
		{"extra ID", []string{"u3", "u10", "u2", "unknown"}},
		{"empty response", []string{}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service := responseServer{
				rank: func(
					context.Context,
					*rankingv1.RankRequest,
				) (*rankingv1.RankResponse, error) {
					return &rankingv1.RankResponse{
						CandidateIds: append([]string(nil), tc.ids...),
					}, nil
				},
			}
			client, _ := newTestGRPCClient(t, service, 5*time.Second)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			got, err := client.Rank(ctx, sampleCandidates())
			want := []domain.UserID{"u3", "u10", "u2"}
			if err != nil || !got.Fallback || !slices.Equal(got.IDs, want) {
				t.Fatalf("got %+v, err %v; want fallback IDs %v",
					got, err, want)
			}
		})
	}
}

func TestGRPCUnavailableAndRecovery(t *testing.T) {
	var unavailable atomic.Bool
	unavailable.Store(true)

	service := responseServer{
		rank: func(
			ctx context.Context,
			request *rankingv1.RankRequest,
		) (*rankingv1.RankResponse, error) {
			if unavailable.Load() {
				return nil, status.Error(codes.Unavailable, "ranking unavailable")
			}
			return (ranking.Server{}).Rank(ctx, request)
		},
	}

	client, dials := newTestGRPCClient(t, service, 5*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	want := []domain.UserID{"u3", "u10", "u2"}

	first, err := client.Rank(ctx, sampleCandidates())
	if err != nil || !first.Fallback || !slices.Equal(first.IDs, want) {
		t.Fatalf("during failure: got %+v, err %v", first, err)
	}

	unavailable.Store(false)

	second, err := client.Rank(ctx, sampleCandidates())
	if err != nil || second.Fallback || !slices.Equal(second.IDs, want) {
		t.Fatalf("after recovery: got %+v, err %v", second, err)
	}

	if got := dials.Load(); got != 1 {
		t.Fatalf("got %d connections, want 1", got)
	}
}

func TestGRPCConnectionFailureUsesFallback(t *testing.T) {
	var dials atomic.Int32
	client, err := NewGRPC(
		"passthrough:///unavailable",
		time.Second,
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			dials.Add(1)
			return nil, errors.New("connection refused")
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = client.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	got, err := client.Rank(ctx, sampleCandidates())
	want := []domain.UserID{"u3", "u10", "u2"}
	if err != nil || !got.Fallback || !slices.Equal(got.IDs, want) {
		t.Fatalf("got %+v, err %v; want fallback IDs %v", got, err, want)
	}
	if dials.Load() == 0 {
		t.Fatal("client did not try to establish a connection")
	}
}

func TestGRPCDeadlineAndCancellation(t *testing.T) {
	tests := []struct {
		name           string
		rpcTimeout     time.Duration
		parentDeadline bool
		cancelParent   bool
		wantErr        error
		wantFallback   bool
	}{
		{
			name:         "RPC timeout",
			rpcTimeout:   500 * time.Millisecond,
			wantFallback: true,
		},
		{
			name:         "parent cancellation",
			rpcTimeout:   5 * time.Second,
			cancelParent: true,
			wantErr:      context.Canceled,
		},
		{
			name:           "parent deadline",
			rpcTimeout:     5 * time.Second,
			parentDeadline: true,
			wantErr:        context.DeadlineExceeded,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service := rankingtest.NewBlockingServer()
			client, _ := newTestGRPCClient(t, service, tc.rpcTimeout)

			var ctx context.Context
			var cancel context.CancelFunc
			if tc.parentDeadline {
				ctx, cancel = context.WithTimeout(
					context.Background(), 500*time.Millisecond,
				)
			} else {
				ctx, cancel = context.WithCancel(context.Background())
			}
			defer cancel()

			type outcome struct {
				result Result
				err    error
			}
			finished := make(chan outcome, 1)
			go func() {
				result, err := client.Rank(ctx, sampleCandidates())
				finished <- outcome{result: result, err: err}
			}()

			select {
			case <-service.Started():
			case <-time.After(5 * time.Second):
				t.Fatal("RPC did not reach the server")
			}

			if tc.cancelParent {
				cancel()
			}

			select {
			case got := <-finished:
				if !errors.Is(got.err, tc.wantErr) ||
					got.result.Fallback != tc.wantFallback {
					t.Fatalf("got %+v, err %v; want fallback=%t, err %v",
						got.result, got.err, tc.wantFallback, tc.wantErr)
				}

				if tc.wantFallback {
					want := []domain.UserID{"u3", "u10", "u2"}
					if !slices.Equal(got.result.IDs, want) {
						t.Fatalf("got IDs %v, want %v", got.result.IDs, want)
					}
				} else if got.result.IDs != nil {
					t.Fatalf("canceled request returned IDs %v", got.result.IDs)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("client did not finish")
			}

			select {
			case <-service.Canceled():
			case <-time.After(5 * time.Second):
				t.Fatal("server did not observe RPC cancellation")
			}
		})
	}
}

func TestGRPCConcurrentCallsReuseConnection(t *testing.T) {
	client, dials := newTestGRPCClient(t, ranking.Server{}, 5*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const requests = 12
	finished := make(chan error, requests)
	input := sampleCandidates()
	want := []domain.UserID{"u3", "u10", "u2"}

	for range requests {
		go func() {
			got, err := client.Rank(ctx, input)
			if err != nil {
				finished <- err
				return
			}
			if got.Fallback || !slices.Equal(got.IDs, want) {
				finished <- fmt.Errorf("unexpected result: %+v", got)
				return
			}
			finished <- nil
		}()
	}

	for range requests {
		select {
		case err := <-finished:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("concurrent RPC calls did not finish")
		}
	}

	if got := dials.Load(); got != 1 {
		t.Fatalf("got %d connections for %d requests, want 1",
			got, requests)
	}
}
