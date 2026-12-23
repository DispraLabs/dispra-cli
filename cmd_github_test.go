package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/DispraLabs/dispra-cli/internal/creds"
)

func TestGitHubRepoNames(t *testing.T) {
	for in, want := range map[string]string{
		"acme/web": "acme/web", "https://github.com/acme/web.git": "acme/web", "https://github.com/acme/web/": "acme/web", "git@github.com:acme/web.git": "acme/web",
		"ssh://git@github.com/acme/web.git": "acme/web", "https://token@github.com/acme/my.app": "acme/my.app",
		"https://gitlab.com/acme/web": "", "git@gitlab.com:acme/web.git": "", "acme": "", "acme/web/tree": "", "../web": "", "https://github.com.evil.test/acme/web": "",
	} {
		if got := githubRepo(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

// person runs the CLI as a signed-in person of workspace ws_1 (tty: at a terminal), with the browser replaced by opened.
type person struct {
	f      *fakeAPI
	env    map[string]string
	opened []string
}

func newPerson(t *testing.T, f *fakeAPI) *person {
	t.Helper()
	keyring.MockInit()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	cfg, _ := os.UserConfigDir()
	s, err := creds.Open(filepath.Join(cfg, "dcloud"), creds.System)
	if err == nil {
		err = s.Save(f.URL, creds.Credential{AccessToken: "dsp_test", RefreshToken: "r", AccessExpiresAt: time.Now().Add(time.Hour), OrgID: "ws_1"})
	}
	if err != nil {
		t.Fatal(err)
	}
	p := &person{f: f, env: map[string]string{"DCLOUD_API_URL": f.URL, "DCLOUD_NO_UPDATE_CHECK": "1"}}
	oldOpen, oldPoll := openURL, connectPoll
	openURL, connectPoll = func(u string) error { p.opened = append(p.opened, u); return nil }, time.Millisecond
	t.Cleanup(func() { openURL, connectPoll = oldOpen, oldPoll })
	return p
}

func (p *person) dcloud(tty bool, stdin string, args ...string) (int, string, string) {
	var o, e bytes.Buffer
	code := runWith(append([]string{"--project", "prj_1", "--env", "production"}, args...), &o, &e, strings.NewReader(stdin), func(k string) string { return p.env[k] }, tty)
	return code, o.String(), e.String()
}

const (
	connBase = "/v1/cloud/orgs/ws_1/github/connections"
	connPage = "https://cloud.dispralabs.com/w/ws_1/github/connect/ghc_1"
)

func conn(status, reason string, isNew bool) map[string]any {
	return map[string]any{"id": "ghc_1", "status": status, "reason": reason, "repo": "acme/web", "url": connPage, "expires_in_s": 900, "new": isNew}
}

// steps answers each read of the connection with the next status, the last one for good.
func (f *fakeAPI) steps(statuses ...string) {
	f.on("GET "+connBase+"/ghc_1", func(*http.Request) (int, any) {
		s := statuses[0]
		if len(statuses) > 1 {
			statuses = statuses[1:]
		}
		s, reason, _ := strings.Cut(s, ":")
		return 200, conn(s, reason, false)
	})
}

func jsonLines(t *testing.T, s string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("not JSON: %q", l)
		}
		out = append(out, m)
	}
	return out
}

func TestGitHubConnectAtATerminal(t *testing.T) {
	f := newFakeAPI(t)
	p := newPerson(t, f)
	f.on("POST "+connBase, conn("waiting", "", true))
	f.steps("waiting", "at_github", "needs_repo", "connected")
	code, _, errOut := p.dcloud(true, "", "github", "connect", "https://github.com/acme/web")
	if code != 0 || len(p.opened) != 1 || p.opened[0] != connPage {
		t.Fatalf("exit %d opened %v: %s", code, p.opened, errOut)
	}
	if b := f.body(t, "POST "+connBase, 0); b["repo"] != "acme/web" || b["source"] != "cli" {
		t.Fatalf("body %v", b)
	}
	for _, want := range []string{connPage, "can't read acme/web yet", "acme/web is connected"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("no %q in %s", want, errOut)
		}
	}
	// --no-browser, and a terminal over SSH, print the link only
	p.opened = nil
	f.steps("connected")
	p.dcloud(true, "", "github", "connect", "acme/web", "--no-browser")
	p.env["SSH_CONNECTION"] = "1 2 3 4"
	p.dcloud(true, "", "github", "connect", "acme/web")
	if len(p.opened) != 0 {
		t.Fatalf("a browser opened: %v", p.opened)
	}
}

func TestGitHubConnectEndings(t *testing.T) {
	for status, want := range map[string]struct {
		exit int
		code string
	}{"failed:conflict": {1, "GITHUB_CONNECT_FAILED"}, "expired": {1, "GITHUB_CONNECT_EXPIRED"}, "cancelled": {1, "CANCELLED"}, "awaiting_approval": {2, "GITHUB_AWAITING_APPROVAL"}} {
		f := newFakeAPI(t)
		p := newPerson(t, f)
		f.on("POST "+connBase, conn("waiting", "", true))
		f.steps("at_github", status)
		code, o, _ := p.dcloud(true, "", "--json", "github", "connect", "acme/web")
		l := jsonLines(t, o)
		if code != want.exit || len(l) != 2 || l[0]["code"] != "GITHUB_NOT_CONNECTED" || l[0]["action_url"] != connPage || l[1]["code"] != want.code {
			t.Errorf("%s: exit %d %v", status, code, l)
		}
	}
}

