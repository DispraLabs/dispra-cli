package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/api"
	"github.com/DispraLabs/dispra-cli/internal/cloud"
)

const maxLogLines = 750 // the API's largest tail and page

// logLine is a line of the project logs route (pages).
type logLine struct {
	TS      time.Time         `json:"ts"`
	Level   string            `json:"level"`
	Message string            `json:"message"`
	Service string            `json:"service,omitempty"`
	Tags    map[string]string `json:"tags,omitempty"`
}

type logPage struct {
	Items      []logLine       `json:"items"`
	NextCursor string          `json:"next_cursor,omitempty"` // from the answer's metadata.pagination; dcloud --json prints both here
	Pagination *api.Pagination `json:"pagination,omitempty"`
}

// pageFlag is --page (the first page) or --page=N.
type pageFlag int

func (p *pageFlag) String() string {
	if p == nil || *p == 0 {
		return ""
	}
	return strconv.Itoa(int(*p))
}
func (p *pageFlag) IsBoolFlag() bool { return true }
func (p *pageFlag) Set(s string) error {
	if s == "true" {
		*p = 1
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return fmt.Errorf("a page is a number from 1: --page=2")
	}
	*p = pageFlag(n)
	return nil
}

func (p *logPage) SetMetadata(m api.Metadata) {
	if m.Pagination != nil {
		p.NextCursor, p.Pagination = m.Pagination.NextCursor, m.Pagination
	}
}

// streamLine is the data of a stream's "line" event.
type streamLine struct {
	At      string `json:"at"`
	Level   string `json:"level"`
	Message string `json:"message"`
	Replica string `json:"replica,omitempty"`
}

// logsFlags: follow a service's live logs (default), print its newest lines (--no-follow), stream a deployment's build (--build), or read
// pages of the project logs (--page, --search, --cursor; also without a service: build and live logs of the whole environment).
func logsFlags(fs *flag.FlagSet) func(Env, []string) int {
	n := fs.Int("n", 100, "start with the newest N lines (0 to 750)")
	noFollow := fs.Bool("no-follow", false, "print the newest lines and exit")
	build := fs.Bool("build", false, "stream a deployment's build log (name a dep_..., default the latest)")
	var page pageFlag
	fs.Var(&page, "page", "read one page of the logs (page 1 has the newest), --page=2 for the second")
	limit := fs.Int("limit", 50, "lines per page (1 to 750)")
	cursor := fs.String("cursor", "", "the next_cursor of the previous page")
	search := fs.String("search", "", "only lines containing this text")
	return func(env Env, args []string) int {
		return withTarget(env, func(a *App) error {
			var name, dep string
			for _, x := range args {
				if strings.HasPrefix(x, "dep_") {
					dep = x
				} else if name == "" {
					name = x
				} else {
					return a.refuse("usage", "usage: dcloud logs [service] [--build [dep_...]] [--page] ...")
				}
			}
			if *n < 0 || *n > maxLogLines {
				return a.refuse("invalid_tail", "-n is a number of lines from 0 to 750.")
			}
			if *limit < 1 || *limit > maxLogLines {
				return a.refuse("invalid_limit", "--limit is a number from 1 to 750.")
			}
			if dep != "" && !*build {
				return a.refuse("usage", "A deployment's log is its build log: add --build.")
			}
			var svc service
			if name != "" || (*build && dep == "") {
				s, err := a.service(name)
				if err != nil {
					return err
				}
				svc = s
			}
			switch {
			case *build:
				return a.buildLogs(svc, dep)
			case page != 0 || *search != "" || *cursor != "":
				if page == 1 { // --page alone, or beside --cursor, only asks for a page instead of the live log
					page = 0
				}
				return a.logPage(svc.Svc, *limit, int(page), *cursor, *search, true)
			case svc.Svc == "": // the whole environment: its newest lines, as a page
				return a.logPage("", max(*n, 1), 0, "", "", true)
			case *noFollow:
				if *n == 0 {
					return nil
				}
				return a.logPage(svc.Svc, *n, 0, "", "", false)
			}
			if isTTY(os.Stdout) { // nothing new may come for a long time: say that it waits
				a.say("Following %s live. Ctrl+C stops.", svc.Name)
			}
			return a.followLogs(fmt.Sprintf("/services/%s/logs/stream?tail=%d", esc(svc.Svc), *n))
		})
	}
}

