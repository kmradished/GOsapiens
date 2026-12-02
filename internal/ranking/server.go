package ranking

import (
	"cmp"
	"context"
	"slices"
	"strings"

	rankingv1 "github.com/kmradished/GOsapiens/api/ranking/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const maxCandidates = 100

type Server struct {
	rankingv1.UnimplementedRankingServiceServer
}

type scoredCandidate struct {
	id    string
	score int64
}

func (Server) Rank(ctx context.Context, req *rankingv1.RankRequest) (*rankingv1.RankResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}

	candidates := req.GetCandidates()
	if len(candidates) > maxCandidates {
		return nil, status.Errorf(codes.InvalidArgument, "at most %d candidates are allowed", maxCandidates)
	}

	scored := make([]scoredCandidate, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for i, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, status.FromContextError(err).Err()
		}

		id := candidate.GetCandidateId()
		if strings.TrimSpace(id) == "" {
			return nil, status.Errorf(codes.InvalidArgument, "candidates[%d]: candidate_id is required", i)
		}
		if _, ok := seen[id]; ok {
			return nil, status.Errorf(codes.InvalidArgument, "candidates[%d]: duplicate candidate_id", i)
		}
		seen[id] = struct{}{}

		movies := candidate.GetCommonMoviesCount()
		music := candidate.GetCommonMusicCount()
		books := candidate.GetCommonBooksCount()
		if movies < 0 || music < 0 || books < 0 {
			return nil, status.Errorf(codes.InvalidArgument, "candidates[%d]: counts must be non-negative", i)
		}

		scored = append(scored, scoredCandidate{
			id:    id,
			score: int64(movies) + int64(music) + int64(books),
		})
	}

	slices.SortFunc(scored, func(a, b scoredCandidate) int {
		if a.score != b.score {
			return cmp.Compare(b.score, a.score)
		}
		return cmp.Compare(a.id, b.id)
	})

	ids := make([]string, len(scored))
	for i, candidate := range scored {
		ids[i] = candidate.id
	}
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	return &rankingv1.RankResponse{CandidateIds: ids}, nil
}