// Run again after an owner was asked, the browser goes on (they may have approved), instead of the command ending where it did before.
func TestGitHubConnectAfterApproval(t *testing.T) {
	f := newFakeAPI(t)
	p := newPerson(t, f)
	f.on("POST "+connBase, conn("awaiting_approval", "", false))
	f.steps("awaiting_approval", "at_github", "connected")
	if code, _, e := p.dcloud(true, "", "github", "connect", "acme/web"); code != 0 || len(p.opened) != 1 {
		t.Fatalf("exit %d opened %v %s", code, p.opened, e)
	}
	f.steps("awaiting_approval")
	code, o, _ := p.dcloud(false, "", "--json", "github", "connect", "acme/web", "--wait", "5ms")
	if l := jsonLines(t, o); code != 2 || l[0]["code"] != "GITHUB_AWAITING_APPROVAL" || l[0]["action_url"] != connPage {
		t.Fatalf("agent: %d %v", code, l)
	}
}

// A link that isn't on the dashboard is neither opened nor shown.
func TestGitHubConnectOpensOnlyTheDashboard(t *testing.T) {
	for _, bad := range []string{"https://cloud.dispralabs.com.evil.test/x", "http://cloud.dispralabs.com/x", "file:///etc/passwd", "https://user@cloud.dispralabs.com/x"} {
		f := newFakeAPI(t)
		p := newPerson(t, f)
		c := conn("waiting", "", true)
		c["url"] = bad
		f.on("POST "+connBase, c)
		code, o, e := p.dcloud(true, "", "github", "connect", "acme/web")
		if code != 1 || len(p.opened) != 0 || strings.Contains(o+e, bad) {
			t.Errorf("%s: exit %d opened %v %s", bad, code, p.opened, e)
		}
	}
}

// An agent gets the link back at once; run again, it waits for the same connection and goes on.
func TestGitHubConnectInAgentMode(t *testing.T) {
	f := newFakeAPI(t)
	p := newPerson(t, f)
	f.on("POST "+connBase, conn("waiting", "", true))
	code, o, _ := p.dcloud(false, "", "--json", "github", "connect", "acme/web")
	if l := jsonLines(t, o); code != 2 || len(l) != 1 || l[0]["code"] != "GITHUB_NOT_CONNECTED" || l[0]["status"] != "action_required" || l[0]["action"] != "open_link" || l[0]["action_url"] != connPage {
		t.Fatalf("first: %d %v", code, o)
	}
	if len(f.called("GET "+connBase)) != 0 || len(p.opened) != 0 {
		t.Fatal("an agent's first run waited, or opened a browser")
	}
	f.on("POST "+connBase, conn("at_github", "", false))
	f.steps("at_github", "connected")
	if code, o, _ = p.dcloud(false, "", "--json", "github", "connect", "acme/web"); code != 0 || jsonLines(t, o)[0]["status"] != "ok" {
		t.Fatalf("second: %d %s", code, o)
	}
	f.steps("at_github")
	if code, o, _ = p.dcloud(false, "", "--json", "github", "connect", "acme/web", "--wait", "5ms"); code != 2 || jsonLines(t, o)[0]["action_url"] != connPage {
		t.Fatalf("still pending: %d %s", code, o)
	}
}

func TestGitHubNeedsASignIn(t *testing.T) {
	f := newFakeAPI(t)
	if code, o, _ := f.dcloud(t, "--json", "github", "connect", "acme/web"); code != 1 || jsonLines(t, o)[0]["code"] != "SIGN_IN_REQUIRED" || len(f.calls) != 0 {
		t.Fatalf("%d %s", code, o)
	}
}

func TestGitHubListAndOrigin(t *testing.T) {
	f := newFakeAPI(t)
	p := newPerson(t, f)
	f.on("GET /v1/cloud/orgs/ws_1/github/repos", map[string]any{"repositories": []any{map[string]any{"full_name": "acme/web", "default_branch": "main", "private": true}}})
	if code, o, _ := p.dcloud(true, "", "github"); code != 0 || !strings.Contains(o, "acme/web") || !strings.Contains(o, "private") {
		t.Fatalf("%d %s", code, o)
	}
	dir := t.TempDir()
	for _, a := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "git@github.com:acme/web.git"}} {
		if err := exec.Command("git", append([]string{"-C", dir}, a...)...).Run(); err != nil {
			t.Skip("no git")
		}
	}
	t.Chdir(dir)
	f.on("POST "+connBase, conn("connected", "", true))
	if code, _, e := p.dcloud(true, "", "github", "connect"); code != 0 || f.body(t, "POST "+connBase, 0)["repo"] != "acme/web" || len(p.opened) != 0 {
		t.Fatalf("%d %s", code, e)
	}
}

