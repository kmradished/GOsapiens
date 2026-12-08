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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kmradished/GOsapiens/internal/application"
	"github.com/kmradished/GOsapiens/internal/demodata"
	"github.com/kmradished/GOsapiens/internal/discoveryhttp"
	"github.com/kmradished/GOsapiens/internal/likehttp"
	"github.com/kmradished/GOsapiens/internal/likes"
	"github.com/kmradished/GOsapiens/internal/linkupcheck"
	"github.com/kmradished/GOsapiens/internal/profileapi"
	"github.com/kmradished/GOsapiens/internal/profilehttp"
	"github.com/kmradished/GOsapiens/internal/webserver"
)

type linkupLegacyFixture struct {
	scenario      *linkupcheck.Scenario
	modes         *linkupcheck.HTTP
	profileClient *profileapi.Client
	report        linkupcheck.Report
	readerError   error
}

func newLinkupLegacyFixture(
	t *testing.T,
	failDuringMissing bool,
) *linkupLegacyFixture {
	t.Helper()
	store := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if _, err := store.Like(ctx, "u1", "u2"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Like(ctx, "u2", "u1"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Block(ctx, "u2", "u1"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Block(ctx, "u4", "u1"); err != nil {
		t.Fatal(err)
	}

	var mode atomic.Value
	mode.Store("ok")

	profiles := profileapi.NewServer(demodata.Profiles(), 3*time.Second, 8192)
	profileHandler := profiles.Handler()
	upstream := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut &&
				strings.HasPrefix(r.URL.Path, "/_mode/") {
				mode.Store(strings.TrimPrefix(r.URL.Path, "/_mode/"))
			}
			profileHandler.ServeHTTP(w, r)
		},
	))
	t.Cleanup(upstream.Close)

	profileHTTP := upstream.Client()
	profileHTTP.Timeout = 600 * time.Millisecond
	t.Cleanup(profileHTTP.CloseIdleConnections)

	profileClient, err := profileapi.NewClient(
		upstream.URL, profileHTTP, 4096,
	)
	if err != nil {
		t.Fatal(err)
	}

	checker := likes.NewService(profileClient, nil)
	service := application.NewServiceWithLikeStore(checker.Check, store)
	discovery := application.NewDiscoveryServiceWithStore(store, nil)

	getDiscovery := discoveryhttp.NewGetDiscoveryContextHandler(
		discovery.DiscoverContext, webserver.CurrentUser,
	)

	recommendations := http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			recorder := httptest.NewRecorder()
			getDiscovery.ServeHTTP(recorder, r)

			w.Header().Set("Content-Type", "application/json")
			if recorder.Code != http.StatusOK {
				w.WriteHeader(recorder.Code)
				_, _ = w.Write(recorder.Body.Bytes())
				return
			}

			var body map[string]any
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Errorf("decode discovery response: %v", err)
				w.WriteHeader(500)
				return
			}
			body["fallback"] = false
			body["partial"] = false
			_ = json.NewEncoder(w).Encode(body)
		},
	)

	putLike := likehttp.NewPutLikeHandler(
		service.LikeContext,
		webserver.CurrentUser,
		webserver.ValidID,
		func(err error) bool {
			return errors.Is(err, profileapi.ErrDependency)
		},
	)
	getPair := likehttp.NewGetPairHandlerContext(
		service.PairMatchedContext,
		webserver.CurrentUser,
		webserver.ValidID,
	)
	profile := profilehttp.NewHandler(
		store, webserver.CurrentUser, webserver.ValidID,
	)

	handler := webserver.NewHandlerWithRoutes(
		webserver.Config{CommandTimeout: 700 * time.Millisecond},
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		map[string]http.Handler{
			"PUT /v1/me/likes/{targetID}": putLike,
			"DELETE /v1/me/likes/{targetID}": likehttp.NewDeleteLikeHandler(
				store.Unlike, webserver.CurrentUser, webserver.ValidID,
			),
			"GET /v1/me/pairs/{targetID}": getPair,
			"PUT /v1/me/blocks/{targetID}": likehttp.NewPutBlockHandler(
				store.Block, webserver.CurrentUser, webserver.ValidID,
			),
			"GET /v1/me/discovery":         getDiscovery,
			"GET /v1/me/recommendations":   recommendations,
			"GET /v1/profiles/{profileID}": profile,
			"PUT /v1/profiles/{profileID}": profile,
		},
	)

	app := httptest.NewServer(handler)
	t.Cleanup(app.Close)

	api, err := linkupcheck.NewHTTP(app.URL, app.Client(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	modes, err := linkupcheck.NewHTTP(
		upstream.URL, upstream.Client(), io.Discard,
	)
	if err != nil {
		t.Fatal(err)
	}

	read, err := linkupcheck.NewPairReader(store.Pool)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := read(ctx, "u1", "u2")
	if err != nil {
		t.Fatal(err)
	}
	stale, err := read(ctx, "u1", "u4")
	if err != nil {
		t.Fatal(err)
	}

	readerError := errors.New("forced snapshot failure")
	scenario, err := linkupcheck.NewScenario(
		api,
		func(ctx context.Context, actor, target string) (linkupcheck.PairSnapshot, error) {
			if failDuringMissing && mode.Load().(string) == "missing" {
				return linkupcheck.PairSnapshot{}, readerError
			}
			return read(ctx, actor, target)
		},
		io.Discard,
	)
	if err != nil {
		t.Fatal(err)
	}

	return &linkupLegacyFixture{
		scenario: scenario, modes: modes, profileClient: profileClient,
		readerError: readerError,
		report: linkupcheck.Report{
			ActorID: "u1", TargetID: "u2", StaleTargetID: "u4",
			Pair: pair, StalePair: stale,
		},
	}
}

func TestLinkupLegacyWithPostgresAndProfileAPI(t *testing.T) {
	fixture := newLinkupLegacyFixture(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := fixture.scenario.CheckLegacy(
		ctx, fixture.modes, fixture.report,
	); err != nil {
		t.Fatal(err)
	}
	if err := fixture.scenario.VerifySaved(ctx, fixture.report); err != nil {
		t.Fatal(err)
	}

	profile, err := fixture.profileClient.GetContext(ctx, "u1")
	if err != nil || !profile.Active {
		t.Fatalf("Profile API was not restored: profile=%+v, err=%v",
			profile, err)
	}
}

func TestLinkupLegacyRestoresModeAfterFailure(t *testing.T) {
	fixture := newLinkupLegacyFixture(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	err := fixture.scenario.CheckLegacy(ctx, fixture.modes, fixture.report)
	if !errors.Is(err, fixture.readerError) {
		t.Fatalf("got %v, want the original snapshot error", err)
	}

	profile, err := fixture.profileClient.GetContext(ctx, "u1")
	if err != nil || !profile.Active {
		t.Fatalf("Profile API remained in failure mode: profile=%+v, err=%v",
			profile, err)
	}
	if err := fixture.scenario.VerifySaved(ctx, fixture.report); err != nil {
		t.Fatal(err)
	}
}
