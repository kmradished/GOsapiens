package postgres

import (
	"context"
	"fmt"

	"github.com/kmradished/GOsapiens/internal/domain"
)

func (s *Store) RecommendationWindow(ctx context.Context, actorID domain.UserID, limit int) (domain.Interests, []domain.UserID, error) {
	// Eligibility and catalog order use one statement snapshot. Position 0 is
	// reserved for the actor row by the existing positive-position constraint.
	rows, err := s.Pool.Query(ctx, `
		WITH actor AS (
			SELECT id, movies, music, books FROM profiles WHERE id = $1
		), catalog_window AS (
			SELECT id, position, active FROM profiles
			WHERE id <> $1
			ORDER BY position, id
			LIMIT $2
		), eligible AS (
			SELECT p.id, p.position
			FROM catalog_window p CROSS JOIN actor a
			WHERE p.active
			  AND NOT EXISTS (
			    SELECT 1 FROM pairs x
			    WHERE x.left_id = LEAST(a.id, p.id) AND x.right_id = GREATEST(a.id, p.id)
			      AND (x.left_blocked OR x.right_blocked
			           OR (x.left_id = a.id AND x.left_liked)
			           OR (x.right_id = a.id AND x.right_liked))
			  )
		)
		SELECT id, 0 AS position, movies, music, books FROM actor
		UNION ALL
		SELECT id, position, NULL::text[], NULL::text[], NULL::text[] FROM eligible
		ORDER BY position`, actorID, limit)
	if err != nil {
		return domain.Interests{}, nil, classify(err)
	}
	defer rows.Close()
	var actor domain.Interests
	ids := make([]domain.UserID, 0, limit)
	found := false
	for rows.Next() {
		var id domain.UserID
		var position int
		var values domain.Interests
		if err := rows.Scan(&id, &position, &values.Movies, &values.Music, &values.Books); err != nil {
			return domain.Interests{}, nil, fmt.Errorf("scan recommendation window: %w", classify(err))
		}
		if position == 0 {
			actor, found = values, true
		} else {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return domain.Interests{}, nil, classify(err)
	}
	if !found {
		return domain.Interests{}, nil, domain.ErrProfileNotFound
	}
	return actor, ids, nil
}

func (s *Store) RecommendationInterests(ctx context.Context, ids []domain.UserID) (map[domain.UserID]domain.Interests, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, movies, music, books
		FROM profiles WHERE id = ANY($1::text[])`, ids)
	if err != nil {
		return nil, classify(err)
	}
	defer rows.Close()
	features := make(map[domain.UserID]domain.Interests, len(ids))
	for rows.Next() {
		var id domain.UserID
		var values domain.Interests
		if err := rows.Scan(&id, &values.Movies, &values.Music, &values.Books); err != nil {
			return nil, fmt.Errorf("scan recommendation interests: %w", classify(err))
		}
		features[id] = values
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}
	return features, nil
}
