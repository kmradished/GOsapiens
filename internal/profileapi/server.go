package profileapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kmradished/GOsapiens/internal/domain"
)

type Server struct {
	get       func(context.Context, domain.UserID) (domain.Profile, error)
	mode      atomic.Value
	slowDelay time.Duration
	largeBody string
}

func NewServer(profiles []domain.Profile, slowDelay time.Duration, largeBytes int) *Server {
	byID := make(map[domain.UserID]domain.Profile, len(profiles))
	for _, profile := range profiles {
		byID[profile.ID] = profile
	}
	return NewServerWithSource(func(_ context.Context, id domain.UserID) (domain.Profile, error) {
		profile, found := byID[id]
		if !found {
			return domain.Profile{}, domain.ErrProfileNotFound
		}
		return profile, nil
	}, slowDelay, largeBytes)
}

func NewServerWithSource(get func(context.Context, domain.UserID) (domain.Profile, error), slowDelay time.Duration, largeBytes int) *Server {
	server := &Server{
		get:       get,
		slowDelay: slowDelay,
		largeBody: strings.Repeat(" ", largeBytes),
	}
	server.mode.Store("ok")
	return server
}

func (s *Server) SetMode(mode string) error {
	switch mode {
	case "ok", "missing", "error", "slow", "large":
		s.mode.Store(mode)
		return nil
	default:
		return fmt.Errorf("unknown profile API mode %q", mode)
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /profiles/{id}", s.getProfile)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("PUT /_mode/{mode}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.SetMode(r.PathValue("mode")); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func (s *Server) getProfile(w http.ResponseWriter, r *http.Request) {
	switch s.mode.Load().(string) {
	case "missing":
		http.NotFound(w, r)
		return
	case "error":
		http.Error(w, "profile API failure", http.StatusInternalServerError)
		return
	case "slow":
		timer := time.NewTimer(s.slowDelay)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
		}
	case "large":
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, s.largeBody); err == nil {
			_ = json.NewEncoder(w).Encode(profileResponse{ID: domain.UserID(r.PathValue("id")), Active: true})
		}
		return
	}

	profile, err := s.get(r.Context(), domain.UserID(r.PathValue("id")))
	if errors.Is(err, domain.ErrProfileNotFound) {
		http.NotFound(w, r)
		return
	}

	if err != nil {
		http.Error(w, "profile API failure", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(profileResponse{ID: profile.ID, Active: profile.Active})
}
