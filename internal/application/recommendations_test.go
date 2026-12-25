package application_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kmradished/GOsapiens/internal/application"
	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/rankingclient"
)

type recommendationSource struct {
	ids       []domain.UserID
	windowErr error
	batch     func(context.Context, []domain.UserID) (map[domain.UserID]domain.Interests, error)
}

func (s recommendationSource) RecommendationWindow(_ context.Context, _ domain.UserID, limit int) (domain.Interests, []domain.UserID, error) {
	ids := s.ids[:min(len(s.ids), limit)]
	return domain.Interests{Movies: []string{"Dune", "Dune", "Arrival"}, Music: []string{"Bowie"}, Books: []string{"Solaris"}}, ids, s.windowErr
}

func (s recommendationSource) RecommendationInterests(ctx context.Context, ids []domain.UserID) (map[domain.UserID]domain.Interests, error) {
	return s.batch(ctx, ids)
}

func TestRecommendationsFiltersRanksThenPaginates(t *testing.T) {
	src := recommendationSource{
		ids: []domain.UserID{"11", "12", "13", "no-overlap", "wrong-filter"},
		batch: func(_ context.Context, _ []domain.UserID) (map[domain.UserID]domain.Interests, error) {
			return map[domain.UserID]domain.Interests{
				"11":           {Movies: []string{"Dune"}, Music: []string{}, Books: []string{}},
				"12":           {Movies: []string{"Dune"}, Music: []string{}, Books: []string{"Solaris"}},
				"13":           {Movies: []string{"Arrival", "Dune", "Dune"}, Music: []string{"Bowie"}, Books: []string{"Solaris"}},
				"no-overlap":   {Movies: []string{"Other"}, Music: []string{}, Books: []string{}},
				"wrong-filter": {Movies: []string{"Arrival"}, Music: []string{"Bowie"}, Books: []string{"Solaris"}},
				"excluded":     {Movies: []string{"Dune", "Arrival"}, Music: []string{"Bowie"}, Books: []string{"Solaris"}},
			}, nil
		},
	}
	rank, err := rankingclient.New(func(_ context.Context, input []rankingclient.Candidate) ([]domain.UserID, error) {
		want := []rankingclient.Candidate{
			{ID: "11", CommonMoviesCount: 1},
			{ID: "12", CommonMoviesCount: 1, CommonBooksCount: 1},
			{ID: "13", CommonMoviesCount: 2, CommonMusicCount: 1, CommonBooksCount: 1},
		}
		if !slices.Equal(input, want) {
			t.Fatalf("ranking got %+v, want %+v", input, want)
		}
		return []domain.UserID{"13", "11", "12"}, nil
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s := application.NewRecommendationService(src, rank.Rank, 2)
	query := application.DiscoveryQuery{Limit: 2, Interest: "Dune"}
	first, err := s.Recommend(context.Background(), "actor", query)
	if err != nil || first.Partial || first.Fallback || len(first.Cards) != 2 ||
		first.Cards[0].CandidateID != "13" || first.Cards[1].CandidateID != "11" ||
		!slices.Equal(first.Cards[0].CommonMovies, []string{"Dune", "Arrival"}) {
		t.Fatalf("first page = %+v, err=%v", first, err)
	}
	repeat, err := s.Recommend(context.Background(), "actor", query)
	if err != nil || !reflect.DeepEqual(first, repeat) {
		t.Fatalf("repeated page = %+v, err=%v", repeat, err)
	}
	query.Offset = 2
	second, err := s.Recommend(context.Background(), "actor", query)
	if err != nil || len(second.Cards) != 1 || second.Cards[0].CandidateID != "12" {
		t.Fatalf("second page = %+v, err=%v", second, err)
	}
	query.Offset = int(^uint(0) >> 1)
	empty, err := s.Recommend(context.Background(), "actor", query)
	if err != nil || empty.Cards == nil || len(empty.Cards) != 0 {
		t.Fatalf("last page = %+v, err=%v", empty, err)
	}
}

func TestRecommendationsPartialAndFallbackAreIndependent(t *testing.T) {
	ids := recommendationIDs(26)
	batchErr := errors.New("batch unavailable")
	catalogErr := errors.New("catalog unavailable")
	src := recommendationSource{
		ids: ids,
		batch: func(_ context.Context, batch []domain.UserID) (map[domain.UserID]domain.Interests, error) {
			if batch[0] == ids[25] {
				return nil, batchErr
			}
			return map[domain.UserID]domain.Interests{
				ids[0]: {Movies: []string{"Dune"}, Books: []string{}},
				ids[1]: {Movies: []string{}, Music: []string{}},
				ids[2]: {Movies: []string{"Arrival"}, Books: []string{}},
			}, nil
		},
	}
	invalidResponse := false
	rank, err := rankingclient.New(func(_ context.Context, input []rankingclient.Candidate) ([]domain.UserID, error) {
		if len(input) != 1 || input[0].ID != ids[0] {
			t.Fatalf("ineligible ID reached ranking: %+v", input)
		}
		if invalidResponse {
			return []domain.UserID{"unexpected"}, nil
		}
		return []domain.UserID{ids[0]}, nil
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	query := application.DiscoveryQuery{Limit: 20, Interest: "Dune"}
	s := application.NewRecommendationService(src, rank.Rank, 2)
	result, err := s.Recommend(context.Background(), "actor", query)
	if err != nil || !result.Partial || result.Fallback || !errors.Is(result.PartialCause, batchErr) ||
		len(result.Cards) != 1 || result.Cards[0].CandidateID != ids[0] {
		t.Fatalf("partial result with healthy ranking = %+v, err=%v", result, err)
	}
	invalidResponse = true
	result, err = s.Recommend(context.Background(), "actor", query)
	if err != nil || !result.Partial || !result.Fallback ||
		!errors.Is(result.PartialCause, batchErr) || !errors.Is(result.FallbackCause, rankingclient.ErrInvalidResponse) ||
		len(result.Cards) != 1 || result.Cards[0].CandidateID != ids[0] {
		t.Fatalf("degraded result = %+v, err=%v", result, err)
	}
	src.batch = func(context.Context, []domain.UserID) (map[domain.UserID]domain.Interests, error) {
		return nil, batchErr
	}
	s = application.NewRecommendationService(src, rank.Rank, 2)
	result, err = s.Recommend(context.Background(), "actor", query)
	if err != nil || !result.Partial || result.Fallback || len(result.Cards) != 0 {
		t.Fatalf("all batches unavailable = %+v, err=%v", result, err)
	}
	src.windowErr = catalogErr
	s = application.NewRecommendationService(src, rank.Rank, 2)
	result, err = s.Recommend(context.Background(), "actor", query)
	if !errors.Is(err, catalogErr) || result.Partial {
		t.Fatalf("catalog failure = %+v, err=%v", result, err)
	}
}

func TestRecommendationsCancellationJoinsWorkersBeforeReturning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	started, cancelled, release := make(chan struct{}, 6), make(chan struct{}, 6), make(chan struct{})
	var calls, active atomic.Int32
	src := recommendationSource{
		ids: recommendationIDs(120),
		batch: func(ctx context.Context, _ []domain.UserID) (map[domain.UserID]domain.Interests, error) {
			calls.Add(1)
			active.Add(1)
			defer active.Add(-1)
			started <- struct{}{}
			<-ctx.Done()
			cancelled <- struct{}{}
			<-release
			return nil, ctx.Err()
		},
	}
	var ranked atomic.Bool
	s := application.NewRecommendationService(src, func(context.Context, []rankingclient.Candidate) (rankingclient.Result, error) {
		ranked.Store(true)
		return rankingclient.Result{}, nil
	}, 2)
	done := make(chan error, 1)
	go func() {
		_, err := s.Recommend(ctx, "actor", application.DiscoveryQuery{Limit: 2})
		done <- err
	}()
	defer func() {
		cancel()
		close(release)
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) || active.Load() != 0 || calls.Load() != 2 || ranked.Load() {
				t.Errorf("err=%v active=%d calls=%d ranked=%t", err, active.Load(), calls.Load(), ranked.Load())
			}
		case <-time.After(2 * time.Second):
			t.Error("recommendation did not join cancelled workers")
		}
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("workers did not start")
		}
	}
	cancel()
	for i := 0; i < 2; i++ {
		select {
		case <-cancelled:
		case <-time.After(time.Second):
			t.Fatal("worker did not receive cancellation")
		}
	}
	select {
	case <-started:
		t.Error("more than two workers entered the source")
	case err := <-done:
		done <- err
		t.Error("returned before workers finished")
	case <-time.After(20 * time.Millisecond):
	}
}

