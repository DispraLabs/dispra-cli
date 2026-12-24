// Package api is the HTTP client for prethm-api. The cloud API answers every
// call in one envelope, {"data", "code", "message", "metadata"}: code is a
// business code (DEPLOYMENT_FOUND, DEPLOYMENT_NOT_FOUND), metadata has
// request_id and, on a list page, pagination. The sign-in routes (/v1/auth/*)
// answer the same envelope (the device poll's AUTHORIZATION_PENDING included).
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	BaseURL   string
	UserAgent string
	HTTP      *http.Client
	// Header is sent on every request: the run's X-Trace-Id and X-Flow, so the server files every call of one dcloud run together.
	Header http.Header
	// Debug, when set (DCLOUD_DEBUG=1), gets one line per request: method, path, status, time and the server's request id. Never a token.
	Debug io.Writer
}

// Apply puts the client's run headers on a request made outside Do (the log stream, the shell's WebSocket).
func (c Client) Apply(h http.Header) {
	for k, v := range c.Header {
		h[k] = v
	}
}

// DebugLine writes the DCLOUD_DEBUG line for one request.
func (c Client) DebugLine(method, path string, status int, took time.Duration, requestID string, err error) {
	if c.Debug == nil {
		return
	}
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i] // query values can carry names a person typed; the route is enough
	}
	res := strconv.Itoa(status)
	if err != nil && status == 0 {
		res = "error: " + err.Error()
	}
	fmt.Fprintf(c.Debug, "dcloud: %s %s -> %s in %dms request_id=%s trace_id=%s\n", method, path, res, took.Milliseconds(), dash(requestID), dash(c.Header.Get("X-Trace-Id")))
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

type Error struct {
	Status     int
	Code       string // a business code: DEPLOYMENT_NOT_FOUND, KEY_INVALID, RATE_LIMITED ...
	Message    string
	RetryAfter time.Duration
	Data       json.RawMessage // the "data" an error carries too (a stale plan's new plan, what an apply did before it failed)
	RequestID  string          // the server's id for the request (metadata.request_id, X-Request-Id): support finds its records by it
	Details    json.RawMessage // metadata.details: what a validation failure refused
}

// Metadata is the envelope's metadata.
type Metadata struct {
	RequestID  string      `json:"request_id"`
	Pagination *Pagination `json:"pagination,omitempty"`
}

// Pagination is a page's place in its list: pass NextCursor as cursor for the next page ("" on the last one). What the API can't tell is nil.
type Pagination struct {
	Total       *int   `json:"total"` // counted up to 10,000, which means that many or more
	PageSize    *int   `json:"page_size"`
	CurrentPage *int   `json:"current_page"` // from 1
	TotalPages  *int   `json:"total_pages"`
	HasMore     bool   `json:"has_more"`
	NextCursor  string `json:"next_cursor"`
}

// MetadataReceiver is an out value that wants the answer's metadata too (a list page's cursor): Do calls SetMetadata after decoding data.
type MetadataReceiver interface{ SetMetadata(Metadata) }

func (e *Error) Error() string {
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// New refuses a non-https base unless the host is loopback.
func New(base string) (Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return Client{}, fmt.Errorf("invalid API URL %q", base)
	}
	if u.Scheme != "https" {
		h := u.Hostname()
		if u.Scheme != "http" || (h != "localhost" && !net.ParseIP(h).IsLoopback()) {
			return Client{}, fmt.Errorf("API URL must be https (http only for localhost): %q", base)
		}
	}
	return Client{BaseURL: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Origin is scheme://lowercased-host, no path.
func Origin(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + strings.ToLower(u.Host)
}

// Do sends body as JSON (if non-nil), decodes the "data" payload into out (if
// non-nil), and returns *Error for non-2xx. bearer may be empty.
func (c Client) Do(ctx context.Context, method, path string, body, out any, bearer string) error {
	return c.DoHeader(ctx, method, path, body, out, bearer, nil)
}

// DoHeader is Do with extra request headers (Idempotency-Key).
func (c Client) DoHeader(ctx context.Context, method, path string, body, out any, bearer string, header http.Header) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	c.Apply(req.Header)
	for k, v := range header {
		req.Header[k] = v
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	started := time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		c.DebugLine(method, path, 0, time.Since(started), "", err)
		return err
	}
	defer resp.Body.Close()
	c.DebugLine(method, path, resp.StatusCode, time.Since(started), resp.Header.Get("X-Request-Id"), nil)
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return ErrorFrom(resp, raw)
	}
	if out == nil {
		return nil
	}
	var env struct {
		Data     json.RawMessage `json:"data"`
		Metadata Metadata        `json:"metadata"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return err
	}
	if mr, ok := out.(MetadataReceiver); ok {
		mr.SetMetadata(env.Metadata)
	}
	return nil
}

// statusCode is the business code of an answer that carries none (a proxy's page in front of the API), from its HTTP status: an
// Error always has one.
func statusCode(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "AUTH_REQUIRED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "RESOURCE_NOT_FOUND"
	case http.StatusRequestEntityTooLarge:
		return "PAYLOAD_TOO_LARGE"
	case http.StatusTooManyRequests:
		return "RATE_LIMITED"
	case http.StatusBadGateway:
		return "BAD_GATEWAY"
	case http.StatusServiceUnavailable:
		return "SERVICE_UNAVAILABLE"
	case http.StatusGatewayTimeout:
		return "UPSTREAM_TIMEOUT"
	}
	if status >= 500 {
		return "INTERNAL_ERROR"
	}
	return "REQUEST_REFUSED"
}

// ErrorFrom reads an error answer: the envelope {"data", "code", "message", "metadata"}. Its Code is never empty.
func ErrorFrom(resp *http.Response, raw []byte) *Error {
	e := &Error{Status: resp.StatusCode, Code: statusCode(resp.StatusCode), RequestID: resp.Header.Get("X-Request-Id")}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		e.RetryAfter = time.Duration(s) * time.Second
	}
	var env struct {
		Code     string          `json:"code"`
		Message  string          `json:"message"`
		Data     json.RawMessage `json:"data"`
		Metadata struct {
			RequestID string          `json:"request_id"`
			Details   json.RawMessage `json:"details"`
		} `json:"metadata"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return e
	}
	if d := strings.TrimSpace(string(env.Data)); d != "" && d != "null" {
		e.Data = env.Data
	}
	if env.Code != "" {
		e.Code = env.Code
	}
	e.Message, e.Details = env.Message, env.Metadata.Details
	if env.Metadata.RequestID != "" {
		e.RequestID = env.Metadata.RequestID
	}
	return e
}
