package ranking_test

import (
	"context"
	"net"
	"slices"
	"testing"
	"time"

	rankingv1 "github.com/kmradished/GOsapiens/api/ranking/v1"
	"github.com/kmradished/GOsapiens/internal/ranking"
	"github.com/kmradished/GOsapiens/internal/rankingtest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func newRankingClient(t *testing.T, service rankingv1.RankingServiceServer) rankingv1.RankingServiceClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	rankingv1.RegisterRankingServiceServer(server, service)

	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
		if err := <-stopped; err != nil && err != grpc.ErrServerStopped {
			t.Errorf("serve gRPC: %v", err)
		}
	})

	conn, err := grpc.NewClient("passthrough:///ranking",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return rankingv1.NewRankingServiceClient(conn)
}

func TestRankOverGRPC(t *testing.T) {
	client := newRankingClient(t, ranking.Server{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req := &rankingv1.RankRequest{Candidates: []*rankingv1.Candidate{
		{CandidateId: "u3", CommonMoviesCount: 1},
		{CandidateId: "u2", CommonBooksCount: 1},
		{CandidateId: "u1", CommonMusicCount: 2},
	}}
	resp, err := client.Rank(ctx, req)
	want := []string{"u1", "u2", "u3"}
	if err != nil || !slices.Equal(resp.GetCandidateIds(), want) {
		t.Fatalf("candidate IDs = %v, error = %v, want %v", resp.GetCandidateIds(), err, want)
	}

	req.Candidates[0].CandidateId = "u2"
	if _, err := client.Rank(ctx, req); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("duplicate ID: error = %v, want InvalidArgument", err)
	}
}

func TestUnavailableOverGRPC(t *testing.T) {
	client := newRankingClient(t, rankingtest.UnavailableServer{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := client.Rank(ctx, &rankingv1.RankRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("error = %v, want Unavailable", err)
	}
}

func TestBlockingRankingOverGRPC(t *testing.T) {
	tests := []struct {
		name   string
		budget time.Duration
		finish func(*rankingtest.BlockingServer, context.CancelFunc)
		code   codes.Code
	}{
		{name: "release", budget: 5 * time.Second, finish: func(server *rankingtest.BlockingServer, _ context.CancelFunc) { server.Release() }, code: codes.OK},
		{name: "cancel", budget: 5 * time.Second, finish: func(_ *rankingtest.BlockingServer, cancel context.CancelFunc) { cancel() }, code: codes.Canceled},
		{name: "deadline", budget: time.Second, finish: func(_ *rankingtest.BlockingServer, _ context.CancelFunc) {}, code: codes.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := rankingtest.NewBlockingServer()
			client := newRankingClient(t, server)
			wait, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()

			ctx, cancel := context.WithTimeout(wait, tt.budget)
			defer cancel()
			req := &rankingv1.RankRequest{Candidates: []*rankingv1.Candidate{{CandidateId: "u1"}}}
			type rankResult struct {
				response *rankingv1.RankResponse
				err      error
			}
			done := make(chan rankResult, 1)
			go func() {
				resp, err := client.Rank(ctx, req)
				done <- rankResult{response: resp, err: err}
			}()

			select {
			case <-server.Started():
			case <-wait.Done():
				t.Fatal("RPC did not reach the server")
			}
			tt.finish(server, cancel)
			select {
			case result := <-done:
				if status.Code(result.err) != tt.code {
					t.Fatalf("error = %v, want %v", result.err, tt.code)
				}
				if tt.code == codes.OK && !slices.Equal(result.response.GetCandidateIds(), []string{"u1"}) {
					t.Fatalf("candidate IDs = %v, want [u1]", result.response.GetCandidateIds())
				}
			case <-wait.Done():
				t.Fatal("RPC did not finish")
			}
			if tt.code != codes.OK {
				select {
				case <-server.Canceled():
				case <-wait.Done():
					t.Fatal("server did not observe RPC cancellation")
				}
			}
		})
	}
}
