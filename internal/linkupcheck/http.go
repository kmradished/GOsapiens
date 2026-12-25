package linkupcheck

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxResponseBytes = 1 << 20

type Response struct {
	Status    int
	RequestID string
	Body      map[string]json.RawMessage
}

type HTTP struct {
	baseURL string
	client  *http.Client
	out     io.Writer
}

func NewHTTP(
	baseURL string,
	client *http.Client,
	out io.Writer,
) (*HTTP, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil ||
		parsed.Host == "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.User != nil ||
		parsed.RawQuery != "" ||
		parsed.ForceQuery ||
		parsed.Fragment != "" {
		return nil, fmt.Errorf("invalid API base URL")
	}

	if client == nil {
		client = &http.Client{}
	}
	copyClient := *client
	if copyClient.Timeout <= 0 {
		copyClient.Timeout = 5 * time.Second
	}
	copyClient.CheckRedirect = func(
		*http.Request,
		[]*http.Request,
	) error {
		return http.ErrUseLastResponse
	}

	if out == nil {
		out = io.Discard
	}

	return &HTTP{
		baseURL: strings.TrimRight(parsed.String(), "/"),
		client:  &copyClient,
		out:     out,
	}, nil
}

func (a *HTTP) Request(
	ctx context.Context,
	method, path, actorID string,
	body []byte,
	wantStatus int,
) (Response, error) {
	var result Response

	relative, err := url.ParseRequestURI(path)
	if err != nil ||
		!strings.HasPrefix(path, "/") ||
		strings.HasPrefix(path, "//") ||
		relative.IsAbs() ||
		relative.Host != "" {
		return result, fmt.Errorf("invalid API request path")
	}

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}

	request, err := http.NewRequestWithContext(
		ctx, method, a.baseURL+path, reader,
	)
	if err != nil {
		return result, fmt.Errorf("create request: %w", err)
	}
	if actorID != "" {
		request.Header.Set("X-Demo-User", actorID)
	}
	if len(body) != 0 {
		request.Header.Set("Content-Type", "application/json")
	}

	response, err := a.client.Do(request)
	if err != nil {
		return result, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer response.Body.Close()

	result.Status = response.StatusCode
	result.RequestID = response.Header.Get("X-Request-ID")

	requestID := result.RequestID
	if requestID == "" {
		requestID = "-"
	}
	fmt.Fprintf(a.out,
		"%s %s actor=%q -> %d request_id=%s\n",
		method, path, actorID, result.Status, requestID,
	)

	data, err := io.ReadAll(io.LimitReader(
		response.Body, maxResponseBytes+1,
	))
	if err != nil {
		return result, fmt.Errorf("read response: %w", err)
	}
	if len(data) > maxResponseBytes {
		return result, fmt.Errorf("response exceeds %d bytes", maxResponseBytes)
	}

	if result.Status != wantStatus {
		excerpt := data
		if len(excerpt) > 512 {
			excerpt = excerpt[:512]
		}
		return result, fmt.Errorf(
			"%s %s: status %d, want %d; request_id=%s; body=%q",
			method, path, result.Status, wantStatus, requestID, excerpt,
		)
	}

	if result.Status == http.StatusNoContent {
		return result, nil
	}

	contentType, _, err := mime.ParseMediaType(
		response.Header.Get("Content-Type"),
	)
	if err != nil || contentType != "application/json" {
		return result, fmt.Errorf("%s %s: expected application/json", method, path)
	}

	if err := json.Unmarshal(data, &result.Body); err != nil {
		return result, fmt.Errorf("%s %s: invalid JSON object: %w",
			method, path, err)
	}
	if result.Body == nil {
		return result, fmt.Errorf("%s %s: expected a JSON object", method, path)
	}

	return result, nil
}

func Field[T any](response Response, name string) (T, error) {
	var value T

	raw, exists := response.Body[name]
	if !exists || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return value, fmt.Errorf("field %q is missing or null", name)
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return value, fmt.Errorf("field %q: %w", name, err)
	}

	return value, nil
}
