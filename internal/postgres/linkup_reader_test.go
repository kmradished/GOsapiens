//go:build dbintegration

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/linkupcheck"
)

func TestLinkupReaderStates(t *testing.T) {
	store := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cfg := store.Pool.Config()
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"

	readonly, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(readonly.Close)

	var mode string
	if err := readonly.QueryRow(ctx,
		"SHOW default_transaction_read_only",
	).Scan(&mode); err != nil || mode != "on" {
		t.Fatalf("read-only mode=%q, err=%v", mode, err)
	}

	read, err := linkupcheck.NewPairReader(readonly)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, actor, target string
		want                linkupcheck.PairSnapshot
	}{
		{
			name: "missing pair", actor: "u1", target: "u2",
		},
		{
			name: "unknown profile", actor: "u1", target: "unknown",
		},
		{
			name: "left reaction", actor: "u2", target: "u5",
			want: linkupcheck.PairSnapshot{
				Exists: true, ActorLiked: true,
			},
		},
		{
			name: "reverse reaction", actor: "u5", target: "u2",
			want: linkupcheck.PairSnapshot{
				Exists: true, TargetLiked: true,
			},
		},
		{
			name: "active match", actor: "u4", target: "u6",
			want: linkupcheck.PairSnapshot{
				Exists: true, ActorLiked: true, TargetLiked: true,
				MatchCount: 1, ActiveMatches: 1,
			},
		},
		{
			name: "reverse active match", actor: "u6", target: "u4",
			want: linkupcheck.PairSnapshot{
				Exists: true, ActorLiked: true, TargetLiked: true,
				MatchCount: 1, ActiveMatches: 1,
			},
		},
		{
			name: "target block", actor: "u1", target: "u7",
			want: linkupcheck.PairSnapshot{
				Exists: true, TargetBlocked: true,
			},
		},
		{
			name: "actor block", actor: "u7", target: "u1",
			want: linkupcheck.PairSnapshot{
				Exists: true, ActorBlocked: true,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := read(ctx, tc.actor, tc.target)
			if err != nil {
				t.Fatal(err)
			}

			if got.Exists && got.PairVersion == "" {
				t.Fatal("existing pair has no row version")
			}
			if got.MatchCount > 0 && got.MatchVersion == "" {
				t.Fatal("existing match has no row version")
			}

			again, err := read(ctx, tc.actor, tc.target)
			if err != nil || again != got {
				t.Fatalf("repeated read=%+v, err=%v; before=%+v",
					again, err, got)
			}

			got.PairVersion = ""
			got.MatchVersion = ""
			if got != tc.want {
				t.Fatalf("snapshot=%+v, want %+v", got, tc.want)
			}
		})
	}

	var count int
	err = store.Pool.QueryRow(ctx, `
		SELECT count(*) FROM pairs
		WHERE left_id = 'u1' AND right_id = 'u2'
	`).Scan(&count)
	if err != nil || count != 0 {
		t.Fatalf("reading created a pair: count=%d, err=%v", count, err)
	}
}

func TestLinkupReaderTracksCommands(t *testing.T) {
	store := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	read, err := linkupcheck.NewPairReader(store.Pool)
	if err != nil {
		t.Fatal(err)
	}

	like := func(actor, target domain.UserID) func() error {
		return func() error {
			_, err := store.Like(ctx, actor, target)
			return err
		}
	}

	tests := []struct {
		name    string
		command func() error
		want    linkupcheck.PairSnapshot
		noWrite bool
	}{
		{
			name: "right starts", command: like("u2", "u1"),
			want: linkupcheck.PairSnapshot{
				Exists: true, TargetLiked: true,
			},
		},
		{
			name: "left responds", command: like("u1", "u2"),
			want: linkupcheck.PairSnapshot{
				Exists: true, ActorLiked: true, TargetLiked: true,
				MatchCount: 1, ActiveMatches: 1,
			},
		},
		{
			name: "repeat", command: like("u1", "u2"), noWrite: true,
			want: linkupcheck.PairSnapshot{
				Exists: true, ActorLiked: true, TargetLiked: true,
				MatchCount: 1, ActiveMatches: 1,
			},
		},
		{
			name: "unlike",
			command: func() error {
				_, err := store.Unlike(ctx, "u1", "u2")
				return err
			},
			want: linkupcheck.PairSnapshot{
				Exists: true, TargetLiked: true, MatchCount: 1,
			},
		},
		{
			name: "reactivation", command: like("u1", "u2"),
			want: linkupcheck.PairSnapshot{
				Exists: true, ActorLiked: true, TargetLiked: true,
				MatchCount: 1, ActiveMatches: 1,
			},
		},
		{
			name: "target blocks",
			command: func() error {
				_, err := store.Block(ctx, "u2", "u1")
				return err
			},
			want: linkupcheck.PairSnapshot{
				Exists: true, ActorLiked: true, TargetLiked: true,
				TargetBlocked: true, MatchCount: 1,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before, err := read(ctx, "u1", "u2")
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.command(); err != nil {
				t.Fatal(err)
			}

			after, err := read(ctx, "u1", "u2")
			if err != nil {
				t.Fatal(err)
			}
			if tc.noWrite && after != before {
				t.Fatalf("repeat changed row versions: before=%+v after=%+v",
					before, after)
			}

			if after.PairVersion == "" {
				t.Fatal("pair version is empty")
			}
			if after.MatchCount > 0 && after.MatchVersion == "" {
				t.Fatal("match version is empty")
			}

			after.PairVersion = ""
			after.MatchVersion = ""
			if after != tc.want {
				t.Fatalf("snapshot=%+v, want %+v", after, tc.want)
			}
		})
	}
}

func TestLinkupReaderRejectsInvalidPairAndCancellation(t *testing.T) {
	store := testStore(t)
	read, err := linkupcheck.NewPairReader(store.Pool)
	if err != nil {
		t.Fatal(err)
	}

	for _, ids := range [][2]string{
		{"", "u1"},
		{"u1", ""},
		{"u1", "u1"},
	} {
		state, err := read(context.Background(), ids[0], ids[1])
		if !errors.Is(err, domain.ErrInvalidPair) ||
			state != (linkupcheck.PairSnapshot{}) {
			t.Fatalf("state=%+v, err=%v", state, err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	state, err := read(ctx, "u1", "u2")
	if !errors.Is(err, context.Canceled) ||
		state != (linkupcheck.PairSnapshot{}) {
		t.Fatalf("state=%+v, err=%v", state, err)
	}
}
