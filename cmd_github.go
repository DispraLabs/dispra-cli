package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/api"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

// A GitHub repository deploys on push once the Dispra Cloud app can read it on GitHub, and only GitHub's own pages can allow that. So the
// terminal asks the API for a connection, opens its dashboard page in the browser, and reads it until the repository can be read.

// connection is where connecting GitHub stands (GET /orgs/{org}/github/connections/{id}).
type connection struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Reason     string `json:"reason"`
	Repo       string `json:"repo"`
	URL        string `json:"url"`
	ExpiresAt  string `json:"expires_at"`
	ExpiresInS int    `json:"expires_in_s"`
	New        bool   `json:"new"`
}

type missingRepo struct {
	Service string `json:"service"`
	Repo    string `json:"repo"`
}

const connectAgentWait = 90 * time.Second

// connectPoll is how often a connection is read (tests shorten it).
var connectPoll = 3 * time.Second

func githubFlags(fs *flag.FlagSet) func(Env, []string) int {
	noBrowser := fs.Bool("no-browser", false, "connect: print the link without opening a browser")
	wait := fs.Duration("wait", connectAgentWait, "connect, agent mode: how long to wait for a connection already started")
	return func(env Env, args []string) int {
		usage := refusal("usage", "usage: dcloud github | dcloud github connect [owner/repo] [--no-browser]")
		connect := arg(args, 0) == "connect"
		if (len(args) > 0 && !connect) || len(args) > 2 {
			return env.P.Refuse(usage)
		}
		a, err := open(env)
		if err != nil {
			return exit(err)
		}
		defer a.close()
		if a.key {
			return exit(a.refuse("sign_in_required", "A developer key can't reach the workspace's GitHub connection. Run `dcloud login` on your computer (without DCLOUD_TOKEN), or use the dashboard: "+a.appURL()))
		}
		if !connect {
			return exit(a.githubRepos())
		}
		repo := ""
		if arg(args, 1) != "" {
			if repo = githubRepo(args[1]); repo == "" {
				return env.P.Refuse(refusal("invalid_repo", "Write the repository as owner/repo, such as acme/web."))
			}
		} else if remote := gitOrigin(); remote != "" {
			if repo = githubRepo(remote); repo == "" {
				a.say("This folder's origin isn't on GitHub: connecting your GitHub account.")
			}
		}
		c, err := a.connectGitHub(repo, !*noBrowser, *wait, nil)
		if err != nil {
			return exit(err)
		}
		if a.JSON {
			a.P.Result(map[string]any{"status": "ok", "repo": c.Repo, "connection": c.ID})
		}
		return 0
	}
}

type listedRepo struct {
	RepoID        string `json:"repo_id"`
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
	PushedAt      string `json:"pushed_at"`
}

// githubRepoList is every repository the workspace's GitHub connection can read.
func (a *App) githubRepoList() ([]listedRepo, error) {
	var res struct {
		Repositories []listedRepo `json:"repositories"`
	}
	if err := a.workspace(); err != nil {
		return nil, err
	}
	err := a.get("/orgs/"+esc(a.org)+"/github/repos", &res)
	return res.Repositories, err
}

func (a *App) githubRepos() error {
	var res struct {
		Repositories []listedRepo `json:"repositories"`
	}
	var err error
	if res.Repositories, err = a.githubRepoList(); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(res)
		return nil
	}
	if len(res.Repositories) == 0 {
		a.say("No GitHub repository is connected yet.\n> Connect one: dcloud github connect [owner/repo]")
		return nil
	}
	rows := make([][]string, 0, len(res.Repositories))
	for _, r := range res.Repositories {
		rows = append(rows, []string{r.FullName, dash(r.DefaultBranch), map[bool]string{true: "private", false: "public"}[r.Private]})
	}
	a.table([]string{"REPOSITORY", "BRANCH", "VISIBILITY"}, rows)
	return nil
}

