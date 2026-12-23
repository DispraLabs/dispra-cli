package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"

	"github.com/DispraLabs/dispra-cli/internal/api"
	"github.com/DispraLabs/dispra-cli/internal/cloud"
	"github.com/DispraLabs/dispra-cli/internal/creds"
	"github.com/DispraLabs/dispra-cli/internal/link"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

// App is a command's working state: the API client, and (once resolved) the project and environment it works in.
type App struct {
	Env
	ctx    context.Context
	cl     *cloud.Client
	key    bool   // signed in with DCLOUD_TOKEN (a project key)
	org    string // a CLI session's workspace
	prj    string
	env    string
	envNm  string
	prjNm  string
	cancel func()
	in     *bufio.Reader
}

// fail is a refusal already printed: its exit code.
type fail int

func (f fail) Error() string { return fmt.Sprintf("exit %d", int(f)) }

// open builds the client: a project key (DCLOUD_TOKEN) against the developer API, or this device's sign-in against the API.
func open(env Env) (*App, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	a := &App{Env: env, ctx: ctx, cancel: stop}
	if tok := strings.TrimSpace(env.Getenv("DCLOUD_TOKEN")); tok != "" {
		base := firstNonEmpty(env.Getenv("DCLOUD_DEVAPI_URL"), defaultDevAPI)
		c, err := api.New(base)
		if err != nil {
			return nil, a.refuse("bad_api_url", err.Error())
		}
		c = env.withRun(c)
		a.key = true
		a.cl = &cloud.Client{API: c, Key: true, Bearer: func(context.Context, string) (string, error) { return tok, nil }}
		return a, nil
	}
	c, s, _, exit, ok := session(env)
	if !ok {
		return nil, fail(exit)
	}
	cr, err := s.Load(api.Origin(c.BaseURL))
	if err != nil && !errors.Is(err, creds.ErrNotFound) {
		return nil, a.refuse("session_failed", err.Error())
	}
	if errors.Is(err, creds.ErrNotFound) {
		return nil, fail(env.P.Refuse(out.Refusal{Status: "login_required", Code: "login_required",
			Message: "Not signed in. Run `dcloud login` (or set DCLOUD_TOKEN to a project key in CI).", Action: "login"}))
	}
	a.org = cr.OrgID
	a.cl = &cloud.Client{API: c, Bearer: func(ctx context.Context, rejected string) (string, error) {
		if rejected == "" {
			return creds.Bearer(ctx, s, c)
		}
		return creds.Refresh(ctx, s, c, rejected)
	}}
	return a, nil
}

func (a *App) close() {
	if a != nil && a.cancel != nil {
		a.cancel()
	}
}

func (a *App) refuse(code, msg string) error {
	return fail(a.P.Refuse(out.Refusal{Status: "refused", Code: code, Message: msg}))
}

// apiFail prints an API error as a refusal (its code and the server's words).
func (a *App) apiFail(err error) error {
	var f fail
	if errors.As(err, &f) {
		return f
	}
	var ae *api.Error
	switch {
	case errors.Is(err, creds.ErrLoginRequired):
		return fail(a.P.Refuse(out.Refusal{Status: "login_required", Code: "login_required", Message: "Your sign-in ended. Run `dcloud login`.", Action: "login"}))
	case errors.As(err, &ae):
		msg := ae.Message
		if msg == "" {
			msg = fmt.Sprintf("the API answered %d %s", ae.Status, ae.Code)
		}
		if ae.Status == 401 {
			if a.key {
				msg = "DCLOUD_TOKEN was refused: " + msg
			}
			return fail(a.P.Refuse(out.Refusal{Status: "login_required", Code: firstNonEmpty(ae.Code, "AUTH_REQUIRED"), Message: msg, Action: "login"}))
		}
		r := out.Refusal{Status: "refused", Code: firstNonEmpty(ae.Code, "API_ERROR"), Message: msg}
		if ae.RequestID != "" {
			// the server's records of this call are filed under it: what support asks for
			r.Extra = map[string]any{"request_id": ae.RequestID}
			if !a.JSON && ae.Status >= 500 {
				r.Action = "request id " + ae.RequestID + " (quote it if you contact support)"
			}
		}
		return fail(a.P.Refuse(r))
	case errors.Is(err, context.Canceled):
		return fail(a.P.Refuse(out.Refusal{Status: "refused", Code: "interrupted", Message: "Interrupted."}))
	}
	return fail(a.P.Refuse(out.Refusal{Status: "refused", Code: "request_failed", Message: err.Error()}))
}

