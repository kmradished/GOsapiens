package postgres

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/kmradished/GOsapiens/internal/application"
	"github.com/kmradished/GOsapiens/internal/discovery/interests"
	"github.com/kmradished/GOsapiens/internal/domain"
)

func (s *Store) DiscoveryPage(ctx context.Context, actorID domain.UserID, query application.DiscoveryQuery, excludedIDs []domain.UserID) ([]interests.AnonymousCard, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validDiscoveryText(string(actorID)) {
		return nil, domain.ErrProfileNotFound
	}
	var interest *string
	if validDiscoveryText(query.Interest) {
		interest = &query.Interest
	}
	exclusions := make([]domain.UserID, 0, len(excludedIDs))
	for _, id := range excludedIDs {
		if validDiscoveryText(string(id)) {
			exclusions = append(exclusions, id)
		}
	}

	rows, err := s.Pool.Query(ctx, discoveryPageSQL, actorID, interest, query.Limit, query.Offset, exclusions)
	if err != nil {
		return nil, classify(err)
	}
	defer rows.Close()

	var actor domain.Profile
	candidates := make([]domain.Profile, 0, query.Limit)
	for rows.Next() {
		var profile domain.Profile
		var position int
		if err := rows.Scan(&profile.ID, &position,
			&profile.Interests.Movies, &profile.Interests.Music, &profile.Interests.Books); err != nil {
			return nil, fmt.Errorf("scan discovery page: %w", classify(err))
		}
		if position == 0 {
			actor = profile
		} else {
			profile.Active = true
			candidates = append(candidates, profile)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}
	if actor.ID == "" {
		return nil, domain.ErrProfileNotFound
	}
	return interests.Discover(actor, candidates), nil
}

const discoveryPageSQL = `
WITH actor AS (
    SELECT id, movies, music, books
    FROM profiles
    WHERE id = $1
), page AS (
    SELECT p.id, p.position, p.movies, p.music, p.books
    FROM profiles p
    CROSS JOIN actor a
    WHERE p.id <> a.id
        AND p.active
        AND p.id <> ALL($5::text[])
        AND CASE
            WHEN $2::text = '' THEN
                p.movies COLLATE "C" && a.movies
                OR p.music COLLATE "C" && a.music
                OR p.books COLLATE "C" && a.books
            ELSE
                ($2 COLLATE "C" = ANY(p.movies) AND $2 COLLATE "C" = ANY(a.movies))
                OR ($2 COLLATE "C" = ANY(p.music) AND $2 COLLATE "C" = ANY(a.music))
                OR ($2 COLLATE "C" = ANY(p.books) AND $2 COLLATE "C" = ANY(a.books))
        END
        AND NOT EXISTS (
            SELECT 1
            FROM pairs x
            WHERE x.left_id = LEAST(a.id, p.id)
                AND x.right_id = GREATEST(a.id, p.id)
                AND (
                    x.left_blocked
                    OR x.right_blocked
                    OR (x.left_id = a.id AND x.left_liked)
                    OR (x.right_id = a.id AND x.right_liked)
                )
        )
    ORDER BY p.position
    LIMIT $3 OFFSET $4
)
SELECT id, 0 AS position, movies, music, books FROM actor
UNION ALL
SELECT id, position, movies, music, books FROM page
ORDER BY position`

func validDiscoveryText(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}

func (s *Store) Profiles(ctx context.Context) ([]domain.Profile, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, name, bio, photo_url, active, movies, music, books
		FROM profiles ORDER BY position`)
	if err != nil {
		return nil, fmt.Errorf("list profiles: %w", classify(err))
	}
	defer rows.Close()
	profiles := make([]domain.Profile, 0)
	for rows.Next() {
		var profile domain.Profile
		if err := rows.Scan(&profile.ID, &profile.Name, &profile.Bio, &profile.PhotoURL,
			&profile.Active, &profile.Interests.Movies, &profile.Interests.Music, &profile.Interests.Books); err != nil {
			return nil, fmt.Errorf("scan discovery profile: %w", err)
		}
		profiles = append(profiles, profile)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read discovery profiles: %w", classify(err))
	}
	return profiles, nil
}

func (s *Store) LikedIDs(ctx context.Context, actorID domain.UserID) ([]domain.UserID, error) {
	return s.discoveryIDs(ctx, `
		SELECT right_id AS id FROM pairs WHERE left_id = $1 AND left_liked
		UNION ALL
		SELECT left_id AS id FROM pairs WHERE right_id = $1 AND right_liked
		ORDER BY id`, actorID)
}

func (s *Store) BlockedIDs(ctx context.Context, actorID domain.UserID) ([]domain.UserID, error) {
	return s.discoveryIDs(ctx, `
		SELECT right_id AS id FROM pairs
		WHERE left_id = $1 AND (left_blocked OR right_blocked)
		UNION ALL
		SELECT left_id AS id FROM pairs
		WHERE right_id = $1 AND (left_blocked OR right_blocked)
		ORDER BY id`, actorID)
}

func (s *Store) discoveryIDs(ctx context.Context, query string, actorID domain.UserID) ([]domain.UserID, error) {
	rows, err := s.Pool.Query(ctx, query, actorID)
	if err != nil {
		return nil, fmt.Errorf("query discovery IDs: %w", classify(err))
	}
	defer rows.Close()
	ids := make([]domain.UserID, 0)
	for rows.Next() {
		var id domain.UserID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan discovery ID: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read discovery IDs: %w", classify(err))
	}
	return ids, nil
}
