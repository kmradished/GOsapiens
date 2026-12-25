package discoveryhttp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kmradished/GOsapiens/internal/application"
	"github.com/kmradished/GOsapiens/internal/discovery/interests"
	"github.com/kmradished/GOsapiens/internal/discoveryhttp"
	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/rankingclient"
	"github.com/kmradished/GOsapiens/internal/webserver"
)

func TestRecommendationsHTTP(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	const path = "/v1/me/recommendations"
	for _, tc := range []struct {
		name, actor, query, body, code string
		sourceErr                      error
		status                         int
	}{
		{name: "valid", actor: "u1", query: "?interest=Dune&limit=3&offset=2", status: 200},
		{name: "identity", status: 400, code: "invalid_demo_user"},
		{name: "bad limit", actor: "u1", query: "?limit=51", status: 400, code: "invalid_query"},
		{name: "repeated query", actor: "u1", query: "?limit=2&limit=3", status: 400, code: "invalid_query"},
		{name: "negative offset", actor: "u1", query: "?offset=-1", status: 400, code: "invalid_query"},
		{name: "body", actor: "u1", body: "{}", status: 400, code: "invalid_body"},
		{name: "missing profile", actor: "u1", sourceErr: domain.ErrProfileNotFound, status: 404, code: "profile_not_found"},
		{name: "unavailable", actor: "u1", sourceErr: domain.ErrDatabaseUnavailable, status: 503, code: "database_unavailable"},
		{name: "deadline", actor: "u1", sourceErr: context.DeadlineExceeded, status: 504, code: "request_timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			get := discoveryhttp.NewGetRecommendationsHandler(func(ctx context.Context, id domain.UserID, q application.DiscoveryQuery) (application.RecommendationResult, error) {
				called = true
				if id != "u1" {
					t.Fatalf("actor=%s", id)
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("missing shared budget")
				}
				if tc.status == 200 && q != (application.DiscoveryQuery{Interest: "Dune", Limit: 3, Offset: 2}) {
					t.Fatalf("query=%+v", q)
				}
				return application.RecommendationResult{
					Cards: []interests.AnonymousCard{{
						CandidateID: "u2", CommonMovies: []string{"Dune"}, CommonMusic: []string{}, CommonBooks: []string{},
					}},
					Partial: true, Fallback: true,
					PartialCause: errors.New("internal feature cause"), FallbackCause: errors.New("internal RPC cause"),
				}, tc.sourceErr
			}, webserver.CurrentUser, logger)
			handler := webserver.NewHandlerWithRoutes(webserver.Config{CommandTimeout: time.Second}, logger,
				map[string]http.Handler{"GET " + path: get})
			request := httptest.NewRequest(http.MethodGet, path+tc.query, strings.NewReader(tc.body))
			if tc.actor != "" {
				request.Header.Set("X-Demo-User", tc.actor)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != tc.status || recorder.Header().Get("X-Request-ID") == "" || called != (tc.status != 400) {
				t.Fatalf("status=%d called=%t body=%s", recorder.Code, called, recorder.Body)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if tc.code != "" {
				if string(body["code"]) != `"`+tc.code+`"` || len(body) != 2 {
					t.Fatalf("unexpected error DTO: %s", recorder.Body)
				}
				return
			}
			if len(body) != 5 || string(body["partial"]) != "true" || string(body["fallback"]) != "true" ||
				string(body["limit"]) != "3" || string(body["offset"]) != "2" ||
				string(body["items"]) != `[{"candidate_id":"u2","common_movies":["Dune"],"common_music":[],"common_books":[]}]` {
				t.Fatalf("unexpected recommendation DTO: %s", recorder.Body)
			}
		})
	}
}

func TestRecommendationsHTTPDatabaseFailsAfterWindow(t *testing.T) {
	for _, workers := range []int{1, 2} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			const path = "/v1/me/recommendations"
			source := recommendationBatchOutage{firstRead: make(chan struct{})}
			var ranked bool
			service := application.NewRecommendationService(source, func(_ context.Context, candidates []rankingclient.Candidate) (rankingclient.Result, error) {
				ranked = true
				return rankingclient.Result{IDs: []domain.UserID{candidates[0].ID}}, nil
			}, workers)
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			get := discoveryhttp.NewGetRecommendationsHandler(service.Recommend, webserver.CurrentUser, logger)
			handler := webserver.NewHandlerWithRoutes(webserver.Config{CommandTimeout: time.Second}, logger,
				map[string]http.Handler{"GET " + path: get})
			request := httptest.NewRequest(http.MethodGet, path+"?interest=Dune", nil)
			request.Header.Set("X-Demo-User", "u1")
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)

			var body map[string]json.RawMessage
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if recorder.Code != http.StatusServiceUnavailable || ranked || len(body) != 2 ||
				string(body["code"]) != `"database_unavailable"` {
				t.Fatalf("status=%d ranked=%t body=%s", recorder.Code, ranked, recorder.Body)
			}
		})
	}
}

type recommendationBatchOutage struct {
	firstRead chan struct{}
}

func (recommendationBatchOutage) RecommendationWindow(_ context.Context, _ domain.UserID, _ int) (domain.Interests, []domain.UserID, error) {
	ids := make([]domain.UserID, 26)
	for i := range ids {
		ids[i] = domain.UserID(fmt.Sprintf("candidate-%02d", i))
	}
	return domain.Interests{Movies: []string{"Dune"}}, ids, nil
}

func (s recommendationBatchOutage) RecommendationInterests(ctx context.Context, ids []domain.UserID) (map[domain.UserID]domain.Interests, error) {
	if ids[0] == "candidate-00" {
		close(s.firstRead)
		return map[domain.UserID]domain.Interests{
			ids[0]: {Movies: []string{"Dune"}, Music: []string{}, Books: []string{}},
		}, nil
	}
	select {
	case <-s.firstRead:
		return nil, fmt.Errorf("read interests: %w", domain.ErrDatabaseUnavailable)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