// logPage reads one page of the project logs, oldest first: of the whole environment the build logs and live logs of every service (as
// the dashboard's Logs page), each line with its service; of one service its running output (phase run: its deploy and live lines, as
// the follow stream shows them; --build has its builds).
func (a *App) logPage(svc string, limit, page int, cursor, search string, paged bool) error {
	q := url.Values{"env": {a.env}, "limit": {strconv.Itoa(limit)}}
	if svc != "" {
		q.Set("phase", "run")
	}
	for k, v := range map[string]string{"svc": svc, "cursor": cursor, "q": search} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if page > 0 {
		q.Set("page", strconv.Itoa(page))
	}
	var p logPage
	if err := a.get("/projects/"+esc(a.prj)+"/logs?"+q.Encode(), &p); err != nil {
		return err
	}
	if p.Items == nil {
		p.Items = []logLine{}
	}
	if a.JSON {
		a.P.Result(p)
		return nil
	}
	for i := len(p.Items) - 1; i >= 0; i-- {
		l := p.Items[i]
		from := ""
		if svc == "" {
			from = l.Service
			if l.Tags["phase"] == "build" {
				from = strings.TrimSpace(from + " (build)")
			}
		}
		a.printLine(l.TS.UTC().Format(time.RFC3339Nano), l.Level, from, l.Tags["replica"], l.Message)
	}
	if pg := p.Pagination; paged && pg != nil && pg.Total != nil && pg.CurrentPage != nil && pg.TotalPages != nil && *pg.TotalPages > 1 {
		more := ""
		if *pg.Total >= maxCounted {
			more = "+"
		}
		a.say("Page %d of %d%s · %d%s lines", *pg.CurrentPage, *pg.TotalPages, more, *pg.Total, more)
	}
	if paged && p.NextCursor != "" { // by cursor: new lines don't move its pages
		a.say("> Older lines, the same command with: --cursor %s", p.NextCursor)
	}
	return nil
}

// buildLogs streams a deployment's build until its end event; a build that did not go live exits 1.
func (a *App) buildLogs(svc service, dep string) error {
	if dep == "" {
		var out struct {
			Deployments []deployment `json:"deployments"`
		}
		if err := a.get("/services/"+esc(svc.Svc)+"/deployments?limit=1", &out); err != nil {
			return err
		}
		if len(out.Deployments) == 0 {
			return a.refuse("no_deployments", svc.Name+" has no deployment yet: dcloud deploy "+svc.Name)
		}
		dep = out.Deployments[0].Dep
	}
	a.say("Build log of %s", dep)
	state := ""
	err := a.cl.Stream(a.ctx, "/deployments/"+esc(dep)+"/logs/stream?kind=build", func(e cloud.Event) error {
		if e.Name == "end" {
			var end struct {
				State string `json:"state"`
			}
			_ = json.Unmarshal([]byte(e.Data), &end)
			state = end.State
			return nil
		}
		return a.logEvent(e)
	})
	if err != nil {
		return a.apiFail(err)
	}
	if state == "" { // interrupted
		return nil
	}
	if a.JSON {
		a.P.Result(map[string]any{"event": "end", "dep": dep, "state": state})
	} else {
		if state == "live" {
			a.done("%s: %s", dep, state)
		} else {
			a.P.Fail("%s: %s", dep, strings.ReplaceAll(state, "_", " "))
		}
	}
	if state != "live" {
		return fail(1)
	}
	return nil
}

// followLogs prints a live stream until Ctrl-C.
func (a *App) followLogs(path string) error {
	if err := a.cl.Stream(a.ctx, path, a.logEvent); err != nil {
		return a.apiFail(err)
	}
	return nil
}

// logEvent prints a stream event: a line, or a gap (lines skipped past the stream's cap).
func (a *App) logEvent(e cloud.Event) error {
	switch e.Name {
	case "line":
		var l streamLine
		if json.Unmarshal([]byte(e.Data), &l) != nil {
			return nil
		}
		if a.JSON {
			a.P.Result(l)
			return nil
		}
		a.printLine(l.At, l.Level, "", l.Replica, l.Message)
	case "gap":
		var g struct {
			Skipped int `json:"skipped"`
		}
		_ = json.Unmarshal([]byte(e.Data), &g)
		if a.JSON {
			a.P.Result(map[string]any{"event": "gap", "skipped": g.Skipped})
		} else {
			a.say("... %d lines skipped ...", g.Skipped)
		}
	}
	return nil
}

func (a *App) printLine(at, level, from, replica, msg string) {
	l := a.P.OutLook
	if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
		at = t.Local().Format("2006-01-02 15:04:05")
	}
	prefix := ""
	if from != "" {
		prefix = l.Dim(from) + " "
	}
	if replica != "" {
		prefix += l.Dim("["+replica+"]") + " "
	}
	if level != "" && level != "info" {
		paint := l.Dim
		switch strings.ToLower(level) {
		case "error", "fatal", "critical", "panic":
			paint = l.Red
		case "warn", "warning":
			paint = l.Yellow
		}
		prefix += paint(strings.ToUpper(level)) + " "
	}
	fmt.Fprintf(a.stdout(), "%s %s%s\n", l.Dim(at), prefix, msg)
}
