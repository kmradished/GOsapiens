package likehttp

import (
	"context"
	"errors"
	"net/http"

	"github.com/kmradished/GOsapiens/internal/domain"
	"github.com/kmradished/GOsapiens/internal/httpresponse"
)

func writeDatabaseError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, domain.ErrDatabaseUnavailable):
		httpresponse.WriteError(w, http.StatusServiceUnavailable, "database_unavailable", "Database is unavailable")
	case errors.Is(err, domain.ErrCommitUnconfirmed):
		httpresponse.WriteError(w, http.StatusServiceUnavailable, "commit_unconfirmed",
			"Transaction outcome is unknown; read pair state")
	case errors.Is(err, domain.ErrTransactionRetryable):
		httpresponse.WriteError(w, http.StatusServiceUnavailable, "transaction_retryable",
			"Transaction could not complete")
	case errors.Is(err, context.DeadlineExceeded):
		httpresponse.WriteError(w, http.StatusGatewayTimeout, "database_timeout",
			"Database operation timed out")
	default:
		return false
	}
	return true
}