func (a *App) appURL() string {
	return strings.TrimRight(firstNonEmpty(a.Getenv("DCLOUD_APP_URL"), defaultApp), "/")
}

// onDashboard: the link is a page of the Dispra dashboard. Nothing else the API answers is opened in a browser or shown as the page to open.
func (a *App) onDashboard(link string) bool {
	u, err := url.Parse(link)
	b, berr := url.Parse(a.appURL())
	return err == nil && berr == nil && u.User == nil && u.Scheme == b.Scheme && strings.EqualFold(u.Host, b.Host) && (u.Scheme == "https" || b.Hostname() == "localhost" || b.Hostname() == "127.0.0.1")
}

// connectGitHub connects repo ("": any GitHub account) and returns once the Dispra Cloud app can read it. With nobody to wait for (agent mode) the
// first run hands the link back (exit 2) and a later one waits for the same connection, as dcloud login does. extra goes into the refusals.
func (a *App) connectGitHub(repo string, browser bool, agentWait time.Duration, extra map[string]any) (connection, error) {
	var c connection
	host, _ := os.Hostname()
	base := "/orgs/" + esc(a.org) + "/github/connections"
	if err := a.do("POST", base, map[string]any{"repo": repo, "source": "cli", "device_name": host}, &c); err != nil {
		return c, err
	}
	what := firstNonEmpty(repo, "your GitHub account")
	if c.Status == "connected" {
		a.done("%s is connected to Dispra Cloud.", what)
		return c, nil
	}
	if !a.onDashboard(c.URL) {
		return c, a.refuse("bad_link", "The API answered a link that isn't on "+a.appURL()+". Update dcloud (dcloud upgrade), or connect GitHub on the dashboard.")
	}
	link := func(msg string) out.Refusal {
		r := out.Refusal{Status: "action_required", Code: "github_not_connected", Message: msg, Action: "open_link", ActionURL: c.URL,
			Extra: map[string]any{"connection": c.ID, "connection_status": c.Status, "repo": repo, "expires_in": c.ExpiresInS}}
		for k, v := range extra {
			r.Extra[k] = v
		}
		return r
	}
	ask := "Open the link and connect " + what + " on GitHub, then run the command again."
	deadline := time.Now().Add(agentWait)
	switch {
	case a.AgentMode && c.New:
		return c, fail(a.P.Refuse(link(ask)))
	case a.AgentMode:
	case a.JSON:
		a.P.Refuse(link(ask)) // the first line, before the wait; how it ended is the last
	default:
		a.say("Connect %s in your browser:\n> %s", what, c.URL)
	}
	if browser && !a.AgentMode && a.Getenv("SSH_CONNECTION") == "" { // over SSH a browser would open on the other machine
		_ = openURL(c.URL)
	}
	wait := "Waiting for GitHub… (Ctrl+C stops waiting; the link works for 15 minutes)"
	var sp *out.Spinner
	if !a.AgentMode {
		if sp = a.spin("%s", wait); sp == nil {
			a.say("%s", wait)
		}
	}
	defer func() { sp.Stop() }()
	shown, failures := c.Status, 0
	approval := func() error {
		r := link("GitHub asked the organisation's owner to approve the Dispra Cloud app. Once they have, open the link and continue, then run the command again.")
		r.Code = "github_awaiting_approval"
		sp.Stop()
		return fail(a.P.Refuse(r))
	}
	asked := c.Status == "awaiting_approval" // on an earlier run: the owner may have approved since, so the browser goes on
	for {
		if a.AgentMode && !time.Now().Before(deadline) {
			if c.Status == "awaiting_approval" {
				return c, approval()
			}
			return c, fail(a.P.Refuse(link(ask)))
		}
		select {
		case <-a.ctx.Done():
			return c, a.apiFail(context.Canceled)
		case <-time.After(connectPoll):
		}
		var now connection
		if err := a.cl.Get(a.ctx, base+"/"+esc(c.ID), &now); err != nil {
			var ae *api.Error
			if failures++; errors.As(err, &ae) || a.ctx.Err() != nil || failures > 5 {
				return c, a.apiFail(err)
			}
			continue // the network blinked
		}
		failures, now.URL, c = 0, c.URL, now
		switch c.Status {
		case "connected":
			sp.Stop()
			a.done("%s is connected to Dispra Cloud.", what)
			return c, nil
		case "failed":
			msg := "GitHub could not be connected (" + firstNonEmpty(c.Reason, "unknown reason") + ")."
			if c.Reason == "conflict" {
				msg = "That GitHub account is already connected to another Dispra workspace. Disconnect it there first, or deploy from that workspace."
			}
			return c, a.refuse("github_connect_failed", msg)
		case "cancelled":
			return c, a.refuse("cancelled", "The connection was cancelled.")
		case "expired":
			return c, a.refuse("github_connect_expired", "Nobody finished connecting in time. Run the command again for a new link.")
		case "awaiting_approval":
			if !asked {
				return c, approval()
			}
		default:
			asked = false
		}
		if c.Status != shown {
			sp.Stop()
			switch c.Status {
			case "needs_install":
				a.say("The Dispra Cloud app isn't installed on that GitHub account yet: go on in the browser.")
			case "needs_repo":
				a.say("The app is installed but can't read %s yet: add the repository in the browser.", what)
			}
			if shown = c.Status; !a.AgentMode {
				sp = a.spin("%s", wait)
			}
		}
	}
}

