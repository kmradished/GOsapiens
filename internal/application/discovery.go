package application

import (
	"context"
	"fmt"
	"slices"

	"github.com/kmradished/GOsapiens/internal/discovery/available"
	"github.com/kmradished/GOsapiens/internal/discovery/interests"
	"github.com/kmradished/GOsapiens/internal/domain"
)

const (
	DefaultDiscoveryLimit = 20
	MaxDiscoveryLimit     = 50
)

type DiscoveryQuery struct {
	Interest string
	Limit    int
	Offset   int
}

func (q DiscoveryQuery) ValidPage() bool {
	return q.Limit >= 1 && q.Limit <= MaxDiscoveryLimit && q.Offset >= 0
}

// LikedIDsReader возвращает список идентификаторов пользователей, которые были лайкнуты данным пользователем
type LikedIDsReader interface {
	LikedIDs(actorID domain.UserID) ([]domain.UserID, error)
}

type DiscoveryService struct {
	profiles   interests.ProfileSource
	exclusions available.ExclusionSource
	likes      LikedIDsReader
	store      DiscoveryStore
}

func NewDiscoveryServiceWithStore(store DiscoveryStore, exclusions available.ExclusionSource) *DiscoveryService {
	return &DiscoveryService{store: store, exclusions: exclusions}
}

func NewDiscoveryService(profiles interests.ProfileSource, exclusions available.ExclusionSource, likes LikedIDsReader) *DiscoveryService {
	return &DiscoveryService{profiles: profiles, exclusions: exclusions, likes: likes}
}

// Discover возвращает список кандидатов для данного пользователя на основе его интересов и исключений
func (s *DiscoveryService) Discover(actorID domain.UserID, query DiscoveryQuery) ([]interests.AnonymousCard, error) {
	return s.DiscoverContext(context.Background(), actorID, query)
}

func (s *DiscoveryService) DiscoverContext(ctx context.Context, actorID domain.UserID, query DiscoveryQuery) ([]interests.AnonymousCard, error) {
	if !query.ValidPage() {
		return nil, fmt.Errorf("invalid discovery pagination: limit=%d offset=%d", query.Limit, query.Offset)
	}
	if s.store != nil {
		return s.discoverFromStore(ctx, actorID, query)
	}
	current, err := s.profiles.Get(actorID)
	if err != nil {
		return nil, fmt.Errorf("get discovery actor profile: %w", err)
	}
	profiles, err := s.profiles.List()
	if err != nil {
		return nil, fmt.Errorf("list discovery profiles: %w", err)
	}
	blocked, err := s.exclusions.BlockedIDs(actorID)
	if err != nil {
		return nil, fmt.Errorf("get discovery blocks: %w", err)
	}
	viewed, err := s.exclusions.ViewedIDs(actorID)
	if err != nil {
		return nil, fmt.Errorf("get discovery views: %w", err)
	}
	reacted, err := s.exclusions.ReactedIDs(actorID)
	if err != nil {
		return nil, fmt.Errorf("get discovery reactions: %w", err)
	}
	liked, err := s.likes.LikedIDs(actorID)
	if err != nil {
		return nil, fmt.Errorf("get discovery likes: %w", err)
	}

	allReactions := append(slices.Clip(reacted), liked...)
	return discoveryPage(actorID, current, profiles, blocked, viewed, allReactions, query), nil
}

func (s *DiscoveryService) discoverFromStore(ctx context.Context, actorID domain.UserID, query DiscoveryQuery) ([]interests.AnonymousCard, error) {
	var excludedIDs []domain.UserID
	if s.exclusions != nil {
		viewed, err := s.exclusions.ViewedIDs(actorID)
		if err != nil {
			return nil, fmt.Errorf("get discovery views: %w", err)
		}
		reacted, err := s.exclusions.ReactedIDs(actorID)
		if err != nil {
			return nil, fmt.Errorf("get discovery reactions: %w", err)
		}
		excludedIDs = append(slices.Clip(viewed), reacted...)
	}
	cards, err := s.store.DiscoveryPage(ctx, actorID, query, excludedIDs)
	if err != nil {
		return nil, fmt.Errorf("read discovery page: %w", err)
	}
	return cards, nil
}

func discoveryPage(actorID domain.UserID, current domain.Profile, profiles []domain.Profile, blocked, viewed, allReactions []domain.UserID, query DiscoveryQuery) []interests.AnonymousCard {
	eligible := available.FilterCandidates(actorID, profiles, blocked, viewed, allReactions)
	eligibleIDs := make(map[domain.UserID]struct{}, len(eligible))
	for _, candidate := range eligible {
		eligibleIDs[candidate.ID] = struct{}{}
	}
	eligibleProfiles := make([]domain.Profile, 0, len(eligible))
	for _, profile := range profiles {
		if _, ok := eligibleIDs[profile.ID]; ok {
			eligibleProfiles = append(eligibleProfiles, profile)
		}
	}

	cards := interests.Discover(current, eligibleProfiles)
	if query.Interest != "" {
		cards = slices.DeleteFunc(cards, func(card interests.AnonymousCard) bool {
			return !matchesInterest(card, query.Interest)
		})
	}
	if query.Offset >= len(cards) {
		return []interests.AnonymousCard{}
	}
	end := query.Offset + min(query.Limit, len(cards)-query.Offset)
	return cards[query.Offset:end]
}
