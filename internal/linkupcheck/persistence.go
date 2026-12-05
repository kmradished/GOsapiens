package linkupcheck

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/webserver"
)

func (r Report) Validate() error {
	for _, id := range []string{r.ActorID, r.TargetID, r.StaleTargetID} {
		if !webserver.ValidID(domain.UserID(id)) {
			return fmt.Errorf("report contains an invalid user ID")
		}
	}
	if r.ActorID == r.TargetID ||
		r.ActorID == r.StaleTargetID ||
		r.TargetID == r.StaleTargetID {
		return fmt.Errorf("report user IDs must be distinct")
	}

	wantPair := PairSnapshot{
		Exists: true, ActorLiked: true, TargetLiked: true,
		TargetBlocked: true, MatchCount: 1,
	}
	wantStale := PairSnapshot{
		Exists: true, TargetBlocked: true,
	}
	if businessState(r.Pair) != wantPair ||
		businessState(r.StalePair) != wantStale {
		return fmt.Errorf("report does not contain completed scenario states")
	}
	if r.Pair.PairVersion == "" ||
		r.Pair.MatchVersion == "" ||
		r.StalePair.PairVersion == "" ||
		r.StalePair.MatchVersion != "" {
		return fmt.Errorf("report contains invalid row versions")
	}

	return nil
}

func (s *Scenario) VerifySaved(ctx context.Context, report Report) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := report.Validate(); err != nil {
		return err
	}

	states := []struct {
		target string
		want   PairSnapshot
	}{
		{report.TargetID, report.Pair},
		{report.StaleTargetID, report.StalePair},
	}

	for _, entry := range states {
		if err := s.expectSnapshot(
			ctx, report.ActorID, entry.target, entry.want,
		); err != nil {
			return fmt.Errorf("before HTTP verification: %w", err)
		}
	}

	health, err := s.request(ctx, http.MethodGet, "/healthz", "", 200)
	if err != nil {
		return err
	}
	if err := expectFields(health, map[string]any{"status": "ok"}); err != nil {
		return err
	}

	for _, entry := range states {
		for _, pair := range [][2]string{
			{report.ActorID, entry.target},
			{entry.target, report.ActorID},
		} {
			path := "/v1/me/pairs/" + url.PathEscape(pair[1])
			response, err := s.request(
				ctx, http.MethodGet, path, pair[0], 200,
			)
			if err != nil {
				return err
			}
			if err := expectFields(
				response, pairFields(pair[1], false),
			); err != nil {
				return err
			}
		}
	}

	for _, route := range []string{recommendationsRoute, discoveryRoute} {
		ids, err := s.healthyCandidates(ctx, report.ActorID, route)
		if err != nil {
			return err
		}
		for _, entry := range states {
			if slices.Contains(ids, entry.target) {
				return fmt.Errorf(
					"blocked candidate %q is visible in %s",
					entry.target, route,
				)
			}
		}
	}

	for _, entry := range states {
		if err := s.expectSnapshot(
			ctx, report.ActorID, entry.target, entry.want,
		); err != nil {
			return fmt.Errorf("after HTTP verification: %w", err)
		}
	}

	fmt.Fprintln(s.out, "Saved LinkUp result verified")
	return nil
}

func (s *Scenario) expectSnapshot(
	ctx context.Context,
	actor, target string,
	want PairSnapshot,
) error {
	got, err := s.state(ctx, actor, target)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf(
			"saved state differs for %q/%q: got %+v, want %+v",
			actor, target, got, want,
		)
	}
	return nil
}