const planPath = "/v1/cloud/environments/env_1/config/plan"

// planFile is a dcloud.yaml with one GitHub service; the fake plans it as missing its repository until connected answers true.
func planFile(t *testing.T, f *fakeAPI, connected func() bool) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "dcloud.yaml")
	if err := os.WriteFile(file, []byte("services:\n  web:\n    source: { repo: acme/web, branch: main }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.on("POST "+planPath, func(*http.Request) (int, any) {
		if connected() {
			return 200, map[string]any{"plan_hash": "pln_2", "changes": []any{map[string]any{"action": "create", "kind": "service", "target": "web"}}, "unmanaged": []any{}, "warnings": []any{}, "missing_repos": []any{}}
		}
		return 200, map[string]any{"plan_hash": "pln_1", "changes": []any{map[string]any{"action": "set", "kind": "variable", "target": "A"}}, "unmanaged": []any{},
			"warnings": []any{"services.web.source.repo: can't see acme/web"}, "missing_repos": []any{map[string]any{"service": "web", "repo": "acme/web"}}}
	})
	f.on("POST /v1/cloud/environments/env_1/config/apply", map[string]any{"plan_hash": "x", "applied": []any{}, "deployments": []any{}, "unmanaged": []any{}, "warnings": []any{}})
	return file
}

func (f *fakeAPI) appliedHash(t *testing.T) any {
	return f.body(t, "POST /v1/cloud/environments/env_1/config/apply", 0)["plan_hash"]
}

func TestApplyConnectsGitHubThenPlansAgain(t *testing.T) {
	f := newFakeAPI(t)
	p := newPerson(t, f)
	file := planFile(t, f, func() bool { return len(f.called("GET "+connBase)) > 0 })
	f.on("POST "+connBase, conn("waiting", "", true))
	f.steps("connected")
	code, o, e := p.dcloud(true, "\ny\n", "apply", "-f", file)
	if code != 0 || len(p.opened) != 1 || !strings.Contains(o, "create service web") || f.appliedHash(t) != "pln_2" {
		t.Fatalf("exit %d opened %v\n%s\n%s", code, p.opened, o, e)
	}
}

func TestApplyWithoutConnecting(t *testing.T) {
	never := func() bool { return false }
	// a person says no: the plan goes on without the service
	f := newFakeAPI(t)
	p := newPerson(t, f)
	if code, o, _ := p.dcloud(true, "n\ny\n", "apply", "-f", planFile(t, f, never)); code != 0 || f.appliedHash(t) != "pln_1" || !strings.Contains(o, "warning: ") {
		t.Fatalf("no: %d %s", code, o)
	}
	// --yes doesn't wait for a browser
	f = newFakeAPI(t)
	p = newPerson(t, f)
	if code, _, _ := p.dcloud(true, "", "--yes", "apply", "-f", planFile(t, f, never)); code != 0 || len(f.called("POST "+connBase)) != 0 || f.appliedHash(t) != "pln_1" {
		t.Fatal("--yes")
	}
	// a developer key applies what it can
	f = newFakeAPI(t)
	file := planFile(t, f, never)
	if code, _, _ := f.dcloud(t, "--yes", "apply", "-f", file); code != 0 || f.appliedHash(t) != "pln_1" {
		t.Fatal("a key")
	}
	if code, o, _ := f.dcloud(t, "--json", "apply", "-f", file); code != 2 || jsonLines(t, o)[0]["code"] != "CONFIRMATION_REQUIRED" {
		t.Fatalf("a key without --yes: %d %s", code, o)
	}
}

func TestApplyInAgentModeHandsBackTheLink(t *testing.T) {
	f := newFakeAPI(t)
	p := newPerson(t, f)
	file := planFile(t, f, func() bool { return len(f.called("GET "+connBase)) > 0 })
	f.on("POST "+connBase, conn("waiting", "", true))
	code, o, _ := p.dcloud(false, "", "--json", "plan", "-f", file)
	if l := jsonLines(t, o); code != 0 || len(l[0]["missing_repos"].([]any)) != 1 || len(f.called("POST "+connBase)) != 0 {
		t.Fatalf("plan: %d %s", code, o)
	}
	code, o, _ = p.dcloud(false, "", "--json", "apply", "-f", file)
	if l := jsonLines(t, o); code != 2 || l[0]["code"] != "GITHUB_NOT_CONNECTED" || l[0]["plan"].(map[string]any)["plan_hash"] != "pln_1" || len(f.called("POST /v1/cloud/environments/env_1/config/apply")) != 0 {
		t.Fatalf("apply: %d %s", code, o)
	}
	// connected: the same command goes on to the new plan, which still needs a yes
	f.on("POST "+connBase, conn("at_github", "", false))
	f.steps("connected")
	code, o, _ = p.dcloud(false, "", "--json", "apply", "-f", file)
	if l := jsonLines(t, o); code != 2 || l[0]["code"] != "CONFIRMATION_REQUIRED" || l[0]["plan"].(map[string]any)["plan_hash"] != "pln_2" {
		t.Fatalf("again: %d %s", code, o)
	}
}
