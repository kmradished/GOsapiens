package linkupcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"

	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/webserver"
)

const (
	recommendationsRoute = "/v1/me/recommendations"
	discoveryRoute       = "/v1/me/discovery"
)

type PairSnapshot struct {
	Exists        bool   `json:"exists"`
	ActorLiked    bool   `json:"actor_liked"`
	TargetLiked   bool   `json:"target_liked"`
	ActorBlocked  bool   `json:"actor_blocked"`
	TargetBlocked bool   `json:"target_blocked"`
	MatchCount    int64  `json:"match_count"`
	ActiveMatches int64  `json:"active_matches"`
	PairVersion   string `json:"pair_version"`
	MatchVersion  string `json:"match_version"`
}

type ReadPairFunc func(
	context.Context,
	string,
	string,
) (PairSnapshot, error)

type Report struct {
	ActorID       string       `json:"actor_id"`
	TargetID      string       `json:"target_id"`
	StaleTargetID string       `json:"stale_target_id"`
	Pair          PairSnapshot `json:"pair"`
	StalePair     PairSnapshot `json:"stale_pair"`
}

type Scenario struct {
	api      *HTTP
	readPair ReadPairFunc
	out      io.Writer
}

type scenarioAction struct {
	name, method, resource, by, to string
	status                         int
	expected                       map[string]any
	want                           PairSnapshot
	noWrite                        bool
	presence                       int
}

func NewScenario(
	api *HTTP,
	readPair ReadPairFunc,
	out io.Writer,
) (*Scenario, error) {
	if api == nil || readPair == nil {
		return nil, fmt.Errorf("scenario requires HTTP and pair-state reader")
	}
	if out == nil {
		out = io.Discard
	}
	return &Scenario{api: api, readPair: readPair, out: out}, nil
}

