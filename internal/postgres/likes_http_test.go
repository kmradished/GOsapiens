//go:build dbintegration

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/kmradished/GOsapiens/internal/application"
	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/likehttp"
	"github.com/kmradished/GOsapiens/internal/likes"
	"github.com/kmradished/GOsapiens/internal/profileapi"
	"github.com/kmradished/GOsapiens/internal/rankingclient"
	"github.com/kmradished/GOsapiens/internal/webserver"
)

type postgresLikeHTTP struct {
	store      *Store
	app        http.Handler
	profileURL string
}

func newPostgresLikeHTTP(t *testing.T) *postgresLikeHTTP {
	t.Helper()
	store := testStore(t)
	upstream := httptest.NewServer(profileapi.NewServerWithSource(store.ProfileStatus, 3*time.Second, 8192).Handler())
	t.Cleanup(upstream.Close)
	client := upstream.Client()
	client.Timeout = 600 * time.Millisecond
	profiles, err := profileapi.NewClient(upstream.URL, client, 4096)
	if err != nil {
		t.Fatal(err)
	}
	checker := likes.NewService(profiles, nil)
	service := application.NewServiceWithLikeStore(checker.Check, store)
	putLike := likehttp.NewPutLikeHandler(service.LikeContext, webserver.CurrentUser, webserver.ValidID, func(err error) bool { return errors.Is(err, profileapi.ErrDependency) })
	getPair := likehttp.NewGetPairHandlerContext(service.PairMatchedContext, webserver.CurrentUser, webserver.ValidID)
	unusedDiscovery := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected discovery request")
		w.WriteHeader(http.StatusInternalServerError)
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return &postgresLikeHTTP{store: store, profileURL: upstream.URL, app: webserver.NewHandlerWithRoutes(
		webserver.Config{CommandTimeout: 700 * time.Millisecond}, logger, map[string]http.Handler{
			"PUT /v1/me/likes/{targetID}": putLike,
			"GET /v1/me/pairs/{targetID}": getPair,
			"GET /v1/me/discovery":        unusedDiscovery,
		},
	)}
}