func (a *App) do(method, path string, body, outv any) error {
	if err := a.cl.Do(a.ctx, method, path, body, outv); err != nil {
		return a.apiFail(err)
	}
	return nil
}

func (a *App) get(path string, outv any) error { return a.do("GET", path, nil, outv) }

// exit turns a command's error into its exit code.
func exit(err error) int {
	if err == nil {
		return 0
	}
	var f fail
	if errors.As(err, &f) {
		return int(f)
	}
	fmt.Fprintln(os.Stderr, err)
	return 1
}

// target resolves the project and environment: --project/--env over the folder's link; an environment name becomes its id.
func (a *App) target() error {
	wd, _ := os.Getwd()
	l, _, err := link.Find(wd)
	if err != nil && !errors.Is(err, link.ErrNotLinked) {
		return a.refuse("link_unreadable", err.Error())
	}
	a.prj, a.prjNm = firstNonEmpty(a.Project, l.Project), l.ProjectName
	if a.prj == "" {
		return fail(a.P.Refuse(out.Refusal{Status: "action_required", Code: "not_linked",
			Message: "This folder isn't linked to a project. Run `dcloud link`, or pass --project prj_... --env <name>.", Action: "link"}))
	}
	want := a.Env.Env
	if want == "" && a.Project == "" {
		a.env, a.envNm = l.Environment, l.EnvironmentName
		if a.env != "" {
			return nil
		}
	}
	envs, err := a.environments()
	if err != nil {
		return err
	}
	if want == "" { // the environment named production, else the first one
		for _, e := range envs {
			if e.Name == "production" {
				want = e.Env
			}
		}
		if want == "" && len(envs) > 0 {
			want = envs[0].Env
		}
	}
	for _, e := range envs {
		if e.Env == want || strings.EqualFold(e.Name, want) {
			a.env, a.envNm = e.Env, e.Name
			return nil
		}
	}
	names := make([]string, 0, len(envs))
	for _, e := range envs {
		names = append(names, e.Name)
	}
	return a.refuse("environment_not_found", fmt.Sprintf("No environment %q in this project (it has: %s).", want, strings.Join(names, ", ")))
}

type environment struct {
	Env          string `json:"env"`
	Name         string `json:"name"`
	ServiceCount int    `json:"service_count"`
	Status       string `json:"status"`
}

func (a *App) environments() ([]environment, error) {
	var out struct {
		Environments []environment `json:"environments"`
	}
	err := a.get("/projects/"+url.PathEscape(a.prj)+"/environments", &out)
	return out.Environments, err
}

type service struct {
	Svc       string  `json:"svc"`
	Name      string  `json:"name"`
	Dep       string  `json:"dep"`
	DepState  string  `json:"dep_state"`
	CPUMillis int     `json:"cpu_millis"`
	MemoryMB  int     `json:"memory_mb"`
	Domains   int     `json:"domains"`
	Group     *string `json:"group"`
}

func (a *App) services() ([]service, error) {
	var out struct {
		Services []service `json:"services"`
	}
	err := a.get("/environments/"+url.PathEscape(a.env)+"/services", &out)
	return out.Services, err
}

