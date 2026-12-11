package rankingclient

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	rankingv1 "github.com/kmradished/GOsapiens/api/ranking/v1"
	"github.com/kmradished/GOsapiens/internal/domain"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type GRPCClient struct {
	*Client
	conn *grpc.ClientConn
}

func NewGRPC(
	target string,
	timeout time.Duration,
	options ...grpc.DialOption,
) (*GRPCClient, error) {
	if strings.TrimSpace(target) == "" ||
		target != strings.TrimSpace(target) ||
		timeout <= 0 {
		return nil, ErrInvalidConfig
	}

	dialOptions := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	}
	dialOptions = append(dialOptions, options...)

	conn, err := grpc.NewClient(target, dialOptions...)
	if err != nil {
		return nil, fmt.Errorf("create ranking connection: %w", err)
	}

	client, err := NewWithService(rankingv1.NewRankingServiceClient(conn), timeout)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &GRPCClient{Client: client, conn: conn}, nil
}

// NewWithService reuses a service stub owned by the caller, including its connection.
func NewWithService(service rankingv1.RankingServiceClient, timeout time.Duration) (*Client, error) {
	if service == nil {
		return nil, ErrInvalidConfig
	}
	return New(func(
		ctx context.Context,
		candidates []Candidate,
	) ([]domain.UserID, error) {
		request := &rankingv1.RankRequest{
			Candidates: make([]*rankingv1.Candidate, len(candidates)),
		}
		for i, candidate := range candidates {
			request.Candidates[i] = &rankingv1.Candidate{
				CandidateId:       string(candidate.ID),
				CommonMoviesCount: candidate.CommonMoviesCount,
				CommonMusicCount:  candidate.CommonMusicCount,
				CommonBooksCount:  candidate.CommonBooksCount,
			}
		}

		response, err := service.Rank(ctx, request)
		if err != nil {
			return nil, fmt.Errorf("ranking RPC: %w", err)
		}
		if response == nil {
			return nil, errors.New("ranking RPC returned no response")
		}

		responseIDs := response.GetCandidateIds()
		ids := make([]domain.UserID, len(responseIDs))
		for i, id := range responseIDs {
			ids[i] = domain.UserID(id)
		}
		return ids, nil
	}, timeout)
}

func (c *GRPCClient) Close() error {
	return c.conn.Close()
}