func (f *postgresLikeHTTP) request(
	t *testing.T,
	method, actorID, targetID string,
	wantStatus int,
) map[string]any {
	t.Helper()

	path := "/v1/me/pairs/"
	if method == http.MethodPut {
		path = "/v1/me/likes/"
	}
	req := httptest.NewRequest(method, path+targetID, nil)
	req.Header.Set("X-Demo-User", actorID)
	res := httptest.NewRecorder()
	f.app.ServeHTTP(res, req)
	if res.Code != wantStatus {
		t.Fatalf("%s %s: status=%d, want %d; body=%s", method, path+targetID, res.Code, wantStatus, res.Body)
	}
	if res.Header().Get("Content-Type") != "application/json" {
		t.Fatal("response must be JSON")
	}

	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func (f *postgresLikeHTTP) assertCounts(
	t *testing.T,
	actorID, targetID string,
	wantPairs, wantMatches int,
) {
	t.Helper()

	key, err := domain.NewPairKey(domain.UserID(actorID), domain.UserID(targetID))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var pairs, matches, active int
	err = f.store.Pool.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM pairs
			 WHERE left_id = $1 AND right_id = $2),
			(SELECT count(*) FROM matches
			 WHERE left_id = $1 AND right_id = $2),
			(SELECT count(*) FROM matches
			 WHERE left_id = $1 AND right_id = $2 AND active)
	`, key.LeftID, key.RightID).Scan(&pairs, &matches, &active)
	if err != nil {
		t.Fatal(err)
	}
	if pairs != wantPairs || matches != wantMatches || active != wantMatches {
		t.Fatalf("DB rows: pairs=%d, matches=%d, active=%d; want %d, %d, %d",
			pairs, matches, active, wantPairs, wantMatches, wantMatches)
	}
}

func TestLikeHTTPPostgresScenario(t *testing.T) {
	f := newPostgresLikeHTTP(t)

	steps := []struct {
		name        string
		method      string
		actorID     string
		targetID    string
		wantJSON    string
		wantPairs   int
		wantMatches int
	}{
		{
			name: "read unknown target", method: http.MethodGet,
			actorID: "u1", targetID: "unknown",
			wantJSON: `{"target_id":"unknown","matched":false}`,
		},
		{
			name: "read before like", method: http.MethodGet,
			actorID: "u1", targetID: "u2",
			wantJSON: `{"target_id":"u2","matched":false}`,
		},
		{
			name: "right starts", method: http.MethodPut,
			actorID: "u2", targetID: "u1",
			wantJSON:  `{"matched":false,"changed":true,"matched_now":false}`,
			wantPairs: 1,
		},
		{
			name: "repeat first like", method: http.MethodPut,
			actorID: "u2", targetID: "u1",
			wantJSON:  `{"matched":false,"changed":false,"matched_now":false}`,
			wantPairs: 1,
		},
		{
			name: "read one like", method: http.MethodGet,
			actorID: "u1", targetID: "u2",
			wantJSON:  `{"target_id":"u2","matched":false}`,
			wantPairs: 1,
		},
		{
			name: "left responds", method: http.MethodPut,
			actorID: "u1", targetID: "u2",
			wantJSON:  `{"matched":true,"changed":true,"matched_now":true}`,
			wantPairs: 1, wantMatches: 1,
		},
		{
			name: "repeat after match", method: http.MethodPut,
			actorID: "u1", targetID: "u2",
			wantJSON:  `{"matched":true,"changed":false,"matched_now":false}`,
			wantPairs: 1, wantMatches: 1,
		},
		{
			name: "left reads match", method: http.MethodGet,
			actorID: "u1", targetID: "u2",
			wantJSON:  `{"target_id":"u2","matched":true}`,
			wantPairs: 1, wantMatches: 1,
		},
		{
			name: "right reads match", method: http.MethodGet,
			actorID: "u2", targetID: "u1",
			wantJSON:  `{"target_id":"u1","matched":true}`,
			wantPairs: 1, wantMatches: 1,
		},
	}

	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			got := f.request(t, step.method, step.actorID, step.targetID, 200)

			var want map[string]any
			if err := json.Unmarshal([]byte(step.wantJSON), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("response=%v, want %v", got, want)
			}

			f.assertCounts(t, step.actorID, step.targetID, step.wantPairs, step.wantMatches)
		})
	}
}

func TestLikeHTTPPostgresFailures(t *testing.T) {
	f := newPostgresLikeHTTP(t)
	for _, tt := range []struct {
		actor, target, code string
		status, pairs       int
	}{
		{"u1", "u1", "self_like", 409, 0},
		{"u1", "unknown", "profile_not_found", 404, 0},
		{"unknown", "u1", "profile_not_found", 404, 0},
		{"u1", "u3", "inactive_profile", 409, 0},
		{"u3", "u1", "inactive_profile", 409, 0},
		{"u1", "u7", "blocked", 403, 1},
	} {
		t.Run(tt.actor+"/"+tt.target, func(t *testing.T) {
			body := f.request(t, http.MethodPut, tt.actor, tt.target, tt.status)
			message, ok := body["message"].(string)
			if len(body) != 2 || body["code"] != tt.code || !ok || message == "" {
				t.Errorf("unexpected error body: %v", body)
			}
			if tt.actor != tt.target {
				f.assertCounts(t, tt.actor, tt.target, tt.pairs, 0)
			}
		})
	}
}

func assertProfileHTTP(t *testing.T, baseURL, id string, status int, active bool) {
	t.Helper()
	client := &http.Client{Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Get(baseURL + "/profiles/" + id)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != status {
		t.Fatalf("GET profile %s: status %d, want %d", id, response.StatusCode, status)
	}
	if status == http.StatusOK {
		var body map[string]any
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(body, map[string]any{"id": id, "active": active}) {
			t.Fatalf("GET profile %s: body %v", id, body)
		}
	}
}

func TestLikeHTTPUsesRecommendationProfiles(t *testing.T) {
	f := newPostgresLikeHTTP(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	assertProfileHTTP(t, f.profileURL, "u8", 404, false)
	if _, err := f.store.Pool.Exec(ctx, `INSERT INTO profiles (id, name, movies, position) VALUES ('u8', 'u8', ARRAY['Dune'], 8)`); err != nil {
		t.Fatal(err)
	}
	assertProfileHTTP(t, f.profileURL, "u8", 200, true)
	assertProfileHTTP(t, f.profileURL, "u4", 200, true)
	recommend := application.NewRecommendationService(f.store, func(_ context.Context, candidates []rankingclient.Candidate) (rankingclient.Result, error) {
		ids := make([]domain.UserID, len(candidates))
		for i, candidate := range candidates {
			ids[i] = candidate.ID
		}
		return rankingclient.Result{IDs: ids}, nil
	}, 1)
	query := application.DiscoveryQuery{Interest: "Dune", Limit: 20}
	recommendationIDs := func() []domain.UserID {
		t.Helper()
		result, err := recommend.Recommend(ctx, "u1", query)
		if err != nil || result.Partial {
			t.Fatalf("recommendations: %+v, error = %v", result, err)
		}
		ids := make([]domain.UserID, len(result.Cards))
		for i, card := range result.Cards {
			ids[i] = card.CandidateID
		}
		return ids
	}
	ids := recommendationIDs()
	if !slices.Contains(ids, "u8") || !slices.Contains(ids, "u4") {
		t.Fatalf("recommendation IDs = %v, want u8 and u4", ids)
	}
	if body := f.request(t, http.MethodPut, "u1", "u8", 200); body["changed"] != true {
		t.Fatalf("unexpected like response: %v", body)
	}
	f.assertCounts(t, "u1", "u8", 1, 0)

	if _, err := f.store.Pool.Exec(ctx, `UPDATE profiles SET active = false WHERE id = 'u4'`); err != nil {
		t.Fatal(err)
	}
	assertProfileHTTP(t, f.profileURL, "u4", 200, false)
	ids = recommendationIDs()
	if slices.Contains(ids, "u4") || slices.Contains(ids, "u8") {
		t.Fatalf("recommendation IDs after profile update and like = %v", ids)
	}
	if body := f.request(t, http.MethodPut, "u1", "u4", 409); body["code"] != "inactive_profile" {
		t.Fatalf("unexpected like response: %v", body)
	}
	f.assertCounts(t, "u1", "u4", 0, 0)
}
