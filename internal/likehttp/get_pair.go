package likehttp

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/httpresponse"
)

type pairResponse struct {
	TargetID domain.UserID `json:"target_id"`
	Matched  bool          `json:"matched"`
}

type pairChangeResponse struct {
	Changed bool `json:"changed"`
	Matched bool `json:"matched"`
}

// NewGetPairHandler сохраняет поддержку обработчиков чтения ЛР № 3.
func NewGetPairHandler(
	readPair func(actorID, targetID domain.UserID) (bool, error),
	currentUser func(*http.Request) (domain.UserID, bool),
	validID func(domain.UserID) bool,
) http.HandlerFunc {
	return NewGetPairHandlerContext(
		func(_ context.Context, actorID, targetID domain.UserID) (bool, error) {
			return readPair(actorID, targetID)
		},
		currentUser,
		validID,
	)
}

// NewGetPairHandlerContext передаёт контекст запроса в чтение БД.
func NewGetPairHandlerContext(
	readPair func(context.Context, domain.UserID, domain.UserID) (bool, error),
	currentUser func(*http.Request) (domain.UserID, bool),
	validID func(domain.UserID) bool,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actorID, targetID, ok := validateInput(w, r, currentUser, validID, requireOtherUser)
		if !ok {
			return
		}

		matched, err := readPair(r.Context(), actorID, targetID)
		if err != nil {
			slog.ErrorContext(r.Context(), "read pair failed",
				"request_id", w.Header().Get("X-Request-ID"), "error", err)
			if writeDatabaseError(w, err) {
				return
			}
			httpresponse.WriteError(w, http.StatusInternalServerError, "internal_error",
				"Could not read pair state")
			return
		}

		httpresponse.WriteJSON(w, http.StatusOK, pairResponse{
			TargetID: targetID,
			Matched:  matched,
		})
	}
}
