//go:build dbintegration

package postgres

import (
	"context"
	"errors"
	"github.com/kmradished/GOsapiens/internal/domain"
	"testing"
	"time"
)

func TestReadinessRequiresSchemaAndRecoversAfterMigration(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := CheckReady(ctx, s.Pool); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, "ALTER TABLE profiles RENAME TO profiles_before_migration"); err != nil {
		t.Fatal(err)
	}
	if err := s.Pool.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if err := CheckReady(ctx, s.Pool); !errors.Is(err, domain.ErrDatabaseUnavailable) {
		t.Fatalf("Ping succeeded without schema, readiness=%v", err)
	}
	if _, err := s.Pool.Exec(ctx, "ALTER TABLE profiles_before_migration RENAME TO profiles"); err != nil {
		t.Fatal(err)
	}
	if err := CheckReady(ctx, s.Pool); err != nil {
		t.Fatal(err)
	}
	p, err := s.ReadProfile(ctx, "u1", "u1")
	if err != nil || p.ID != "u1" || p.Version != 1 {
		t.Fatalf("profile=%+v err=%v", p, err)
	}
}
