package likehttp

import (
	"io"
	"net/http"

	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/httpresponse"
)

type targetRule int

const (
	validateTargetOnly targetRule = iota
	requireOtherUser
)

func validateInput(
	w http.ResponseWriter, r *http.Request,
	currentUser func(*http.Request) (domain.UserID, bool),
	validID func(domain.UserID) bool,
	rule targetRule,
) (domain.UserID, domain.UserID, bool) {
	actorID, ok := currentUser(r)
	if !ok || actorID == "" {
		httpresponse.WriteError(w, http.StatusBadRequest, "invalid_demo_user", "X-Demo-User is missing or invalid")
		return "", "", false
	}

	targetID := domain.UserID(r.PathValue("targetID"))
	// Для Like отказ определяет сервис, а Block проверяет совпадение после тела запроса.
	if targetID == "" || !validID(targetID) || (rule == requireOtherUser && targetID == actorID) {
		message := "targetID is invalid"
		if rule == requireOtherUser {
			message = "targetID must identify another user"
		}
		httpresponse.WriteError(w, http.StatusBadRequest, "invalid_id", message)
		return "", "", false
	}

	if r.URL.RawQuery != "" {
		httpresponse.WriteError(w, http.StatusBadRequest, "invalid_query",
			"This route does not accept query parameters")
		return "", "", false
	}

	if !requestBodyIsEmpty(r) {
		httpresponse.WriteError(w, http.StatusBadRequest, "invalid_body",
			"Request body must be empty")
		return "", "", false
	}

	return actorID, targetID, true
}

func requestBodyIsEmpty(r *http.Request) bool {
	if r.ContentLength > 0 {
		return false
	}
	if r.Body == nil {
		return true
	}

	data, err := io.ReadAll(io.LimitReader(r.Body, 1))
	return err == nil && len(data) == 0
}
