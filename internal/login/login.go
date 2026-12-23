// Package login runs the device-login flow and the whoami and logout commands.
package login

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/api"
	"github.com/DispraLabs/dispra-cli/internal/creds"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

type Options struct {
	NoBrowser     bool
	DeviceName    string
	ClientVersion string
	Agent         bool          // never prompt, never wait on a long poll
	Wait          time.Duration // agent mode, resuming a grant: how long to poll
	Dir           string        // holds pending.json and the lock
	Poll          time.Duration // overrides the server interval (tests)
}

func linkRefusal(p pending) out.Refusal {
	return out.Refusal{
		Status: "login_required", Code: "login_required",
		Message: "Open the link and allow this device.", Action: "open_link", ActionURL: p.Link,
		Extra: map[string]any{"user_code": p.UserCode, "expires_in": int(time.Until(p.ExpiresAt).Round(time.Second) / time.Second)},
	}
}

func loginRequired(msg string) out.Refusal {
	return out.Refusal{Status: "login_required", Code: "login_required", Message: msg, Action: "login"}
}

// Run starts (or resumes) a device grant and, unless agent mode says to hand
// the link back, polls until it ends. It returns the exit code.
func Run(ctx context.Context, p out.Printer, c api.Client, s creds.Store, o Options) int {
	origin := api.Origin(c.BaseURL)
	unlock, err := creds.LockDir(ctx, o.Dir)
	if err != nil {
		return p.Refuse(out.Refusal{Status: "refused", Code: "lock_failed", Message: err.Error()})
	}
	pg, resumed := loadPending(o.Dir, origin)
	if !resumed {
		d, err := startGrant(ctx, c, o)
		if err == nil {
			pg = pending{Origin: origin, DeviceCode: d.DeviceCode, UserCode: d.UserCode, Link: d.Link,
				ExpiresAt: time.Now().Add(time.Duration(d.ExpiresIn) * time.Second), Interval: d.Interval}
			err = savePending(o.Dir, pg)
		}
		if err != nil {
			unlock()
			return p.Refuse(out.Refusal{Status: "refused", Code: "login_start_failed", Message: err.Error()})
		}
	}
	unlock()

	if o.Agent && !resumed {
		return p.Refuse(linkRefusal(pg))
	}
	deadline := pg.ExpiresAt
	if o.Agent {
		deadline = minTime(deadline, time.Now().Add(o.Wait))
	}
	if !o.Agent { // a resumed agent run prints only its final answer line
		if p.JSON {
			p.Refuse(linkRefusal(pg)) // first line, before any poll; the exit code is ours to decide
		} else {
			p.Note("Sign in to Dispra Cloud in your browser:\n> Open: %s\n> Check that the page shows this code: %s", pg.Link, pg.UserCode)
		}
		if !o.NoBrowser {
			_ = openBrowser(pg.Link)
		}
	}
	return poll(ctx, p, c, s, o, pg, deadline)
}

type grant struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	Link       string `json:"verification_uri_complete"`
	Interval   int    `json:"interval"`
	ExpiresIn  int    `json:"expires_in"`
}

func startGrant(ctx context.Context, c api.Client, o Options) (grant, error) {
	var g grant
	err := c.Do(ctx, "POST", "/v1/auth/device/code", map[string]string{"device_name": o.DeviceName, "client_version": o.ClientVersion}, &g, "")
	return g, err
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func poll(ctx context.Context, p out.Printer, c api.Client, s creds.Store, o Options, pg pending, deadline time.Time) int {
	interval := time.Duration(pg.Interval) * time.Second
	if o.Poll > 0 {
		interval = o.Poll
	}
	if interval <= 0 {
		interval = 5 * time.Second
	}
	var sp *out.Spinner
	if !o.Agent {
		sp = p.Spin("Waiting for you to allow it in the browser")
	}
	defer sp.Stop()
	refuse := func(r out.Refusal) int {
		sp.Stop()
		return p.Refuse(r)
	}
	for {
		var t creds.Tokens
		err := c.Do(ctx, "POST", "/v1/auth/device/token", map[string]string{"device_code": pg.DeviceCode}, &t, "")
		wait := interval
		var ae *api.Error
		switch {
		case err == nil:
			sp.Stop()
			return finish(ctx, p, s, o, pg, t)
		case errors.As(err, &ae) && ae.Code == "SIGN_IN_DENIED":
			clearPending(o.Dir)
			return refuse(out.Refusal{Status: "refused", Code: "access_denied", Message: "Login was denied."})
		case errors.As(err, &ae) && ae.Code == "DEVICE_CODE_EXPIRED":
			clearPending(o.Dir)
			return refuse(loginRequired("The login link expired. Run `dcloud login` again."))
		case errors.As(err, &ae) && ae.Status == 429:
			if ae.RetryAfter > 0 {
				wait = ae.RetryAfter
			}
		case errors.As(err, &ae) && ae.Code == "AUTHORIZATION_PENDING":
		default:
			return refuse(out.Refusal{Status: "refused", Code: "login_poll_failed", Message: err.Error()})
		}
		if !time.Now().Before(deadline) {
			break
		}
		if !sleep(ctx, min(wait, time.Until(deadline)+time.Millisecond)) && ctx.Err() != nil {
			return refuse(out.Refusal{Status: "refused", Code: "interrupted", Message: "Interrupted."})
		}
	}
	if o.Agent && time.Now().Before(pg.ExpiresAt) { // still pending: hand the same link back
		return refuse(linkRefusal(pg))
	}
	clearPending(o.Dir)
	return refuse(loginRequired("The login link expired. Run `dcloud login` again."))
}

func finish(ctx context.Context, p out.Printer, s creds.Store, o Options, pg pending, t creds.Tokens) int {
	unlock, err := creds.LockDir(ctx, o.Dir)
	if err != nil {
		return p.Refuse(out.Refusal{Status: "refused", Code: "lock_failed", Message: err.Error()})
	}
	defer unlock()
	clearPending(o.Dir) // the device code is spent whatever Save does
	if err := s.Save(pg.Origin, t.Credential()); err != nil {
		code := "save_failed"
		if errors.Is(err, creds.ErrKeychainUnavailable) {
			code = "keychain_unavailable"
		}
		return p.Refuse(out.Refusal{Status: "refused", Code: code, Message: err.Error()})
	}
	_, rcap := creds.Claims(t.AccessToken)
	if p.JSON {
		p.Result(map[string]any{"status": "ok", "user": map[string]any{"id": t.User["id"], "email": t.User["email"], "name": t.User["name"]}, "org": map[string]any{"id": t.Workspace["id"], "name": t.Workspace["name"]}, "role_cap": rcap})
		return 0
	}
	p.Done("Signed in to Dispra Cloud as %s, with %s access.", person(t.User), title(rcap))
	return 0
}

// person is who signed in, for people: the name with the username, or whichever of name, username and email there is.
func person(u map[string]any) string {
	name, username := text(u["name"]), text(u["username"])
	switch {
	case name != "" && username != "":
		return name + " (" + username + ")"
	case name != "":
		return name
	case username != "":
		return username
	}
	return text(u["email"])
}

func text(v any) string { s, _ := v.(string); return s }

// title is a role for people: developer is Developer.
func title(role string) string {
	if role == "" {
		return "Viewer"
	}
	return strings.ToUpper(role[:1]) + role[1:]
}

// openBrowser uses the OS opener; the URL is a single argument, never via a shell.
var openBrowser = func(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	}
	return exec.Command("xdg-open", url).Start()
}
