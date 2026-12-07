package rankingclient

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kmradished/GOsapiens/internal/domain"
)

var (
	ErrInvalidConfig     = errors.New("invalid ranking client configuration")
	ErrInvalidCandidates = errors.New("invalid ranking candidates")
	ErrInvalidResponse   = errors.New("ranking response is not an exact permutation of requested IDs")
)

type Candidate struct {
	ID                domain.UserID
	CommonMoviesCount int32
	CommonMusicCount  int32
	CommonBooksCount  int32
}

type Result struct {
	IDs           []domain.UserID
	Fallback      bool
	FallbackCause error `json:"-"`
}

type RankFunc func(context.Context, []Candidate) ([]domain.UserID, error)

type Client struct {
	rank    RankFunc
	timeout time.Duration
}

func New(rank RankFunc, timeout time.Duration) (*Client, error) {
	if rank == nil || timeout <= 0 {
		return nil, ErrInvalidConfig
	}
	return &Client{rank: rank, timeout: timeout}, nil
}

func (c *Client) Rank(ctx context.Context, candidates []Candidate) (Result, error) {
	if err := contextError(ctx); err != nil {
		return Result{}, err
	}
	if err := validateCandidates(candidates); err != nil {
		return Result{}, err
	}
	if len(candidates) == 0 {
		return Result{IDs: []domain.UserID{}}, nil
	}

	rpcCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	request := append([]Candidate(nil), candidates...)
	ids, err := c.rank(rpcCtx, request)

	if parentErr := contextError(ctx); parentErr != nil {
		return Result{}, parentErr
	}

	cause := errors.Join(err, contextError(rpcCtx))
	if cause == nil && !isPermutation(candidates, ids) {
		cause = ErrInvalidResponse
	}

	if cause != nil {
		ids = localOrder(candidates)
		cause = fmt.Errorf("ranking fallback: %w", cause)
	} else {
		ids = append([]domain.UserID(nil), ids...)
	}

	if err := contextError(ctx); err != nil {
		return Result{}, err
	}

	return Result{
		IDs:           ids,
		Fallback:      cause != nil,
		FallbackCause: cause,
	}, nil
}

func contextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

func validateCandidates(candidates []Candidate) error {
	seen := make(map[domain.UserID]struct{}, len(candidates))
	for i, candidate := range candidates {
		if strings.TrimSpace(string(candidate.ID)) == "" {
			return fmt.Errorf("%w: candidate %d has an empty ID",
				ErrInvalidCandidates, i)
		}
		if _, exists := seen[candidate.ID]; exists {
			return fmt.Errorf("%w: duplicate ID %q",
				ErrInvalidCandidates, candidate.ID)
		}
		seen[candidate.ID] = struct{}{}

		if candidate.CommonMoviesCount < 0 ||
			candidate.CommonMusicCount < 0 ||
			candidate.CommonBooksCount < 0 {
			return fmt.Errorf("%w: negative counts for %q",
				ErrInvalidCandidates, candidate.ID)
		}
	}
	return nil
}

func isPermutation(candidates []Candidate, ids []domain.UserID) bool {
	if len(ids) != len(candidates) {
		return false
	}

	remaining := make(map[domain.UserID]struct{}, len(candidates))
	for _, candidate := range candidates {
		remaining[candidate.ID] = struct{}{}
	}
	for _, id := range ids {
		if _, exists := remaining[id]; !exists {
			return false
		}
		delete(remaining, id)
	}
	return len(remaining) == 0
}

func localOrder(candidates []Candidate) []domain.UserID {
	ordered := append([]Candidate(nil), candidates...)
	sort.Slice(ordered, func(i, j int) bool {
		left, right := score(ordered[i]), score(ordered[j])
		if left != right {
			return left > right
		}
		return ordered[i].ID < ordered[j].ID
	})

	ids := make([]domain.UserID, len(ordered))
	for i, candidate := range ordered {
		ids[i] = candidate.ID
	}
	return ids
}

func score(candidate Candidate) int64 {
	return int64(candidate.CommonMoviesCount) +
		int64(candidate.CommonMusicCount) +
		int64(candidate.CommonBooksCount)
}
