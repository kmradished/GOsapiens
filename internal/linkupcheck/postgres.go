package linkupcheck

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kmradished/GOsapiens/internal/domain"
)

func NewPairReader(pool *pgxpool.Pool) (ReadPairFunc, error) {
	if pool == nil {
		return nil, fmt.Errorf("pair reader requires a database pool")
	}

	return func(
		ctx context.Context,
		actorID, targetID string,
	) (PairSnapshot, error) {
		if err := ctx.Err(); err != nil {
			return PairSnapshot{}, err
		}

		key, err := domain.NewPairKey(
			domain.UserID(actorID),
			domain.UserID(targetID),
		)
		if err != nil {
			return PairSnapshot{}, err
		}

		var state PairSnapshot
		var leftLiked, rightLiked, leftBlocked, rightBlocked bool

		err = pool.QueryRow(ctx, `
			SELECT
				p.left_liked,
				p.right_liked,
				p.left_blocked,
				p.right_blocked,
				p.xmin::text,
				(
					SELECT count(*) FROM matches m
					WHERE m.left_id = $1 AND m.right_id = $2
				),
				(
					SELECT count(*) FROM matches m
					WHERE m.left_id = $1 AND m.right_id = $2
						AND m.active
				),
				COALESCE((
					SELECT m.xmin::text FROM matches m
					WHERE m.left_id = $1 AND m.right_id = $2
				), '')
			FROM pairs p
			WHERE p.left_id = $1 AND p.right_id = $2`,
			key.LeftID, key.RightID,
		).Scan(
			&leftLiked,
			&rightLiked,
			&leftBlocked,
			&rightBlocked,
			&state.PairVersion,
			&state.MatchCount,
			&state.ActiveMatches,
			&state.MatchVersion,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return PairSnapshot{}, nil
		}
		if err != nil {
			return PairSnapshot{}, fmt.Errorf("read pair snapshot: %w", err)
		}

		state.Exists = true
		if domain.UserID(actorID) == key.LeftID {
			state.ActorLiked = leftLiked
			state.TargetLiked = rightLiked
			state.ActorBlocked = leftBlocked
			state.TargetBlocked = rightBlocked
		} else {
			state.ActorLiked = rightLiked
			state.TargetLiked = leftLiked
			state.ActorBlocked = rightBlocked
			state.TargetBlocked = leftBlocked
		}

		return state, nil
	}, nil
}
