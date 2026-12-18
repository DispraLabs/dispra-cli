package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientRefusesInsecureURL(t *testing.T) {
	if _, err := New("http://api.example.com"); err == nil {
		t.Error("http remote allowed")
	}
	for _, u := range []string{"http://localhost:8080", "http://127.0.0.1:1", "http://[::1]:1", "https://api.example.com"} {
		if _, err := New(u); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
}

func TestOriginNormalised(t *testing.T) {
	if got := Origin("https://API.dispralabs.com/v1"); got != "https://api.dispralabs.com" {
		t.Error(got)
	}
}

func TestClientSendsUserAgent(t *testing.T) {
	var ua, auth string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua, auth = r.UserAgent(), r.Header.Get("Authorization")
		w.Write([]byte(`{"data":{"n":7}}`))
	}))
	defer s.Close()
	c, _ := New(s.URL)
	c.UserAgent = "dcloud/dev (agent=none; skill=none)"
	var out struct{ N int }
	if err := c.Do(context.Background(), "GET", "/x", nil, &out, "tok"); err != nil {
		t.Fatal(err)
	}
	if ua != c.UserAgent || auth != "Bearer tok" || out.N != 7 {
		t.Errorf("ua=%q auth=%q out=%v", ua, auth, out)
	}
}

func TestClientParsesErrorEnvelope(t *testing.T) {
	cases := []struct {
		name, body, code, msg string
		status                int
		retry                 time.Duration
	}{
		{"rate limit", `{"data":null,"code":"RATE_LIMITED","message":"slow","metadata":{"request_id":"r"}}`, "RATE_LIMITED", "slow", 429, 3 * time.Second},
		{"device poll", `{"data":null,"code":"AUTHORIZATION_PENDING","message":"Waiting.","metadata":{}}`, "AUTHORIZATION_PENDING", "Waiting.", 400, 0},
	}
	for _, c := range cases {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c.retry > 0 {
				w.Header().Set("Retry-After", "3")
			}
			w.WriteHeader(c.status)
			w.Write([]byte(c.body))
		}))
		cl, _ := New(s.URL)
		err := cl.Do(context.Background(), "POST", "/x", map[string]string{"a": "b"}, nil, "")
		s.Close()
		var e *Error
		if !errors.As(err, &e) || e.Status != c.status || e.Code != c.code || e.Message != c.msg || e.RetryAfter != c.retry {
			t.Errorf("%s: %#v", c.name, err)
		}
	}
}

func TestClientDoesNotFollowRedirect(t *testing.T) {
	seen := make(chan struct{}, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen <- struct{}{} }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	c, _ := New(source.URL)
	err := c.Do(context.Background(), "POST", "/", map[string]string{"refresh_token": "secret"}, nil, "token")
	var e *Error
	if !errors.As(err, &e) || e.Status != http.StatusTemporaryRedirect {
		t.Fatalf("got %v", err)
	}
	select {
	case <-seen:
		t.Fatal("redirect reached target")
	default:
	}
}

type pageOut struct {
	Items []int `json:"items"`
	Next  string
}

func (p *pageOut) SetMetadata(m Metadata) {
	if m.Pagination != nil {
		p.Next = m.Pagination.NextCursor
	}
}

func TestClientReadsTheResponseEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/page":
			w.Write([]byte(`{"data":{"items":[1,2]},"code":"ITEMS_LISTED","message":"Listed.","metadata":{"request_id":"req_1","pagination":{"next_cursor":"c2","has_more":true}}}`))
		case "/missing":
			w.WriteHeader(404)
			w.Write([]byte(`{"data":null,"code":"DEPLOYMENT_NOT_FOUND","message":"No such deployment.","metadata":{"request_id":"req_2"}}`))
		case "/invalid":
			w.WriteHeader(400)
			w.Write([]byte(`{"data":null,"code":"VALIDATION_FAILED","message":"m","metadata":{"request_id":"req_3","details":[{"field":"name"}]}}`))
		}
	}))
	defer srv.Close()
	c, _ := New(srv.URL)
	var p pageOut
	if err := c.Do(context.Background(), "GET", "/page", nil, &p, ""); err != nil || len(p.Items) != 2 || p.Next != "c2" {
		t.Fatalf("%v %+v", err, p)
	}
	var ae *Error
	err := c.Do(context.Background(), "GET", "/missing", nil, &p, "")
	if !errors.As(err, &ae) || ae.Status != 404 || ae.Code != "DEPLOYMENT_NOT_FOUND" || ae.Message != "No such deployment." || ae.RequestID != "req_2" || ae.Data != nil {
		t.Fatalf("%v %+v", err, ae)
	}
	err = c.Do(context.Background(), "GET", "/invalid", nil, nil, "")
	if !errors.As(err, &ae) || ae.Code != "VALIDATION_FAILED" || string(ae.Details) != `[{"field":"name"}]` {
		t.Fatalf("%v %+v", err, ae)
	}
}
