package application_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/kmradished/GOsapiens/internal/application"
	"github.com/kmradished/GOsapiens/internal/discovery/available"
	"github.com/kmradished/GOsapiens/internal/discovery/interests"
	"github.com/kmradished/GOsapiens/internal/domain"
)

type discoveryPageFunc func(context.Context, domain.UserID, application.DiscoveryQuery, []domain.UserID) ([]interests.AnonymousCard, error)

func (f discoveryPageFunc) DiscoveryPage(ctx context.Context, actorID domain.UserID, query application.DiscoveryQuery, excluded []domain.UserID) ([]interests.AnonymousCard, error) {
	return f(ctx, actorID, query, excluded)
}

func TestDiscoveryStoreGetsPageWithAdditionalExclusions(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	query := application.DiscoveryQuery{Interest: "Dune", Limit: 1, Offset: 5}
	store := discoveryPageFunc(func(gotCtx context.Context, actorID domain.UserID, gotQuery application.DiscoveryQuery, excluded []domain.UserID) ([]interests.AnonymousCard, error) {
		if gotCtx != ctx || actorID != "u1" || gotQuery != query || !slices.Equal(excluded, []domain.UserID{"viewed", "disliked"}) {
			t.Fatalf("unexpected discovery call: actor=%q query=%+v excluded=%v", actorID, gotQuery, excluded)
		}
		return []interests.AnonymousCard{{CandidateID: "u2", CommonMovies: []string{"Dune"}}}, nil
	})
	exclusions := available.NewMemoryExclusions(nil,
		[]domain.View{{ViewerID: "u1", CandidateID: "viewed"}},
		[]domain.Reaction{{SenderID: "u1", ReceiverID: "disliked", Kind: domain.ReactionDislike}})
	service := application.NewDiscoveryServiceWithStore(store, exclusions)
	cards, err := service.DiscoverContext(ctx, "u1", query)
	if err != nil || len(cards) != 1 || cards[0].CandidateID != "u2" {
		t.Fatalf("filtered page = %v, %v", cards, err)
	}
}

func TestDiscoveryStoreErrors(t *testing.T) {
	for _, wantErr := range []error{domain.ErrProfileNotFound, domain.ErrDatabaseUnavailable, context.Canceled} {
		t.Run(wantErr.Error(), func(t *testing.T) {
			store := discoveryPageFunc(func(_ context.Context, _ domain.UserID, _ application.DiscoveryQuery, excluded []domain.UserID) ([]interests.AnonymousCard, error) {
				if len(excluded) != 0 {
					t.Fatalf("unexpected exclusions: %v", excluded)
				}
				return nil, wantErr
			})
			service := application.NewDiscoveryServiceWithStore(store, nil)
			cards, err := service.DiscoverContext(context.Background(), "u1", application.DiscoveryQuery{Limit: 20})
			if cards != nil || !errors.Is(err, wantErr) {
				t.Fatalf("Discover() = %v, %v", cards, err)
			}
		})
	}
}
