//go:build dbintegration

package postgres

import (
	"context"
	"testing"
	"time"
)

func TestLinkupScenarioWithPostgresAndHTTP(t *testing.T) {
	fixture := newLinkupLegacyFixture(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	report, err := fixture.scenario.Run(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}

	if report.TargetID != "u6" || report.StaleTargetID != "u5" {
		t.Fatalf("scenario used unexpected candidates: %+v", report)
	}
	if err := report.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := fixture.scenario.VerifySaved(ctx, report); err != nil {
		t.Fatal(err)
	}
	if err := fixture.scenario.VerifySaved(ctx, fixture.report); err != nil {
		t.Fatalf("scenario changed unrelated pairs: %v", err)
	}
}
