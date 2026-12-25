package linkupcheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRequestSendsInputAndPreservesRequestID(t *testing.T) {
	type receivedRequest struct {
		method, path, actor, contentType, body string
	}
	received := make(chan receivedRequest, 1)

	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read request: %v", err)
			}
			received <- receivedRequest{
				method:      r.Method,
				path:        r.URL.RequestURI(),
				actor:       r.Header.Get("X-Demo-User"),
				contentType: r.Header.Get("Content-Type"),
				body:        string(data),
			}

			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("X-Request-ID", "request-123")
			_, _ = io.WriteString(w, `{"matched":false}`)
		},
	))
	defer server.Close()

	var output bytes.Buffer
	client, err := NewHTTP(server.URL, server.Client(), &output)
	if err != nil {
		t.Fatal(err)
	}

	payload := []byte(`{"name":"Arina"}`)
	response, err := client.Request(
		context.Background(),
		http.MethodPut,
		"/v1/profiles/u1",
		"u1",
		payload,
		http.StatusOK,
	)
	if err != nil {
		t.Fatal(err)
	}

	if response.Status != 200 || response.RequestID != "request-123" {
		t.Fatalf("unexpected response: %+v", response)
	}

	matched, err := Field[bool](response, "matched")
	if err != nil || matched {
		t.Fatalf("matched=%t, err=%v", matched, err)
	}

	got := <-received
	want := receivedRequest{
		method:      http.MethodPut,
		path:        "/v1/profiles/u1",
		actor:       "u1",
		contentType: "application/json",
		body:        string(payload),
	}
	if got != want {
		t.Fatalf("request=%+v, want %+v", got, want)
	}
	if !strings.Contains(output.String(), "request_id=request-123") {
		t.Fatalf("request ID missing from output: %s", &output)
	}
}

func TestRequestRejectsBrokenResponses(t *testing.T) {
	tests := []struct {
		name, contentType, body string
		status                  int
	}{
		{
			name:        "unexpected status",
			contentType: "application/json",
			body:        `{"code":"internal_error"}`,
			status:      500,
		},
		{
			name:        "invalid JSON",
			contentType: "application/json",
			body:        `{"matched":`,
			status:      200,
		},
		{
			name:        "multiple JSON objects",
			contentType: "application/json",
			body:        `{} {}`,
			status:      200,
		},
		{
			name:        "null",
			contentType: "application/json",
			body:        `null`,
			status:      200,
		},
		{
			name:        "array instead of object",
			contentType: "application/json",
			body:        `[]`,
			status:      200,
		},
		{
			name:        "wrong content type",
			contentType: "text/html",
			body:        `{"matched":false}`,
			status:      200,
		},
		{
			name:        "oversized response",
			contentType: "application/json",
			body:        strings.Repeat("x", maxResponseBytes+1),
			status:      200,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", tc.contentType)
					w.Header().Set("X-Request-ID", "failed-request")
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				},
			))
			defer server.Close()

			client, err := NewHTTP(server.URL, server.Client(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.Request(
				context.Background(),
				http.MethodGet,
				"/v1/me/pairs/u2",
				"u1",
				nil,
				http.StatusOK,
			); err == nil {
				t.Fatal("broken response was accepted")
			}
		})
	}
}

func TestRequestAcceptsExpectedErrorResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"code":"blocked","message":"Like is blocked"}`)
		},
	))
	defer server.Close()

	client, err := NewHTTP(server.URL, server.Client(), nil)
	if err != nil {
		t.Fatal(err)
	}

	response, err := client.Request(
		context.Background(),
		http.MethodPut,
		"/v1/me/likes/u2",
		"u1",
		nil,
		http.StatusForbidden,
	)
	if err != nil {
		t.Fatal(err)
	}
	code, err := Field[string](response, "code")
	if err != nil || code != "blocked" {
		t.Fatalf("code=%q, err=%v", code, err)
	}
}

func TestRequestAcceptsNoContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	))
	defer server.Close()

	client, err := NewHTTP(server.URL, server.Client(), nil)
	if err != nil {
		t.Fatal(err)
	}

	response, err := client.Request(
		context.Background(),
		http.MethodPut,
		"/_mode/ok",
		"",
		nil,
		http.StatusNoContent,
	)
	if err != nil || response.Status != 204 {
		t.Fatalf("response=%+v, err=%v", response, err)
	}
}

func TestRequestPreservesCancellation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
		},
	))
	defer server.Close()

	client, err := NewHTTP(server.URL, server.Client(), nil)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = client.Request(
		ctx,
		http.MethodGet,
		"/healthz",
		"",
		nil,
		http.StatusOK,
	)
	if !errors.Is(err, context.Canceled) || calls.Load() != 0 {
		t.Fatalf("err=%v, calls=%d", err, calls.Load())
	}
}

func TestFieldRejectsMissingNullAndWrongType(t *testing.T) {
	tests := []struct {
		name, raw string
		present   bool
		wantErr   bool
	}{
		{name: "false is valid", raw: "false", present: true},
		{name: "missing", wantErr: true},
		{name: "null", raw: "null", present: true, wantErr: true},
		{name: "string", raw: `"false"`, present: true, wantErr: true},
		{name: "number", raw: "0", present: true, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			response := Response{
				Body: make(map[string]json.RawMessage),
			}
			if tc.present {
				response.Body["matched"] = json.RawMessage(tc.raw)
			}

			got, err := Field[bool](response, "matched")
			if (err != nil) != tc.wantErr {
				t.Fatalf("matched=%t, err=%v, wantErr=%t",
					got, err, tc.wantErr)
			}
		})
	}
}