func TestRecommendationsDatabaseFailureCancelsOtherBatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ids := recommendationIDs(26)
	started, stopped := make(chan struct{}), make(chan struct{})
	source := recommendationSource{
		ids: ids,
		batch: func(ctx context.Context, batch []domain.UserID) (map[domain.UserID]domain.Interests, error) {
			if batch[0] == ids[0] {
				close(started)
				<-ctx.Done()
				close(stopped)
				return nil, ctx.Err()
			}
			select {
			case <-started:
				return nil, domain.ErrDatabaseUnavailable
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}
	service := application.NewRecommendationService(source, func(context.Context, []rankingclient.Candidate) (rankingclient.Result, error) {
		t.Fatal("ranking called after database failure")
		return rankingclient.Result{}, nil
	}, 2)
	result, err := service.Recommend(ctx, "actor", application.DiscoveryQuery{Limit: 2})
	if !errors.Is(err, domain.ErrDatabaseUnavailable) || result.Partial || result.Fallback || len(result.Cards) != 0 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("returned before cancelled batch stopped")
	}
}

func recommendationIDs(n int) []domain.UserID {
	ids := make([]domain.UserID, n)
	for i := range ids {
		ids[i] = domain.UserID(fmt.Sprintf("id-%03d", i))
	}
	return ids
}