func (s *Scenario) Run(ctx context.Context, actor string) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	if !webserver.ValidID(domain.UserID(actor)) {
		return Report{}, fmt.Errorf("invalid scenario actor")
	}

	if err := s.checkHealth(ctx); err != nil {
		return Report{}, err
	}

	recommended, err := s.healthyCandidates(ctx, actor, recommendationsRoute)
	if err != nil {
		return Report{}, err
	}
	if len(recommended) < 2 {
		return Report{}, fmt.Errorf("scenario needs at least two recommended candidates")
	}

	discovered, err := s.healthyCandidates(ctx, actor, discoveryRoute)
	if err != nil {
		return Report{}, err
	}

	target, stale := recommended[0], recommended[1]
	for _, id := range []string{target, stale} {
		if !slices.Contains(discovered, id) {
			return Report{}, fmt.Errorf(
				"recommended candidate %q is absent from discovery", id,
			)
		}
	}

	initial, err := s.state(ctx, actor, target)
	if err != nil {
		return Report{}, err
	}
	initialStale, err := s.state(ctx, actor, stale)
	if err != nil {
		return Report{}, err
	}

	for _, state := range []PairSnapshot{initial, initialStale} {
		if !hasNoReactions(state) {
			return Report{}, fmt.Errorf(
				"scenario needs pairs without previous reactions, blocks or matches",
			)
		}
	}

	fmt.Fprintf(s.out, "Selected actor=%q target=%q stale_target=%q\n",
		actor, target, stale)

	one := PairSnapshot{
		Exists:     true,
		ActorLiked: true,
	}
	mutual := PairSnapshot{
		Exists:        true,
		ActorLiked:    true,
		TargetLiked:   true,
		MatchCount:    1,
		ActiveMatches: 1,
	}
	withdrawn := PairSnapshot{
		Exists:      true,
		TargetLiked: true,
		MatchCount:  1,
	}
	blocked := PairSnapshot{
		Exists:        true,
		ActorLiked:    true,
		TargetLiked:   true,
		TargetBlocked: true,
		MatchCount:    1,
	}
	staleBlocked := PairSnapshot{
		Exists:        true,
		TargetBlocked: true,
	}

	actions := []scenarioAction{
		{
			name: "read_initial", method: http.MethodGet, resource: "pairs",
			by: actor, to: target, expected: pairFields(target, false),
			want: initial, noWrite: true,
		},
		{
			name: "first_like", method: http.MethodPut, resource: "likes",
			by: actor, to: target, expected: likeFields(true, false, false),
			want: one, presence: -1,
		},
		{
			name: "repeat_first_like", method: http.MethodPut, resource: "likes",
			by: actor, to: target, expected: likeFields(false, false, false),
			want: one, noWrite: true,
		},
		{
			name: "reciprocal_like", method: http.MethodPut, resource: "likes",
			by: target, to: actor, expected: likeFields(true, true, true),
			want: mutual,
		},
		{
			name: "actor_reads_match", method: http.MethodGet, resource: "pairs",
			by: actor, to: target, expected: pairFields(target, true),
			want: mutual, noWrite: true,
		},
		{
			name: "target_reads_match", method: http.MethodGet, resource: "pairs",
			by: target, to: actor, expected: pairFields(actor, true),
			want: mutual, noWrite: true,
		},
		{
			name: "repeat_after_match", method: http.MethodPut, resource: "likes",
			by: actor, to: target, expected: likeFields(false, true, false),
			want: mutual, noWrite: true,
		},
		{
			name: "unlike", method: http.MethodDelete, resource: "likes",
			by: actor, to: target, expected: changeFields(true),
			want: withdrawn, presence: 1,
		},
		{
			name: "repeat_unlike", method: http.MethodDelete, resource: "likes",
			by: actor, to: target, expected: changeFields(false),
			want: withdrawn, noWrite: true,
		},
		{
			name: "read_after_unlike", method: http.MethodGet, resource: "pairs",
			by: actor, to: target, expected: pairFields(target, false),
			want: withdrawn, noWrite: true,
		},
		{
			name: "reactivate_match", method: http.MethodPut, resource: "likes",
			by: actor, to: target, expected: likeFields(true, true, true),
			want: mutual, presence: -1,
		},
		{
			name: "block_after_match", method: http.MethodPut, resource: "blocks",
			by: target, to: actor, expected: changeFields(true),
			want: blocked, presence: -1,
		},
		{
			name: "repeat_block", method: http.MethodPut, resource: "blocks",
			by: target, to: actor, expected: changeFields(false),
			want: blocked, noWrite: true,
		},
		{
			name: "actor_reads_after_block", method: http.MethodGet, resource: "pairs",
			by: actor, to: target, expected: pairFields(target, false),
			want: blocked, noWrite: true,
		},
		{
			name: "target_reads_after_block", method: http.MethodGet, resource: "pairs",
			by: target, to: actor, expected: pairFields(actor, false),
			want: blocked, noWrite: true,
		},
		{
			name: "blocked_like_forward", method: http.MethodPut, resource: "likes",
			by: actor, to: target, status: 403,
			expected: map[string]any{"code": "blocked"},
			want:     blocked, noWrite: true,
		},
		{
			name: "blocked_like_reverse", method: http.MethodPut, resource: "likes",
			by: target, to: actor, status: 403,
			expected: map[string]any{"code": "blocked"},
			want:     blocked, noWrite: true,
		},
		{
			name: "read_stale_candidate", method: http.MethodGet, resource: "pairs",
			by: actor, to: stale, expected: pairFields(stale, false),
			want: initialStale, noWrite: true,
		},
		{
			name: "stale_candidate_blocks_actor", method: http.MethodPut, resource: "blocks",
			by: stale, to: actor, expected: changeFields(true),
			want: staleBlocked,
		},
		{
			name: "like_stale_recommendation", method: http.MethodPut, resource: "likes",
			by: actor, to: stale, status: 403,
			expected: map[string]any{"code": "blocked"},
			want:     staleBlocked, noWrite: true, presence: -1,
		},
		{
			name: "read_after_stale_like", method: http.MethodGet, resource: "pairs",
			by: actor, to: stale, expected: pairFields(stale, false),
			want: staleBlocked, noWrite: true,
		},
	}

	for _, action := range actions {
		fmt.Fprintf(s.out, "STEP %s\n", action.name)
		if err := s.execute(ctx, actor, action); err != nil {
			return Report{}, fmt.Errorf("%s: %w", action.name, err)
		}
	}

	final, err := s.state(ctx, actor, target)
	if err != nil {
		return Report{}, err
	}
	finalStale, err := s.state(ctx, actor, stale)
	if err != nil {
		return Report{}, err
	}

	return Report{
		ActorID:       actor,
		TargetID:      target,
		StaleTargetID: stale,
		Pair:          final,
		StalePair:     finalStale,
	}, nil
}

func (s *Scenario) execute(
	ctx context.Context,
	actor string,
	action scenarioAction,
) error {
	partner := action.to
	if action.by != actor {
		partner = action.by
	}

	before, err := s.state(ctx, actor, partner)
	if err != nil {
		return err
	}

	status := action.status
	if status == 0 {
		status = http.StatusOK
	}

	path := "/v1/me/" + action.resource + "/" + url.PathEscape(action.to)
	response, err := s.request(ctx, action.method, path, action.by, status)
	if err != nil {
		return err
	}
	if err := expectFields(response, action.expected); err != nil {
		return err
	}

	after, err := s.state(ctx, actor, partner)
	if err != nil {
		return err
	}
	if businessState(after) != businessState(action.want) {
		return fmt.Errorf("database state %+v, want %+v", after, action.want)
	}
	if action.noWrite && before != after {
		return fmt.Errorf(
			"request changed data: before=%+v after=%+v", before, after,
		)
	}

	if action.presence != 0 {
		for _, route := range []string{recommendationsRoute, discoveryRoute} {
			ids, err := s.healthyCandidates(ctx, actor, route)
			if err != nil {
				return err
			}
			wantPresent := action.presence > 0
			if slices.Contains(ids, partner) != wantPresent {
				return fmt.Errorf(
					"%s: candidate %q presence must be %t",
					route, partner, wantPresent,
				)
			}
		}

		afterListing, err := s.state(ctx, actor, partner)
		if err != nil {
			return err
		}
		if afterListing != after {
			return fmt.Errorf("candidate listing changed pair data")
		}
	}

	return nil
}

