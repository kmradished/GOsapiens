package linkupcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func writeScenarioJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-ID", "scenario-request")
	_ = json.NewEncoder(w).Encode(body)
}

func TestScenarioStopsAtFirstFailedExpectation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			switch r.URL.Path {
			case "/healthz":
				writeScenarioJSON(w, map[string]any{"status": "ok"})
			case recommendationsRoute, discoveryRoute:
				writeScenarioJSON(w, map[string]any{
					"items": []map[string]any{
						{"candidate_id": "chosen-9"},
						{"candidate_id": "stale-8"},
					},
					"limit": 20, "offset": 0,
					"fallback": false, "partial": false,
				})
			case "/v1/me/pairs/chosen-9":
				writeScenarioJSON(w, pairFields("chosen-9", false))
			case "/v1/me/likes/chosen-9":
				writeScenarioJSON(w, likeFields(false, false, false))
			default:
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(500)
			}
		},
	))
	defer server.Close()

	api, err := NewHTTP(server.URL, server.Client(), nil)
	if err != nil {
		t.Fatal(err)
	}
	scenario, err := NewScenario(api, func(
		context.Context, string, string,
	) (PairSnapshot, error) {
		return PairSnapshot{}, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	_, err = scenario.Run(context.Background(), "actor-7")
	if err == nil || !strings.Contains(err.Error(), "first_like") {
		t.Fatalf("got %v, want first_like failure", err)
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("got %d requests, want 5 before stopping", got)
	}
}

func TestScenarioDetectsWritesDuringRepeat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			writeScenarioJSON(w, likeFields(false, false, false))
		},
	))
	defer server.Close()

	api, err := NewHTTP(server.URL, server.Client(), nil)
	if err != nil {
		t.Fatal(err)
	}

	reads := 0
	scenario, err := NewScenario(api, func(
		context.Context, string, string,
	) (PairSnapshot, error) {
		reads++
		return PairSnapshot{
			Exists: true, ActorLiked: true,
			PairVersion: strconv.Itoa(reads),
		}, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	err = scenario.execute(context.Background(), "u1", scenarioAction{
		name: "repeat", method: http.MethodPut, resource: "likes",
		by: "u1", to: "u2",
		expected: likeFields(false, false, false),
		want:     PairSnapshot{Exists: true, ActorLiked: true},
		noWrite:  true,
	})
	if err == nil || !strings.Contains(err.Error(), "changed data") {
		t.Fatalf("got %v, want detection of an extra write", err)
	}
}

func TestCandidatesRejectInvalidCardsAndMetadata(t *testing.T) {
	valid := `{"items":[{"candidate_id":"u2"},{"candidate_id":"u4"}],"limit":20,"offset":0,"fallback":false,"partial":false}`

	tests := []struct {
		name, body string
	}{
		{
			"duplicate ID",
			strings.ReplaceAll(valid, `"u4"`, `"u2"`),
		},
		{
			"self",
			strings.ReplaceAll(valid, `"u2"`, `"u1"`),
		},
		{
			"missing fallback",
			strings.ReplaceAll(valid, `,"fallback":false`, ""),
		},
		{
			"missing partial",
			strings.ReplaceAll(valid, `,"partial":false`, ""),
		},
		{
			"unexpected fallback",
			strings.ReplaceAll(valid, `"fallback":false`, `"fallback":true`),
		},
		{
			"incorrect offset",
			strings.ReplaceAll(valid, `"offset":0`, `"offset":20`),
		},
		{
			"personal field",
			strings.Replace(valid, `"candidate_id":"u2"`,
				`"candidate_id":"u2","name":"Private"`, 1),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("X-Request-ID", "scenario-request")
					_, _ = w.Write([]byte(tc.body))
				},
			))
			defer server.Close()

			api, err := NewHTTP(server.URL, server.Client(), nil)
			if err != nil {
				t.Fatal(err)
			}
			scenario, err := NewScenario(api, func(
				context.Context, string, string,
			) (PairSnapshot, error) {
				return PairSnapshot{}, nil
			}, nil)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := scenario.healthyCandidates(
				context.Background(), "u1", recommendationsRoute,
			); err == nil {
				t.Fatal("invalid candidate listing was accepted")
			}
		})
	}
}

func TestCandidatesReadTheNextPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			offset, err := strconv.Atoi(r.URL.Query().Get("offset"))
			if err != nil {
				t.Errorf("invalid offset: %v", err)
			}

			items := make([]map[string]any, 0)
			switch offset {
			case 0:
				for i := range 20 {
					items = append(items, map[string]any{
						"candidate_id": fmt.Sprintf("candidate-%02d", i),
					})
				}
			case 20:
				items = append(items, map[string]any{"candidate_id": "last"})
			default:
				t.Errorf("unexpected offset: %d", offset)
			}

			writeScenarioJSON(w, map[string]any{
				"items": items, "limit": 20, "offset": offset,
				"fallback": false, "partial": false,
			})
		},
	))
	defer server.Close()

	api, err := NewHTTP(server.URL, server.Client(), nil)
	if err != nil {
		t.Fatal(err)
	}
	scenario, err := NewScenario(api, func(
		context.Context, string, string,
	) (PairSnapshot, error) {
		return PairSnapshot{}, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	ids, err := scenario.healthyCandidates(
		context.Background(), "u1", recommendationsRoute,
	)
	if err != nil || len(ids) != 21 || ids[20] != "last" {
		t.Fatalf("IDs=%v, err=%v", ids, err)
	}
}
