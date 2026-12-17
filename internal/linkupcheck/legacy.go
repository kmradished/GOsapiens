package linkupcheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"
)

func (s *Scenario) CheckLegacy(
	ctx context.Context,
	profiles *HTTP,
	report Report,
) (err error) {
	if profiles == nil {
		return fmt.Errorf("legacy checks require Profile API")
	}
	if err := report.Validate(); err != nil {
		return err
	}
	if err := setProfileMode(ctx, profiles, "ok"); err != nil {
		return err
	}

	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if restoreErr := setProfileMode(cleanup, profiles, "ok"); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("restore Profile API: %w", restoreErr))
		}
	}()

	actor, target := report.ActorID, report.TargetID

	if _, err := s.legacyOwnProfile(ctx, actor); err != nil {
		return err
	}
	beforeProfile, err := s.legacyOwnProfile(ctx, target)
	if err != nil {
		return err
	}
	version, err := Field[int64](beforeProfile, "version")
	if err != nil {
		return err
	}
	if _, err := s.legacyOwnProfile(ctx, "u3"); err != nil {
		return err
	}

	foreignEdit, err := json.Marshal(map[string]any{
		"name": "Forbidden edit", "bio": "", "version": version,
	})
	if err != nil {
		return err
	}

	pairPath := "/v1/me/pairs/" + url.PathEscape(target)
	likePath := "/v1/me/likes/" + url.PathEscape(target)
	profilePath := "/v1/profiles/" + url.PathEscape(target)
	const missing = "linkup-missing-profile"

	checks := []struct {
		name, method, path, by, watch, code string
		body                                []byte
		status                              int
	}{
		{
			name: "missing_demo_user", method: http.MethodGet,
			path: pairPath, status: 400, code: "invalid_demo_user",
		},
		{
			name: "invalid_demo_user", method: http.MethodGet,
			path: pairPath, by: "bad/user",
			status: 400, code: "invalid_demo_user",
		},
		{
			name: "invalid_target", method: http.MethodGet,
			path: "/v1/me/pairs/%20", by: actor,
			status: 400, code: "invalid_id",
		},
		{
			name: "self_like", method: http.MethodPut,
			path: "/v1/me/likes/" + url.PathEscape(actor), by: actor,
			status: 409, code: "self_like",
		},
		{
			name: "invalid_query", method: http.MethodGet,
			path: pairPath + "?unexpected=1", by: actor,
			status: 400, code: "invalid_query",
		},
		{
			name: "invalid_body", method: http.MethodPut,
			path: likePath, by: actor, body: []byte(`{}`),
			status: 400, code: "invalid_body",
		},
		{
			name: "foreign_profile_read", method: http.MethodGet,
			path: profilePath, by: actor,
			status: 403, code: "forbidden",
		},
		{
			name: "foreign_profile_edit", method: http.MethodPut,
			path: profilePath, by: actor, body: foreignEdit,
			status: 403, code: "forbidden",
		},
		{
			name: "missing_profile", method: http.MethodGet,
			path: "/v1/profiles/" + missing, by: actor, watch: missing,
			status: 404, code: "profile_not_found",
		},
		{
			name: "missing_profile_like", method: http.MethodPut,
			path: "/v1/me/likes/" + missing, by: actor, watch: missing,
			status: 404, code: "profile_not_found",
		},
		{
			name: "inactive_profile", method: http.MethodPut,
			path: "/v1/me/likes/u3", by: actor, watch: "u3",
			status: 409, code: "inactive_profile",
		},
	}

	for _, check := range checks {
		fmt.Fprintf(s.out, "STEP %s\n", check.name)
		watch := check.watch
		if watch == "" {
			watch = target
		}
		if err := s.legacyReject(
			ctx, check.method, check.path, check.by, check.body,
			check.status, check.code, actor, watch,
		); err != nil {
			return fmt.Errorf("%s: %w", check.name, err)
		}
	}

	afterProfile, err := s.legacyOwnProfile(ctx, target)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(beforeProfile.Body, afterProfile.Body) {
		return fmt.Errorf("rejected profile requests changed the profile")
	}

	ids, err := s.healthyCandidates(ctx, actor, recommendationsRoute)
	if err != nil {
		return err
	}
	var fresh string
	var initial PairSnapshot
	for _, id := range ids {
		state, err := s.state(ctx, actor, id)
		if err != nil {
			return err
		}
		if !state.ActorLiked && !state.TargetLiked &&
			!state.ActorBlocked && !state.TargetBlocked &&
			state.MatchCount == 0 && state.ActiveMatches == 0 {
			fresh, initial = id, state
			break
		}
	}
	if fresh == "" {
		return fmt.Errorf("Profile API checks need another candidate without previous reactions")
	}

	for _, mode := range []struct {
		name, code string
		status     int
	}{
		{"missing", "profile_not_found", 404},
		{"error", "dependency_unavailable", 502},
		{"slow", "dependency_timeout", 504},
		{"large", "dependency_unavailable", 502},
	} {
		fmt.Fprintf(s.out, "STEP profile_mode_%s\n", mode.name)
		if err := setProfileMode(ctx, profiles, mode.name); err != nil {
			return err
		}
		if err := s.legacyReject(
			ctx, http.MethodPut,
			"/v1/me/likes/"+url.PathEscape(fresh),
			actor, nil, mode.status, mode.code, actor, fresh,
		); err != nil {
			return fmt.Errorf("Profile API mode %s: %w", mode.name, err)
		}

		if err := s.execute(ctx, actor, scenarioAction{
			method: http.MethodGet, resource: "pairs",
			by: actor, to: fresh, expected: pairFields(fresh, false),
			want: initial, noWrite: true,
		}); err != nil {
			return err
		}

		discovered, err := s.healthyCandidates(ctx, actor, discoveryRoute)
		if err != nil {
			return err
		}
		if !slices.Contains(discovered, fresh) {
			return fmt.Errorf("Profile API failure removed an unchanged candidate")
		}
		if err := s.expectSnapshot(ctx, actor, fresh, initial); err != nil {
			return err
		}
	}

	if err := setProfileMode(ctx, profiles, "ok"); err != nil {
		return err
	}

	fmt.Fprintln(s.out, "STEP profile_api_recovery")
	if err := s.execute(ctx, actor, scenarioAction{
		method: http.MethodPut, resource: "likes",
		by: actor, to: fresh, expected: likeFields(true, false, false),
		want:     PairSnapshot{Exists: true, ActorLiked: true},
		presence: -1,
	}); err != nil {
		return err
	}

	return s.execute(ctx, actor, scenarioAction{
		method: http.MethodDelete, resource: "likes",
		by: actor, to: fresh, expected: changeFields(true),
		want:     PairSnapshot{Exists: true},
		presence: 1,
	})
}

