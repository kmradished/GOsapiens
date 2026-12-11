package application

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/kmradished/GOsapiens/internal/discovery/interests"
	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/rankingclient"
)

const (
	RecommendationWindow    = 100
	recommendationBatchSize = 25
)

type RecommendationSource interface {
	// RecommendationWindow supplies the actor and unique, eligible IDs in catalog order.
	RecommendationWindow(ctx context.Context, actorID domain.UserID, limit int) (domain.Interests, []domain.UserID, error)
	// A missing ID or nil category means unknown. An empty non-nil category is known.
	RecommendationInterests(ctx context.Context, ids []domain.UserID) (map[domain.UserID]domain.Interests, error)
}

type RecommendationResult struct {
	Cards         []interests.AnonymousCard
	Fallback      bool
	Partial       bool
	FallbackCause error
	PartialCause  error
}

type RecommendationService struct {
	source  RecommendationSource
	rank    func(context.Context, []rankingclient.Candidate) (rankingclient.Result, error)
	workers int
}

func NewRecommendationService(source RecommendationSource, rank func(context.Context, []rankingclient.Candidate) (rankingclient.Result, error), workers int) *RecommendationService {
	return &RecommendationService{source: source, rank: rank, workers: max(1, workers)}
}

func (s *RecommendationService) Recommend(ctx context.Context, actorID domain.UserID, query DiscoveryQuery) (RecommendationResult, error) {
	if !query.ValidPage() {
		return RecommendationResult{}, fmt.Errorf("invalid recommendation pagination: limit=%d offset=%d", query.Limit, query.Offset)
	}
	if err := ctx.Err(); err != nil {
		return RecommendationResult{}, err
	}
	actorInterests, ids, err := s.source.RecommendationWindow(ctx, actorID, RecommendationWindow)
	if err != nil {
		return RecommendationResult{}, fmt.Errorf("read recommendation window: %w", err)
	}

	current := domain.Profile{ID: actorID, Interests: actorInterests}
	batches := s.prepareBatches(ctx, current, ids, query.Interest)
	if err := ctx.Err(); err != nil {
		return RecommendationResult{}, err
	}
	result := RecommendationResult{Cards: []interests.AnonymousCard{}}
	byID := make(map[domain.UserID]interests.AnonymousCard, len(ids))
	candidates := make([]rankingclient.Candidate, 0, len(ids))
	for _, batch := range batches {
		result.PartialCause = errors.Join(result.PartialCause, batch.err)
		for _, card := range batch.cards {
			byID[card.CandidateID] = card
			candidates = append(candidates, rankingclient.Candidate{
				ID:                card.CandidateID,
				CommonMoviesCount: int32(len(card.CommonMovies)),
				CommonMusicCount:  int32(len(card.CommonMusic)),
				CommonBooksCount:  int32(len(card.CommonBooks)),
			})
		}
	}
	result.Partial = result.PartialCause != nil
	if len(candidates) == 0 {
		return result, ctx.Err()
	}
	ranked, err := s.rank(ctx, candidates)
	if err != nil {
		return RecommendationResult{}, fmt.Errorf("rank recommendations: %w", err)
	}
	result.Fallback, result.FallbackCause = ranked.Fallback, ranked.FallbackCause
	if query.Offset < len(ranked.IDs) {
		end := query.Offset + min(query.Limit, len(ranked.IDs)-query.Offset)
		for _, id := range ranked.IDs[query.Offset:end] {
			result.Cards = append(result.Cards, byID[id])
		}
	}
	if err := ctx.Err(); err != nil {
		return RecommendationResult{}, err
	}
	return result, nil
}

type recommendationBatch struct {
	cards []interests.AnonymousCard
	err   error
}

func (s *RecommendationService) prepareBatches(ctx context.Context, current domain.Profile, ids []domain.UserID, interest string) []recommendationBatch {
	batches := make([]recommendationBatch, (len(ids)+recommendationBatchSize-1)/recommendationBatchSize)
	workers := min(s.workers, len(batches))
	prepare := func(worker int) {
		for index := worker; index < len(batches) && ctx.Err() == nil; index += workers {
			start := index * recommendationBatchSize
			end := min(start+recommendationBatchSize, len(ids))
			batches[index] = s.prepareBatch(ctx, current, ids[start:end], interest)
		}
	}
	if workers == 1 {
		prepare(0)
		return batches
	}
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			prepare(worker)
		}()
	}
	wg.Wait()
	return batches
}

func (s *RecommendationService) prepareBatch(ctx context.Context, current domain.Profile, ids []domain.UserID, interest string) recommendationBatch {
	features, err := s.source.RecommendationInterests(ctx, ids)
	if err != nil {
		return recommendationBatch{err: fmt.Errorf("read interests batch starting at %q: %w", ids[0], err)}
	}
	batch := recommendationBatch{}
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		values, ok := features[id]
		if !ok {
			batch.err = errors.Join(batch.err, fmt.Errorf("missing interests for %q", id))
			continue
		}
		if values.Movies == nil || values.Music == nil || values.Books == nil {
			batch.err = errors.Join(batch.err, fmt.Errorf("incomplete interests for %q", id))
		}
		// Discover requires positive evidence of shared interests. Unknown categories
		// can contribute neither to eligibility nor to the explicit interest filter.
		card, ok := interests.DiscoverCard(current, domain.Profile{ID: id, Active: true, Interests: values})
		if ok && matchesInterest(card, interest) {
			batch.cards = append(batch.cards, card)
		}
	}
	return batch
}

func matchesInterest(card interests.AnonymousCard, interest string) bool {
	return interest == "" || slices.Contains(card.CommonMovies, interest) ||
		slices.Contains(card.CommonMusic, interest) || slices.Contains(card.CommonBooks, interest)
}
