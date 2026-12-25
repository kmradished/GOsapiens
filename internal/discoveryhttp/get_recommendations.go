package discoveryhttp

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/kmradished/GOsapiens/internal/application"
	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/httpresponse"
)

type recommendationResponse struct {
	discoveryResponse
	Fallback bool `json:"fallback"`
	Partial  bool `json:"partial"`
}

func NewGetRecommendationsHandler(
	recommend func(context.Context, domain.UserID, application.DiscoveryQuery) (application.RecommendationResult, error),
	currentUser func(*http.Request) (domain.UserID, bool),
	logger *slog.Logger,
) http.HandlerFunc {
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

		ctx := r.Context()
		requestID := w.Header().Get("X-Request-ID")
		result, err := recommend(ctx, actorID, query)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			logger.ErrorContext(ctx, "recommendations failed", "request_id", requestID, "error", err)
			switch {
			case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
				httpresponse.WriteError(w, http.StatusGatewayTimeout, "request_timeout", "Request budget expired")
			case errors.Is(err, domain.ErrProfileNotFound):
				httpresponse.WriteError(w, http.StatusNotFound, "profile_not_found", "Profile not found")
			case errors.Is(err, domain.ErrDatabaseUnavailable):
				httpresponse.WriteError(w, http.StatusServiceUnavailable, "database_unavailable", "Database is unavailable")
			case errors.Is(err, domain.ErrTransactionRetryable):
				httpresponse.WriteError(w, http.StatusServiceUnavailable, "transaction_retryable", "Repeat the recommendations request")
			default:
				httpresponse.WriteError(w, http.StatusInternalServerError, "internal_error", "Could not recommend candidates")
			}
			return
		}
		if result.Fallback {
			logger.WarnContext(ctx, "recommendations ranking fallback", "request_id", requestID, "error", result.FallbackCause)
		}
		if result.Partial {
			logger.WarnContext(ctx, "recommendations interests incomplete", "request_id", requestID, "error", result.PartialCause)
		}
		httpresponse.WriteJSON(w, http.StatusOK, recommendationResponse{
			discoveryResponse: newDiscoveryResponse(result.Cards, query),
			Fallback:          result.Fallback,
			Partial:           result.Partial,
		})
	}
}