func (s *Scenario) legacyReject(
	ctx context.Context,
	method, path, by string,
	body []byte,
	status int,
	code, observer, target string,
) error {
	before, err := s.state(ctx, observer, target)
	if err != nil {
		return err
	}

	response, err := s.api.Request(ctx, method, path, by, body, status)
	if err != nil {
		return err
	}
	if response.RequestID == "" {
		return fmt.Errorf("error response has no X-Request-ID")
	}
	if err := expectFields(response, map[string]any{"code": code}); err != nil {
		return err
	}
	message, err := Field[string](response, "message")
	if err != nil {
		return err
	}
	if strings.TrimSpace(message) == "" {
		return fmt.Errorf("error response has an empty message")
	}

	after, err := s.state(ctx, observer, target)
	if err != nil {
		return err
	}
	if before != after {
		return fmt.Errorf("rejected request changed pair data")
	}
	return nil
}

func (s *Scenario) legacyOwnProfile(
	ctx context.Context,
	id string,
) (Response, error) {
	response, err := s.request(
		ctx, http.MethodGet,
		"/v1/profiles/"+url.PathEscape(id), id, 200,
	)
	if err != nil {
		return response, err
	}
	if err := expectFields(response, map[string]any{"id": id}); err != nil {
		return response, err
	}
	for _, name := range []string{"name", "bio"} {
		if _, err := Field[string](response, name); err != nil {
			return response, err
		}
	}
	version, err := Field[int64](response, "version")
	if err != nil {
		return response, err
	}
	if version <= 0 {
		return response, fmt.Errorf("profile version must be positive")
	}
	return response, nil
}

func setProfileMode(ctx context.Context, profiles *HTTP, mode string) error {
	_, err := profiles.Request(
		ctx, http.MethodPut,
		"/_mode/"+url.PathEscape(mode), "", nil, http.StatusNoContent,
	)
	return err
}
