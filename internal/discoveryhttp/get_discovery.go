package discoveryhttp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/kmradished/GOsapiens/internal/application"
	"github.com/kmradished/GOsapiens/internal/discovery/interests"
	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/httpresponse"
)

type discoveryCard struct {
	CandidateID  domain.UserID `json:"candidate_id"`
	CommonMovies []string      `json:"common_movies"`
	CommonMusic  []string      `json:"common_music"`
	CommonBooks  []string      `json:"common_books"`
}

type discoveryResponse struct {
	Items  []discoveryCard `json:"items"`
	Limit  int             `json:"limit"`
	Offset int             `json:"offset"`
}

// NewGetDiscoveryHandler адаптирует поиск кандидатов без контекста запроса.
func NewGetDiscoveryHandler(discover func(domain.UserID, application.DiscoveryQuery) ([]interests.AnonymousCard, error), currentUser func(*http.Request) (domain.UserID, bool)) http.HandlerFunc {
	return NewGetDiscoveryContextHandler(func(_ context.Context, actorID domain.UserID, query application.DiscoveryQuery) ([]interests.AnonymousCard, error) {
		return discover(actorID, query)
	}, currentUser)
}

func NewGetDiscoveryContextHandler(discover func(context.Context, domain.UserID, application.DiscoveryQuery) ([]interests.AnonymousCard, error), currentUser func(*http.Request) (domain.UserID, bool)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actorID, ok := currentUser(r)
		if !ok || actorID == "" {
			httpresponse.WriteError(w, http.StatusBadRequest, "invalid_demo_user", "X-Demo-User is missing or invalid")
			return
		}
		query, err := parseQuery(r.URL.RawQuery)
		if err != nil {
			httpresponse.WriteError(w, http.StatusBadRequest, "invalid_query", err.Error())
			return
		}
		if !bodyIsEmpty(r) {
			httpresponse.WriteError(w, http.StatusBadRequest, "invalid_body", "Request body must be empty")
			return
		}

		cards, err := discover(r.Context(), actorID, query)
		if errors.Is(err, domain.ErrProfileNotFound) {
			httpresponse.WriteError(w, http.StatusNotFound, "profile_not_found", "Profile not found")
			return
		}
		if err != nil {
			slog.ErrorContext(r.Context(), "discovery failed", "request_id", w.Header().Get("X-Request-ID"), "error", err)
			switch {
			case errors.Is(err, domain.ErrDatabaseUnavailable):
				httpresponse.WriteError(w, http.StatusServiceUnavailable, "database_unavailable", "Database is unavailable")
			case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
				httpresponse.WriteError(w, http.StatusGatewayTimeout, "database_timeout", "Database operation timed out")
			case errors.Is(err, domain.ErrTransactionRetryable):
				httpresponse.WriteError(w, http.StatusServiceUnavailable, "transaction_retryable", "Repeat the discovery request")
			default:
				httpresponse.WriteError(w, http.StatusInternalServerError, "internal_error", "Could not discover candidates")
			}
			return
		}

		httpresponse.WriteJSON(w, http.StatusOK, newDiscoveryResponse(cards, query))
	}
}

func newDiscoveryResponse(cards []interests.AnonymousCard, query application.DiscoveryQuery) discoveryResponse {
	items := make([]discoveryCard, 0, len(cards))
	for _, card := range cards {
		items = append(items, discoveryCard{
			CandidateID:  card.CandidateID,
			CommonMovies: card.CommonMovies,
			CommonMusic:  card.CommonMusic,
			CommonBooks:  card.CommonBooks,
		})
	}
	return discoveryResponse{Items: items, Limit: query.Limit, Offset: query.Offset}
}

func parseQuery(rawQuery string) (application.DiscoveryQuery, error) {
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return application.DiscoveryQuery{}, errors.New("Malformed query parameters")
	}

	query := application.DiscoveryQuery{Limit: application.DefaultDiscoveryLimit}
	for name, entries := range values {
		if len(entries) != 1 {
			return application.DiscoveryQuery{}, errors.New("Each query parameter must appear once")
		}
		value := entries[0]
		switch name {
		case "interest":
			query.Interest = strings.TrimSpace(value)
			if query.Interest == "" {
				return application.DiscoveryQuery{}, errors.New("interest must not be empty")
			}
		case "limit":
			query.Limit, err = strconv.Atoi(value)
			if err != nil {
				return application.DiscoveryQuery{}, errors.New("limit must be an integer")
			}
		case "offset":
			query.Offset, err = strconv.Atoi(value)
			if err != nil {
				return application.DiscoveryQuery{}, errors.New("offset must be an integer")
			}
		default:
			return application.DiscoveryQuery{}, errors.New("Only interest, limit and offset are supported")
		}
	}
	if !query.ValidPage() {
		return application.DiscoveryQuery{}, errors.New("limit must be between 1 and 50 and offset must be non-negative")
	}
	return query, nil
}

func bodyIsEmpty(r *http.Request) bool {
	if r.ContentLength > 0 {
		return false
	}
	if r.Body == nil {
		return true
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 1))
	return err == nil && len(data) == 0
}