// connectMissing connects the repositories a plan leaves out, then plans again (their services are in the new plan). A person at a terminal is
// asked for each, and may say no: the plan then stays without them. In agent mode or with --json, plan only lists them (missing_repos), and
// apply hands back the link of the first one before anything is applied. --yes applies without them, and so does a developer key, which can't
// connect GitHub.
func (a *App) connectMissing(cfg json.RawMessage, p configPlan, prune, applying bool) (configPlan, error) {
	asked := map[string]bool{}
	for {
		var next missingRepo
		for _, m := range p.MissingRepos {
			if !asked[strings.ToLower(m.Repo)] {
				next = m
				break
			}
		}
		noOne := a.AgentMode || a.JSON
		if next.Repo == "" || a.key || a.Yes || (noOne && !applying) {
			return p, nil
		}
		asked[strings.ToLower(next.Repo)] = true
		var extra map[string]any
		if noOne {
			extra = map[string]any{"plan": p, "hint": "--yes applies the plan without the services in missing_repos"}
		} else {
			a.say("%s isn't connected to Dispra Cloud, so %s can't be deployed from it.", next.Repo, next.Service)
			if !a.askYes("Connect it now?") {
				continue
			}
		}
		if _, err := a.connectGitHub(next.Repo, true, connectAgentWait, extra); err != nil {
			return p, err
		}
		var err error
		if p, err = a.plan(cfg, prune); err != nil {
			return p, err
		}
	}
}

var githubName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

// githubRepo is the owner/name in owner/name or in a GitHub address (https, ssh, git@github.com:owner/name.git); "" when it is neither.
func githubRepo(s string) string {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "git@github.com:"); ok {
		s = rest
	} else if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || !(strings.EqualFold(u.Hostname(), "github.com") || strings.EqualFold(u.Hostname(), "www.github.com") || strings.EqualFold(u.Hostname(), "ssh.github.com")) {
			return ""
		}
		s = strings.TrimPrefix(u.Path, "/")
	}
	s = strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")
	if !githubName.MatchString(s) {
		return ""
	}
	return s
}

// gitOrigin is the address of the repository's origin remote, "" when there is none (or no git).
func gitOrigin() string { return git("remote", "get-url", "origin") }

func git(args ...string) string {
	b, err := exec.Command("git", args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
