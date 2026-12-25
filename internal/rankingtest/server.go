package rankingtest

import (
	"context"
	"sync"

	rankingv1 "github.com/kmradished/GOsapiens/api/ranking/v1"
	"github.com/kmradished/GOsapiens/internal/ranking"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type UnavailableServer struct {
	rankingv1.UnimplementedRankingServiceServer
}

func (UnavailableServer) Rank(context.Context, *rankingv1.RankRequest) (*rankingv1.RankResponse, error) {
	return nil, status.Error(codes.Unavailable, "ranking is unavailable")
}

type BlockingServer struct {
	rankingv1.UnimplementedRankingServiceServer
	started  chan struct{}
	released chan struct{}
	canceled chan struct{}
	start    sync.Once
	release  sync.Once
	cancel   sync.Once
}

func NewBlockingServer() *BlockingServer {
	return &BlockingServer{
		started:  make(chan struct{}),
		released: make(chan struct{}),
		canceled: make(chan struct{}),
	}
}

func (s *BlockingServer) Started() <-chan struct{} {
	return s.started
}

func (s *BlockingServer) Release() {
	s.release.Do(func() { close(s.released) })
}

func (s *BlockingServer) Canceled() <-chan struct{} {
	return s.canceled
}

func (s *BlockingServer) Rank(ctx context.Context, req *rankingv1.RankRequest) (*rankingv1.RankResponse, error) {
	s.start.Do(func() { close(s.started) })
	select {
	case <-ctx.Done():
		s.cancel.Do(func() { close(s.canceled) })
		return nil, status.FromContextError(ctx.Err()).Err()
	case <-s.released:
		return ranking.Server{}.Rank(ctx, req)
	}
}
