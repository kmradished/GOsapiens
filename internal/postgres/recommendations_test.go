//go:build dbintegration

package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/kmradished/GOsapiens/internal/application"
	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/rankingclient"
)

func TestRecommendationWindowAndPages(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := s.Pool.Exec(ctx, `
		TRUNCATE matches, pairs, profiles;
		INSERT INTO profiles (id, name, active, movies, music, books, position) VALUES
		    ('actor', 'Actor', true, ARRAY['Dune','Arrival'], ARRAY['Bowie'], ARRAY['Solaris'], 1),
		    ('blocked-by', 'Excluded', true, ARRAY['Dune','Arrival'], ARRAY['Bowie'], ARRAY['Solaris'], 2),
		    ('blocked-out', 'Excluded', true, ARRAY['Dune','Arrival'], ARRAY['Bowie'], ARRAY['Solaris'], 3),
		    ('liked', 'Excluded', true, ARRAY['Dune','Arrival'], ARRAY['Bowie'], ARRAY['Solaris'], 4),
		    ('inactive', 'Excluded', false, ARRAY['Dune','Arrival'], ARRAY['Bowie'], ARRAY['Solaris'], 5),
		    ('11', 'Private', true, ARRAY['Dune'], '{}', '{}', 6),
		    ('12', 'Private', true, ARRAY['Dune'], '{}', '{}', 7),
		    ('13', 'Private', true, ARRAY['Dune'], ARRAY['Bowie'], '{}', 8),
		    ('other-interest', 'Private', true, ARRAY['Arrival'], ARRAY['Bowie'], ARRAY['Solaris'], 9);
		INSERT INTO pairs (left_id, right_id, left_liked, right_liked, left_blocked, right_blocked) VALUES
		    ('actor', 'blocked-by', false, false, false, true),
		    ('actor', 'blocked-out', false, false, true, false),
		    ('actor', 'liked', true, false, false, false),
		    ('11', 'actor', true, false, false, false);`)
	if err != nil {
		t.Fatal(err)
	}
	_, ids, err := s.RecommendationWindow(ctx, "actor", 3)
	if err != nil || !slices.Equal(ids, []domain.UserID{"11", "12", "13"}) {
		t.Fatalf("window=%v err=%v", ids, err)
	}
	if _, _, err := s.RecommendationWindow(ctx, "missing", 3); !errors.Is(err, domain.ErrProfileNotFound) {
		t.Fatalf("missing actor: %v", err)
	}
	rank, err := rankingclient.New(func(_ context.Context, candidates []rankingclient.Candidate) ([]domain.UserID, error) {
		want := []rankingclient.Candidate{
			{ID: "11", CommonMoviesCount: 1},
			{ID: "12", CommonMoviesCount: 1},
			{ID: "13", CommonMoviesCount: 1, CommonMusicCount: 1},
		}
		if !slices.Equal(candidates, want) {
			t.Fatalf("ranking input=%+v want=%+v", candidates, want)
		}
		return []domain.UserID{"13", "11", "12"}, nil
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	service := application.NewRecommendationService(s, rank.Rank, 2)
	for _, page := range []struct {
		offset int
		ids    []domain.UserID
	}{{0, []domain.UserID{"13", "11"}}, {2, []domain.UserID{"12"}}, {0, []domain.UserID{"13", "11"}}} {
		result, err := service.Recommend(ctx, "actor", application.DiscoveryQuery{Interest: "Dune", Limit: 2, Offset: page.offset})
		if err != nil || result.Partial || result.Fallback || len(result.Cards) != len(page.ids) {
			t.Fatalf("offset=%d result=%+v err=%v", page.offset, result, err)
		}
		for i, id := range page.ids {
			if result.Cards[i].CandidateID != id {
				t.Fatalf("offset=%d cards=%+v want IDs=%v", page.offset, result.Cards, page.ids)
			}
		}
	}
	discovery := application.NewDiscoveryServiceWithStore(s, nil)
	previous, err := discovery.DiscoverContext(ctx, "actor", application.DiscoveryQuery{Interest: "Dune", Limit: 2})
	if err != nil || len(previous) != 2 || previous[0].CandidateID != "11" || previous[1].CandidateID != "12" {
		t.Fatalf("previous discovery order=%+v err=%v", previous, err)
	}

	_, err = s.Pool.Exec(ctx, `
		INSERT INTO profiles (id, name, movies, position)
		SELECT 'candidate-' || i, 'Private', ARRAY['Dune'], 10+i
		FROM generate_series(1, 120) AS numbers(i)`)
	if err != nil {
		t.Fatal(err)
	}
	_, ids, err = s.RecommendationWindow(ctx, "actor", application.RecommendationWindow)
	if err != nil || len(ids) != 100 || ids[0] != "11" || ids[99] != "candidate-96" {
		t.Fatalf("bounded window=%v err=%v", ids, err)
	}
}

func TestRecommendationsSkipUnavailableProfilesBeforeLimit(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := s.Pool.Exec(ctx, `
		TRUNCATE matches, pairs, profiles;
		INSERT INTO profiles (id, name, movies, position)
		VALUES ('actor', 'Actor', ARRAY['Dune'], 1);
		INSERT INTO profiles (id, name, active, movies, position)
		SELECT 'candidate-' || i, 'Candidate', i > 25, ARRAY['Dune'], i + 1
		FROM generate_series(1, 101) AS numbers(i);
		INSERT INTO pairs (left_id, right_id, left_liked, left_blocked, right_blocked)
		SELECT 'actor', 'candidate-' || i, i > 75, i BETWEEN 51 AND 75, i BETWEEN 26 AND 50
		FROM generate_series(26, 100) AS numbers(i);`)
	if err != nil {
		t.Fatal(err)
	}

	const firstEligible = domain.UserID("candidate-101")
	ranked := false
	rank := func(_ context.Context, candidates []rankingclient.Candidate) (rankingclient.Result, error) {
		ranked = true
		want := []rankingclient.Candidate{{ID: firstEligible, CommonMoviesCount: 1}}
		if !slices.Equal(candidates, want) {
			t.Fatalf("ranking input=%+v want=%+v", candidates, want)
		}
		return rankingclient.Result{IDs: []domain.UserID{firstEligible}}, nil
	}
	service := application.NewRecommendationService(s, rank, 2)
	result, err := service.Recommend(ctx, "actor", application.DiscoveryQuery{Interest: "Dune", Limit: 1})
	if err != nil || !ranked || result.Partial || result.Fallback || len(result.Cards) != 1 || result.Cards[0].CandidateID != firstEligible {
		t.Fatalf("first eligible candidate = %+v, ranked=%t, err=%v", result, ranked, err)
	}
}
