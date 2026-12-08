package linkupcheck

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func savedReportFixture() Report {
	return Report{
		ActorID:       "u1",
		TargetID:      "u2",
		StaleTargetID: "u4",
		Pair: PairSnapshot{
			Exists: true, ActorLiked: true, TargetLiked: true,
			TargetBlocked: true, MatchCount: 1,
			PairVersion: "pair-1", MatchVersion: "match-1",
		},
		StalePair: PairSnapshot{
			Exists: true, TargetBlocked: true,
			PairVersion: "pair-2",
		},
	}
}

func savedReportReader(report Report) ReadPairFunc {
	return func(
		ctx context.Context,
		actor, target string,
	) (PairSnapshot, error) {
		if err := ctx.Err(); err != nil {
			return PairSnapshot{}, err
		}
		if actor != report.ActorID {
			return PairSnapshot{}, fmt.Errorf("unexpected actor %q", actor)
		}
		switch target {
		case report.TargetID:
			return report.Pair, nil
		case report.StaleTargetID:
			return report.StalePair, nil
		default:
			return PairSnapshot{}, fmt.Errorf("unexpected target %q", target)
		}
	}
}

func newSavedScenario(
	t *testing.T,
	read ReadPairFunc,
	showBlocked bool,
	onRequest func(*http.Request),
) (*Scenario, *atomic.Int32) {
	t.Helper()
	calls := new(atomic.Int32)

	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if onRequest != nil {
				onRequest(r)
			}
			if r.Method != http.MethodGet {
				t.Errorf("verification sent %s instead of GET", r.Method)
			}

			switch {
			case r.URL.Path == "/healthz":
				writeScenarioJSON(w, map[string]any{"status": "ok"})
			case strings.HasPrefix(r.URL.Path, "/v1/me/pairs/"):
				target := strings.TrimPrefix(r.URL.Path, "/v1/me/pairs/")
				writeScenarioJSON(w, pairFields(target, false))
			case r.URL.Path == recommendationsRoute ||
				r.URL.Path == discoveryRoute:
				items := make([]map[string]any, 0)
				if showBlocked && r.URL.Path == recommendationsRoute {
					items = append(items, map[string]any{
						"candidate_id": "u2",
					})
				}
				writeScenarioJSON(w, map[string]any{
					"items": items, "limit": 20, "offset": 0,
					"fallback": false, "partial": false,
				})
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
				w.WriteHeader(404)
			}
		},
	))
	t.Cleanup(server.Close)

	api, err := NewHTTP(server.URL, server.Client(), nil)
	if err != nil {
		t.Fatal(err)
	}
	scenario, err := NewScenario(api, read, nil)
	if err != nil {
		t.Fatal(err)
	}
	return scenario, calls
}

func TestVerifySavedUsesOnlyReads(t *testing.T) {
	report := savedReportFixture()
	scenario, calls := newSavedScenario(
		t, savedReportReader(report), false, nil,
	)

	if err := scenario.VerifySaved(context.Background(), report); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 7 {
		t.Fatalf("got %d HTTP requests, want 7", got)
	}
}

func TestVerifySavedDetectsChangedDatabase(t *testing.T) {
	report := savedReportFixture()
	changed := report
	changed.Pair.MatchVersion = "different-version"

	scenario, calls := newSavedScenario(
		t, savedReportReader(changed), false, nil,
	)
	err := scenario.VerifySaved(context.Background(), report)
	if err == nil || !strings.Contains(err.Error(), "saved state differs") {
		t.Fatalf("got %v, want changed-state failure", err)
	}
	if calls.Load() != 0 {
		t.Fatal("HTTP requests were sent after detecting changed data")
	}
}

func TestVerifySavedDetectsWritesDuringHTTPReads(t *testing.T) {
	report := savedReportFixture()
	var changed atomic.Bool

	read := func(
		ctx context.Context,
		actor, target string,
	) (PairSnapshot, error) {
		current := report
		if changed.Load() {
			current.Pair.PairVersion = "written-during-read"
		}
		return savedReportReader(current)(ctx, actor, target)
	}

	scenario, _ := newSavedScenario(
		t, read, false,
		func(r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v1/me/pairs/") {
				changed.Store(true)
			}
		},
	)

	err := scenario.VerifySaved(context.Background(), report)
	if err == nil ||
		!strings.Contains(err.Error(), "after HTTP verification") {
		t.Fatalf("got %v, want detection of a write during reading", err)
	}
}

func TestVerifySavedRejectsVisibleBlockedCandidate(t *testing.T) {
	report := savedReportFixture()
	scenario, _ := newSavedScenario(
		t, savedReportReader(report), true, nil,
	)

	err := scenario.VerifySaved(context.Background(), report)
	if err == nil || !strings.Contains(err.Error(), "visible") {
		t.Fatalf("got %v, want blocked-candidate failure", err)
	}
}

func TestReportRejectsInvalidCheckpoint(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Report)
	}{
		{
			"same candidate IDs",
			func(r *Report) { r.StaleTargetID = r.TargetID },
		},
		{
			"multiple matches",
			func(r *Report) { r.Pair.MatchCount = 2 },
		},
		{
			"missing match version",
			func(r *Report) { r.Pair.MatchVersion = "" },
		},
		{
			"reaction saved for stale candidate",
			func(r *Report) { r.StalePair.ActorLiked = true },
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			report := savedReportFixture()
			tc.change(&report)
			if err := report.Validate(); err == nil {
				t.Fatal("invalid checkpoint was accepted")
			}
		})
	}
}

func TestVerifySavedPreservesCancellation(t *testing.T) {
	report := savedReportFixture()
	scenario, calls := newSavedScenario(
		t, savedReportReader(report), false, nil,
	)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := scenario.VerifySaved(ctx, report)
	if !errors.Is(err, context.Canceled) || calls.Load() != 0 {
		t.Fatalf("err=%v, HTTP calls=%d", err, calls.Load())
	}
}
