package postgres

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Одного Ping недостаточно: нужна схема, используемая бизнес-маршрутами.
func CheckReady(ctx context.Context, pool *pgxpool.Pool) error {
	rows, err := pool.Query(ctx, `
		SELECT p.id, p.name, p.bio, p.photo_url, p.version, p.active,
		       p.movies, p.music, p.books, p.position,
		       pair.left_liked, pair.right_liked, pair.left_blocked, pair.right_blocked,
		       m.active
		FROM profiles p
		LEFT JOIN pairs pair ON pair.left_id = p.id
		LEFT JOIN matches m ON m.left_id = pair.left_id AND m.right_id = pair.right_id
		LIMIT 0`)
	if err != nil {
		return fmt.Errorf("check database schema: %w", classify(err))
	}
	defer rows.Close()
	for rows.Next() {
	}
	return classify(rows.Err())
}
