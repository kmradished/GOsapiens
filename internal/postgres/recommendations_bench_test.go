//go:build dbintegration

package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	rankingv1 "github.com/kmradished/GOsapiens/api/ranking/v1"
	"github.com/kmradished/GOsapiens/internal/application"
	"github.com/kmradished/GOsapiens/internal/discoveryhttp"
	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/ranking"
	"github.com/kmradished/GOsapiens/internal/rankingclient"
	"github.com/kmradished/GOsapiens/internal/webserver"
	"google.golang.org/grpc"
)

type callPeak struct {
	active atomic.Int32
	peak   atomic.Int32
}

func (p *callPeak) enter() {
	n := p.active.Add(1)
	for previous := p.peak.Load(); n > previous && !p.peak.CompareAndSwap(previous, n); previous = p.peak.Load() {
	}
}

type measuredRecommendationSource struct {
	*Store
	batches callPeak
}

func (s *measuredRecommendationSource) RecommendationInterests(ctx context.Context, ids []domain.UserID) (map[domain.UserID]domain.Interests, error) {
	s.batches.enter()
	defer s.batches.active.Add(-1)
	return s.Store.RecommendationInterests(ctx, ids)
}

type measuredPage struct {
	Items    []measuredCard `json:"items"`
	Limit    int            `json:"limit"`
	Offset   int            `json:"offset"`
	Fallback bool           `json:"fallback"`
	Partial  bool           `json:"partial"`
}

type measuredCard struct {
	ID     string   `json:"candidate_id"`
	Movies []string `json:"common_movies"`
	Music  []string `json:"common_music"`
	Books  []string `json:"common_books"`
}

func BenchmarkRecommendations(b *testing.B) {
	store := testStore(b)
	want := seedRecommendationBenchmark(b, store)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	rpc := grpc.NewServer()
	rankingv1.RegisterRankingServiceServer(rpc, ranking.Server{})
	go func() { _ = rpc.Serve(listener) }()
	b.Cleanup(rpc.Stop)
	rank, err := rankingclient.NewGRPC(listener.Addr().String(), 200*time.Millisecond)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = rank.Close() })

	for _, clients := range []int{1, 4} {
		for _, limit := range []int{10, 50} {
			for _, workers := range []int{1, 2} {
				b.Run(fmt.Sprintf("clients=%d/limit=%d/workers=%d", clients, limit, workers), func(b *testing.B) {
					measureRecommendations(b, store, rank, want, clients, limit, workers)
				})
			}
		}
	}
}

func seedRecommendationBenchmark(b *testing.B, store *Store) []measuredCard {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := store.Pool.Exec(ctx, `
		TRUNCATE matches, pairs, profiles;
		INSERT INTO profiles (id, name, movies, music, books, position)
		VALUES ('bench', 'Actor', ARRAY['Dune'], ARRAY['Bowie'], ARRAY['Solaris'], 1);
		INSERT INTO profiles (id, name, movies, music, books, position)
		SELECT 'bench-' || lpad(i::text, 3, '0'), 'Candidate', ARRAY['Dune'],
		       CASE WHEN i % 2 = 0 THEN ARRAY['Bowie'] ELSE '{}' END,
		       CASE WHEN i % 3 = 0 THEN ARRAY['Solaris'] ELSE '{}' END, i+1
		FROM generate_series(1, 120) AS numbers(i);`)
	if err != nil {
		b.Fatal(err)
	}
	// Expected order and feature lists are derived directly from the fixture.
	want := make([]measuredCard, 0, 100)
	for _, divisibility := range []int{2, 1, 0} {
		for i := 1; i <= 100; i++ {
			card := measuredCard{ID: fmt.Sprintf("bench-%03d", i), Movies: []string{"Dune"}, Music: []string{}, Books: []string{}}
			if i%2 == 0 {
				card.Music = append(card.Music, "Bowie")
			}
			if i%3 == 0 {
				card.Books = append(card.Books, "Solaris")
			}
			if len(card.Music)+len(card.Books) == divisibility {
				want = append(want, card)
			}
		}
	}
	return want
}

func measureRecommendations(b *testing.B, store *Store, rank *rankingclient.GRPCClient, want []measuredCard, clients, limit, workers int) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	source := &measuredRecommendationSource{Store: store}
	var rpcCalls callPeak
	service := application.NewRecommendationService(source, func(ctx context.Context, input []rankingclient.Candidate) (rankingclient.Result, error) {
		rpcCalls.enter()
		defer rpcCalls.active.Add(-1)
		return rank.Rank(ctx, input)
	}, workers)
	const path = "/v1/me/recommendations"
	ready := webserver.NewReadiness(time.Hour, 1)
	ready.Observe(time.Now(), nil, nil)
	admission, err := webserver.NewAdmission(4, 8)
	if err != nil {
		b.Fatal(err)
	}
	handler := discoveryhttp.NewGetRecommendationsHandler(service.Recommend, webserver.CurrentUser, logger)
	server := httptest.NewServer(webserver.NewManagedHandler(webserver.Config{CommandTimeout: 700 * time.Millisecond},
		logger, map[string]http.Handler{"GET " + path: handler}, ready, admission))
	defer server.Close()
	client := server.Client()
	client.Timeout = 2 * time.Second
	getPage := func(offset int) (measuredPage, error) {
		req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s%s?interest=Dune&offset=%d&limit=%d", server.URL, path, offset, limit), nil)
		if err != nil {
			return measuredPage{}, err
		}
		req.Header.Set("X-Demo-User", "bench")
		res, err := client.Do(req)
		if err != nil {
			return measuredPage{}, err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return measuredPage{}, fmt.Errorf("HTTP %d", res.StatusCode)
		}
		var page measuredPage
		err = json.NewDecoder(res.Body).Decode(&page)
		if err == nil && (page.Partial || page.Fallback || page.Limit != limit || page.Offset != offset) {
			err = fmt.Errorf("degraded result or wrong pagination")
		}
		return page, err
	}
	for offset := 0; offset < len(want); offset += limit {
		page, err := getPage(offset)
		if err != nil || !reflect.DeepEqual(page.Items, want[offset:min(offset+limit, len(want))]) {
			b.Fatalf("preflight at offset %d: got %+v, err=%v", offset, page, err)
		}
	}
	source.batches.peak.Store(0)
	rpcCalls.peak.Store(0)
	latency := make([]time.Duration, b.N)
	var failures atomic.Int64
	var wg sync.WaitGroup
	b.ResetTimer()
	start := time.Now()
	for worker := 0; worker < clients; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := worker; i < b.N; i += clients {
				begin := time.Now()
				if _, err := getPage(0); err != nil {
					failures.Add(1)
				}
				latency[i] = time.Since(begin)
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	b.StopTimer()
	slices.Sort(latency)
	b.ReportMetric(float64(latency[(len(latency)-1)/2].Microseconds())/1000, "p50-ms")
	b.ReportMetric(float64(latency[(95*len(latency)+99)/100-1].Microseconds())/1000, "p95-ms")
	b.ReportMetric(float64(int64(b.N)-failures.Load())/elapsed.Seconds(), "req/s")
	b.ReportMetric(float64(failures.Load()), "failures")
	b.ReportMetric(float64(source.batches.peak.Load()), "peak-batch")
	b.ReportMetric(float64(rpcCalls.peak.Load()), "peak-rpc")
}
