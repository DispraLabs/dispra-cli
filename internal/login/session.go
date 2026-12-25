package login

import (
	"context"
	"errors"

	"github.com/DispraLabs/dispra-cli/internal/api"
	"github.com/DispraLabs/dispra-cli/internal/creds"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

// caps are the levels a sign-in can be limited to.
var caps = map[string]bool{"viewer": true, "developer": true, "admin": true}

func notSignedIn(p out.Printer, msg string) int {
	return p.Refuse(loginRequired(msg))
}

// roleGrant is a role and what it allows.
type roleGrant struct {
	Role        string   `json:"role"` // a default role, member, or a custom role's id
	Name        string   `json:"role_name"`
	Permissions []string `json:"permissions"`
}

type projectGrant struct {
	roleGrant
	Environments map[string]roleGrant `json:"environments,omitempty"` // for someone with a role in some environments only
}

// me is the server's answer to who the sign-in is: Access is what the person may do in the sign-in's workspace, as far as this sign-in
// goes; nil when they are no longer in it.
type me struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Email  string `json:"email"`
	Ident  string `json:"org_identifier"` // the workspace's name in its address (/w/acme)
	Access *struct {
		roleGrant
		Projects map[string]projectGrant `json:"projects"`
	} `json:"access"`
}

// Whoami asks the server who the stored credential is now (it does not trust
// a cached profile). A 401 triggers one refresh and one retry.
func Whoami(ctx context.Context, p out.Printer, c api.Client, s creds.Store) int {
	tok, err := creds.Bearer(ctx, s, c)
	if err != nil {
		return sessionErr(p, err)
	}
	cr, err := s.Load(api.Origin(c.BaseURL))
	if err != nil {
		return sessionErr(p, err)
	}
	var m me
	err = c.Do(ctx, "GET", "/v1/cloud/me", nil, &m, tok)
	var ae *api.Error
	if errors.As(err, &ae) && ae.Status == 401 {
		if tok, err = creds.Refresh(ctx, s, c, tok); err != nil {
			return sessionErr(p, err)
		}
		err = c.Do(ctx, "GET", "/v1/cloud/me", nil, &m, tok)
	}
	if err != nil {
		return p.Refuse(out.Refusal{Status: "refused", Code: "whoami_failed", Message: err.Error()})
	}
	if m.Access == nil {
		return p.Refuse(out.Refusal{Status: "refused", Code: "member_not_found", Message: "This login is not a member of its workspace."})
	}
	_, rcap := creds.Claims(tok)
	eff := rcap
	if !caps[eff] {
		eff = "viewer"
	}
	if !p.JSON {
		ws := m.Ident
		if ws == "" { // an API that doesn't tell it yet
			ws = cr.OrgID
		}
		p.Card(m.Name, []out.Field{{Name: "Email", Value: m.Email}, {Name: "User ID", Value: m.UserID}, {Name: "Workspace ID", Value: ws}, {Name: "Workspace role", Value: m.Access.Name}, {Name: "This sign-in", Value: title(eff) + " access"}})
		return 0
	}
	orgRole := "member"
	if m.Access.Role == "owner" {
		orgRole = "owner"
	}
	p.Result(map[string]any{"status": "ok",
		"user": map[string]string{"id": m.UserID, "name": m.Name, "email": m.Email},
		"org":  map[string]string{"id": cr.OrgID, "identifier": m.Ident}, "org_role": orgRole, "role_cap": rcap, "effective_role": eff,
		"access": m.Access})
	return 0
}

func sessionErr(p out.Printer, err error) int {
	switch {
	case errors.Is(err, creds.ErrLoginRequired):
		return notSignedIn(p, "Not signed in. Run `dcloud login`.")
	case errors.Is(err, creds.ErrKeychainUnavailable):
		return p.Refuse(out.Refusal{Status: "refused", Code: "keychain_unavailable", Message: err.Error()})
	}
	return p.Refuse(out.Refusal{Status: "refused", Code: "session_failed", Message: err.Error()})
}

// Logout removes the local credential (both backends) and any pending grant,
// then asks the server to revoke the session; "revoked" says whether it did.
func Logout(ctx context.Context, p out.Printer, c api.Client, s creds.Store, dir string) int {
	unlock, err := creds.LockDir(ctx, dir)
	if err != nil {
		return p.Refuse(out.Refusal{Status: "refused", Code: "lock_failed", Message: err.Error()})
	}
	defer unlock()
	origin := api.Origin(c.BaseURL)
	cr, err := s.Load(origin)
	if err != nil && !errors.Is(err, creds.ErrNotFound) && !errors.Is(err, creds.ErrKeychainUnavailable) {
		return sessionErr(p, err)
	}
	if err := s.Delete(origin); err != nil {
		return sessionErr(p, err)
	}
	clearPending(dir)
	say := func(revoked bool, msg string) int {
		if p.JSON {
			p.Result(map[string]any{"status": "ok", "revoked": revoked, "message": msg})
		} else {
			p.Done("%s", msg)
		}
		return 0
	}
	if cr.RefreshToken == "" {
		return say(false, "Not signed in.")
	}
	if c.Do(ctx, "POST", "/v1/auth/signout", map[string]string{"refresh_token": cr.RefreshToken}, nil, "") == nil {
		return say(true, "Signed out.")
	}
	return say(false, "Signed out on this device. The server could not be reached, so the session stays listed until it expires or you remove it in the dashboard.")
}
