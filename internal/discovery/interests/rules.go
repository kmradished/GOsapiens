package interests

import "github.com/kmradished/GOsapiens/internal/domain"

func Discover(current domain.Profile, candidates []domain.Profile) []AnonymousCard {
	result := make([]AnonymousCard, 0)

	for _, candidate := range candidates {
		if card, ok := DiscoverCard(current, candidate); ok {
			result = append(result, card)
		}
	}

	return result
}

// DiscoverCard applies the same shared-interest rule to an individual profile.
func DiscoverCard(current, candidate domain.Profile) (AnonymousCard, bool) {
	if candidate.ID == current.ID || !candidate.Active {
		return AnonymousCard{}, false
	}
	card := AnonymousCard{
		CandidateID:  candidate.ID,
		CommonMovies: common(current.Interests.Movies, candidate.Interests.Movies),
		CommonMusic:  common(current.Interests.Music, candidate.Interests.Music),
		CommonBooks:  common(current.Interests.Books, candidate.Interests.Books),
	}
	return card, len(card.CommonMovies)+len(card.CommonMusic)+len(card.CommonBooks) > 0
}

func common(left, right []string) []string {
	rightSet := make(map[string]struct{}, len(right))
	for _, value := range right {
		rightSet[value] = struct{}{}
	}

	result := make([]string, 0)
	seen := make(map[string]struct{})

	for _, value := range left {
		if _, exists := rightSet[value]; !exists {
			continue
		}

		if _, alreadyAdded := seen[value]; alreadyAdded {
			continue
		}

		result = append(result, value)
		seen[value] = struct{}{}
	}

	return result
}
