package ranking

import (
	"context"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	rankingv1 "github.com/kmradished/GOsapiens/api/ranking/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRankOrder(t *testing.T) {
	req := &rankingv1.RankRequest{Candidates: []*rankingv1.Candidate{
		{CandidateId: "u2", CommonMusicCount: 1, CommonBooksCount: 1},
		{CandidateId: "zero"},
		{CandidateId: "u10", CommonMoviesCount: 2},
		{CandidateId: "most", CommonMusicCount: 1, CommonMoviesCount: 1, CommonBooksCount: 1},
		{CandidateId: "large", CommonMoviesCount: math.MaxInt32, CommonBooksCount: math.MaxInt32},
	}}

	resp, err := (Server{}).Rank(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"large", "most", "u10", "u2", "zero"}
	if got := resp.GetCandidateIds(); !slices.Equal(got, want) {
		t.Fatalf("candidate IDs = %v, want %v", got, want)
	}
}

func TestRankBatchBounds(t *testing.T) {
	server := Server{}
	resp, err := server.Rank(context.Background(), &rankingv1.RankRequest{})
	if err != nil || len(resp.GetCandidateIds()) != 0 {
		t.Fatalf("empty batch: response = %v, error = %v", resp, err)
	}

	candidates := make([]*rankingv1.Candidate, maxCandidates)
	want := make([]string, maxCandidates)
	for i := range candidates {
		id := fmt.Sprintf("u%03d", i)
		want[i] = id
		candidates[len(candidates)-1-i] = &rankingv1.Candidate{CandidateId: id}
	}
	resp, err = server.Rank(context.Background(), &rankingv1.RankRequest{Candidates: candidates})
	if err != nil || !slices.Equal(resp.GetCandidateIds(), want) {
		t.Fatalf("maximum batch: response = %v, error = %v", resp, err)
	}

	candidates = append(candidates, &rankingv1.Candidate{CandidateId: "extra"})
	resp, err = server.Rank(context.Background(), &rankingv1.RankRequest{Candidates: candidates})
	if resp != nil || status.Code(err) != codes.InvalidArgument {
		t.Fatalf("oversized batch: response = %v, error = %v", resp, err)
	}
}

func TestRankRejectsInvalidCandidates(t *testing.T) {
	tests := []struct {
		name       string
		candidates []*rankingv1.Candidate
	}{
		{name: "missing candidate", candidates: []*rankingv1.Candidate{nil}},
		{name: "empty ID", candidates: []*rankingv1.Candidate{{}}},
		{name: "blank ID", candidates: []*rankingv1.Candidate{{CandidateId: " \t"}}},
		{name: "duplicate ID", candidates: []*rankingv1.Candidate{{CandidateId: "u1"}, {CandidateId: "u1", CommonBooksCount: 1}}},
		{name: "negative movies", candidates: []*rankingv1.Candidate{{CandidateId: "u1", CommonMoviesCount: -1}}},
		{name: "negative music", candidates: []*rankingv1.Candidate{{CandidateId: "u1", CommonMusicCount: -1}}},
		{name: "negative books", candidates: []*rankingv1.Candidate{{CandidateId: "u1", CommonBooksCount: -1}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &rankingv1.RankRequest{Candidates: tt.candidates}
			resp, err := (Server{}).Rank(context.Background(), req)
			if resp != nil || status.Code(err) != codes.InvalidArgument {
				t.Fatalf("response = %v, error = %v, want InvalidArgument", resp, err)
			}
		})
	}
}

func TestRankRespectsContext(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()

	tests := []struct {
		name string
		ctx  context.Context
		code codes.Code
	}{
		{name: "canceled", ctx: canceled, code: codes.Canceled},
		{name: "expired deadline", ctx: expired, code: codes.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := (Server{}).Rank(tt.ctx, &rankingv1.RankRequest{})
			if resp != nil || status.Code(err) != tt.code {
				t.Fatalf("response = %v, error = %v, want %v", resp, err, tt.code)
			}
		})
	}
}
