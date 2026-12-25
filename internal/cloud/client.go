// Package cloud is the client of the Dispra Cloud API (/v1/cloud/*), for both ways of signing in:
//
//   - a person (`dcloud login`): a CLI session against the API host (api.dispralabs.com), refreshed when it runs out;
//   - CI and scripts (DCLOUD_TOKEN=dsp_live_...): a developer key against the developer API host (devapi.dispralabs.com).
//
// Both answer the same paths with the same JSON. Every write carries an Idempotency-Key that stays the same across the client's retries, so
// a retry never does a thing twice; 429 and 5xx are retried after Retry-After (or a short backoff), except a "try again in 24 hours".
package cloud

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/api"
)

// tomorrow are the refusals that say to try again in 24 hours: retrying within seconds only makes the person wait for them.
var tomorrow = map[string]bool{"NO_STATIC_IP": true, "BUCKET_NO_POOL": true}

// Client calls /v1/cloud/* on Base with a bearer.
type Client struct {
	API api.Client
	// Bearer returns the credential to send; rejected is the one the server just refused (refresh it), or "".
	Bearer func(ctx context.Context, rejected string) (string, error)
	// Key is true for a developer key (DCLOUD_TOKEN): a 401 is final, there is nothing to refresh.
	Key bool
	// Retries on 429 and 5xx (default 3); Sleep is time.Sleep unless a test replaces it.
	Retries int
	Sleep   func(time.Duration)
}

// NewIdempotencyKey is a fresh random key for one write.
func NewIdempotencyKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "dcl_" + hex.EncodeToString(b)
}

func (c *Client) sleep(d time.Duration) {
	if c.Sleep != nil {
		c.Sleep(d)
		return
	}
	time.Sleep(d)
}

// where is the address of a path: the Cloud API's, or for /partner/... the partner program's own (/v1/partner), which is about a person
// and no workspace.
func where(path string) string {
	if strings.HasPrefix(path, "/partner/") {
		return "/v1" + path
	}
	return "/v1/cloud" + path
}

// Do calls method on /v1/cloud+path (where). A write gets one Idempotency-Key for all its attempts.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	var h http.Header
	if method != "GET" {
		h = http.Header{"Idempotency-Key": {NewIdempotencyKey()}}
	}
	tok, err := c.Bearer(ctx, "")
	if err != nil {
		return err
	}
	retries := c.Retries
	if retries == 0 {
		retries = 3
	}
	refreshed := false
	for attempt := 0; ; attempt++ {
		err = c.API.DoHeader(ctx, method, where(path), body, out, tok, h)
		var ae *api.Error
		if !errors.As(err, &ae) {
			return err
		}
		switch {
		case tomorrow[ae.Code]:
			return err
		case ae.Status == 401 && !c.Key && !refreshed:
			refreshed = true
			if tok, err = c.Bearer(ctx, tok); err != nil {
				return err
			}
			continue
		case (ae.Status == 429 || ae.Status >= 500 || ae.Code == "REQUEST_IN_PROGRESS") && attempt < retries:
			wait := ae.RetryAfter
			if wait <= 0 {
				wait = time.Duration(1<<attempt) * time.Second
			}
			if wait > 30*time.Second {
				wait = 30 * time.Second
			}
			c.sleep(wait)
			continue
		}
		return err
	}
}

func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.Do(ctx, "GET", path, nil, out)
}

// Event is one Server-Sent Event.
type Event struct {
	Name, ID, Data string
}

// Stream reads the SSE at path until ctx ends or the server ends it (an "end" event ends it too, after it is handed over). A dropped
// connection is opened again after the last event id (Last-Event-ID), so nothing is missed or repeated. A refusal (4xx but 429) ends it
// with that error, and so does a 500 before the stream ever opened: that is the server failing the request, not a dropped connection,
// and retrying it only leaves the terminal silent.
func (c *Client) Stream(ctx context.Context, path string, fn func(Event) error) error {
	last, drops, opened := "", 0, false
	for {
		ended, err := c.streamOnce(ctx, path, last, &opened, func(e Event) error {
			if e.ID != "" {
				last = e.ID
			}
			drops = 0
			return fn(e)
		})
		if ended || ctx.Err() != nil {
			return nil
		}
		var ae *api.Error
		if errors.As(err, &ae) && ((ae.Status != 429 && ae.Status < 500) || (!opened && ae.Status == 500)) {
			return err
		}
		if drops++; drops > 10 {
			return fmt.Errorf("the stream keeps dropping: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Duration(min(drops, 5)) * time.Second):
		}
	}
}

var errEnd = errors.New("end")

func (c *Client) streamOnce(ctx context.Context, path, lastID string, opened *bool, fn func(Event) error) (ended bool, err error) {
	tok, err := c.Bearer(ctx, "")
	if err != nil {
		return false, err
	}
	u := c.API.BaseURL + "/v1/cloud" + path
	if lastID != "" {
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		// a reconnect resumes after the last line: since wins over tail on the server
		u += sep + "since=" + url.QueryEscape(lastID)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", c.API.UserAgent)
	c.API.Apply(req.Header)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	started := time.Now()
	resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		c.API.DebugLine("GET", "/v1/cloud"+path, 0, time.Since(started), "", err)
		return false, err
	}
	defer resp.Body.Close()
	c.API.DebugLine("GET", "/v1/cloud"+path+" (stream)", resp.StatusCode, time.Since(started), resp.Header.Get("X-Request-Id"), nil)
	if resp.StatusCode != 200 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return false, api.ErrorFrom(resp, raw)
	}
	*opened = true
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	var e Event
	var data []string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if len(data) > 0 || e.Name != "" {
				e.Data = strings.Join(data, "\n")
				if e.Name == "" {
					e.Name = "message"
				}
				if err := fn(e); err != nil {
					return true, err
				}
				if e.Name == "end" {
					return true, nil
				}
			}
			e, data = Event{}, nil
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event:"):
			e.Name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "id:"):
			e.ID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if err := sc.Err(); err != nil {
		return false, err
	}
	return false, io.ErrUnexpectedEOF
}
