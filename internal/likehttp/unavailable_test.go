package likehttp

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/kmradished/GOsapiens/internal/domain"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDatabaseFailureBeforeProbeUpdateReturns503(t *testing.T) {
	h := NewGetPairHandlerContext(func(context.Context, domain.UserID, domain.UserID) (bool, error) {
		return false, fmt.Errorf("read pair: %w", domain.ErrDatabaseUnavailable)
	},
		func(*http.Request) (domain.UserID, bool) { return "u1", true }, func(domain.UserID) bool { return true })
	req := httptest.NewRequest(http.MethodGet, "/v1/me/pairs/u2", nil)
	req.SetPathValue("targetID", "u2")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != 503 || body.Code != "database_unavailable" {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
}