func (s *Scenario) request(
	ctx context.Context,
	method, path, actor string,
	status int,
) (Response, error) {
	response, err := s.api.Request(ctx, method, path, actor, nil, status)
	if err != nil {
		return response, err
	}
	if response.RequestID == "" {
		return response, fmt.Errorf(
			"%s %s: missing X-Request-ID", method, path,
		)
	}
	return response, nil
}

func (s *Scenario) state(
	ctx context.Context,
	actor, target string,
) (PairSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return PairSnapshot{}, err
	}

	state, err := s.readPair(ctx, actor, target)
	if err != nil {
		return PairSnapshot{}, fmt.Errorf(
			"read pair %q/%q: %w", actor, target, err,
		)
	}
	return state, nil
}

func (s *Scenario) healthyCandidates(
	ctx context.Context,
	actor, route string,
) ([]string, error) {
	const limit = 20

	ids := make([]string, 0)
	seen := make(map[string]bool)

	for offset := 0; offset <= 100; offset += limit {
		path := fmt.Sprintf("%s?limit=%d&offset=%d", route, limit, offset)
		response, err := s.request(ctx, http.MethodGet, path, actor, 200)
		if err != nil {
			return nil, err
		}

		gotLimit, err := Field[int](response, "limit")
		if err != nil {
			return nil, err
		}
		gotOffset, err := Field[int](response, "offset")
		if err != nil {
			return nil, err
		}
		if gotLimit != limit || gotOffset != offset {
			return nil, fmt.Errorf(
				"%s: incorrect pagination metadata", route,
			)
		}

		if route == recommendationsRoute {
			for _, name := range []string{"fallback", "partial"} {
				value, err := Field[bool](response, name)
				if err != nil {
					return nil, err
				}
				if value {
					return nil, fmt.Errorf(
						"%s=true during normal scenario", name,
					)
				}
			}
		}

		items, err := Field[[]map[string]json.RawMessage](response, "items")
		if err != nil {
			return nil, err
		}
		if len(items) > limit {
			return nil, fmt.Errorf(
				"%s: page exceeds requested limit", route,
			)
		}

		for _, item := range items {
			for _, name := range []string{"name", "bio", "photo_url"} {
				if _, exists := item[name]; exists {
					return nil, fmt.Errorf(
						"%s: personal field %q in anonymous card",
						route, name,
					)
				}
			}

			id, err := Field[string](Response{Body: item}, "candidate_id")
			if err != nil {
				return nil, err
			}
			if !webserver.ValidID(domain.UserID(id)) ||
				id == actor || seen[id] {
				return nil, fmt.Errorf(
					"%s: invalid or duplicate candidate %q", route, id,
				)
			}

			seen[id] = true
			ids = append(ids, id)
		}

		if len(items) < limit {
			return ids, nil
		}
	}

	return nil, fmt.Errorf("%s: listing exceeds scenario limit", route)
}

func expectFields(response Response, expected map[string]any) error {
	for name, want := range expected {
		got, err := Field[any](response, name)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("field %q=%v, want %v", name, got, want)
		}
	}
	return nil
}

func businessState(state PairSnapshot) PairSnapshot {
	state.PairVersion = ""
	state.MatchVersion = ""
	return state
}

func likeFields(changed, matched, matchedNow bool) map[string]any {
	return map[string]any{
		"changed":     changed,
		"matched":     matched,
		"matched_now": matchedNow,
	}
}

func changeFields(changed bool) map[string]any {
	return map[string]any{
		"changed": changed,
		"matched": false,
	}
}

func pairFields(target string, matched bool) map[string]any {
	return map[string]any{
		"target_id": target,
		"matched":   matched,
	}
}

func (s *Scenario) checkHealth(ctx context.Context) error {
	response, err := s.request(
		ctx, http.MethodGet, "/healthz", "", http.StatusOK,
	)
	if err != nil {
		return err
	}
	return expectFields(response, map[string]any{"status": "ok"})
}

func hasNoReactions(state PairSnapshot) bool {
	return !state.ActorLiked && !state.TargetLiked &&
		!state.ActorBlocked && !state.TargetBlocked &&
		state.MatchCount == 0 && state.ActiveMatches == 0
}