// service finds a service of the environment by name or id; with no name, the only one.
func (a *App) service(name string) (service, error) {
	svcs, err := a.services()
	if err != nil {
		return service{}, err
	}
	names := make([]string, 0, len(svcs))
	for _, s := range svcs {
		if s.Svc == name || (name != "" && strings.EqualFold(s.Name, name)) {
			return s, nil
		}
		names = append(names, s.Name)
	}
	if name == "" && len(svcs) == 1 {
		return svcs[0], nil
	}
	if len(svcs) == 0 {
		return service{}, a.refuse("no_services", a.envNm+" has no services yet. Write a dcloud.yaml with dcloud init, then create and deploy them with dcloud deploy.")
	}
	if name == "" {
		return service{}, a.refuse("service_required", fmt.Sprintf("Name the service (%s has: %s).", a.envNm, strings.Join(names, ", ")))
	}
	return service{}, a.refuse("service_not_found", fmt.Sprintf("No service %q in %s (it has: %s).", name, a.envNm, strings.Join(names, ", ")))
}

// table prints rows to stdout (people read it there, and scripts use --json).
func (a *App) table(header []string, rows [][]string) {
	w := tabwriter.NewWriter(a.stdout(), 2, 4, 2, ' ', 0)
	fmt.Fprintln(w, strings.Join(header, "\t"))
	for _, r := range rows {
		fmt.Fprintln(w, strings.Join(r, "\t"))
	}
	_ = w.Flush()
}

func (a *App) stdout() interface{ Write([]byte) (int, error) } {
	if a.P.Out != nil {
		return a.P.Out
	}
	return os.Stdout
}

// say is a line for people (stderr); with --json nothing is said, the result line says it.
func (a *App) say(format string, args ...any) {
	if !a.JSON {
		a.P.Info(format, args...)
	}
}

// confirm asks y/N unless --yes; in agent mode (no one to ask) it refuses with what to add.
func (a *App) confirm(question string) error {
	if a.Yes {
		return nil
	}
	if a.AgentMode || a.JSON {
		return fail(a.P.Refuse(out.Refusal{Status: "action_required", Code: "confirmation_required", Message: question + " Run again with --yes to go ahead.", Action: "confirm"}))
	}
	fmt.Fprintf(os.Stderr, "%s [y/N] ", question)
	line, _ := a.input().ReadString('\n')
	if s := strings.ToLower(strings.TrimSpace(line)); s == "y" || s == "yes" {
		return nil
	}
	return fail(a.P.Refuse(out.Refusal{Status: "refused", Code: "cancelled", Message: "Nothing changed."}))
}

// input is the person's answers, one reader for every question of the run (a second one would lose what the first read ahead).
func (a *App) input() *bufio.Reader {
	if a.in == nil {
		a.in = bufio.NewReader(a.Stdin)
	}
	return a.in
}

// askYes asks Y/n: Enter is yes. Only for people (callers check agent mode and --json); no answer at all (end of input) is no.
func (a *App) askYes(question string) bool {
	fmt.Fprintf(os.Stderr, "%s [Y/n] ", question)
	line, err := a.input().ReadString('\n')
	s := strings.ToLower(strings.TrimSpace(line))
	return s == "y" || s == "yes" || (s == "" && err == nil)
}

// choose asks for one of options by number (people only).
func (a *App) choose(prompt string, options []string) (int, error) {
	if a.AgentMode || a.JSON {
		return -1, errors.New("no one to ask")
	}
	for i, o := range options {
		fmt.Fprintf(os.Stderr, "  %d) %s\n", i+1, o)
	}
	r := a.input()
	for {
		fmt.Fprintf(os.Stderr, "%s [1-%d]: ", prompt, len(options))
		line, err := r.ReadString('\n')
		var n int
		if _, e := fmt.Sscanf(strings.TrimSpace(line), "%d", &n); e == nil && n >= 1 && n <= len(options) {
			return n - 1, nil
		}
		if err != nil {
			return -1, err
		}
	}
}

func esc(s string) string { return url.PathEscape(s) }

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
