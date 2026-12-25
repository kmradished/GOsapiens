package rankingorder

import (
	"cmp"
	"slices"
)

type Candidate struct {
	ID    string
	score int64
}

func NewCandidate(id string, movies, music, books int32) Candidate {
	return Candidate{ID: id, score: int64(movies) + int64(music) + int64(books)}
}

func Sort(candidates []Candidate) {
	slices.SortFunc(candidates, func(a, b Candidate) int {
		if a.score != b.score {
			return cmp.Compare(b.score, a.score)
		}
		return cmp.Compare(a.ID, b.ID)
	})
}
