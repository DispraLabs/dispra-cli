package main

import (
	"encoding/json"
	"flag"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// What happened: a service's deployments, the project's activity, and the calls made with its developer keys.

// both reads an answer typed (to show it) and as it came (for --json, with fields this version doesn't know).
func (a *App) both(path string, typed any) (map[string]any, error) {
	var p pagedRaw
	if err := a.get(path, &p); err != nil {
		return nil, err
	}
	raw := decodeBoth(p.data, typed)
	if p.next != "" {
		raw["next_cursor"] = p.next
	}
	return raw, nil
}

// listPage shows one page of a list: rows turns what was read into typed into a table.
func (a *App) listPage(path string, typed any, rows func() (header []string, rows [][]string, none string)) error {
	raw, err := a.both(path, typed)
	if err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(raw)
		return nil
	}
	header, lines, none := rows()
	if len(lines) == 0 {
		a.say("%s", none)
		return nil
	}
	a.table(header, lines)
	if next, _ := raw["next_cursor"].(string); next != "" {
		a.say("> Older ones, the same command with: --cursor %s", next)
	}
	return nil
}

func pageQuery(limit int, cursor string, more map[string]string) string {
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	for k, v := range more {
		if v != "" {
			q.Set(k, v)
		}
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	return "?" + q.Encode()
}

func deploymentsFlags(fs *flag.FlagSet) func(Env, []string) int {
	limit := fs.Int("limit", 20, "how many, newest first (1 to 100)")
	cursor := fs.String("cursor", "", "the next page (next_cursor of the previous one)")
	return func(env Env, args []string) int {
		if len(args) > 1 {
			return env.P.Refuse(refusal("usage", "usage: dcloud deployments [service] [--limit N] [--cursor c]"))
		}
		return withTarget(env, func(a *App) error {
			s, err := a.service(arg(args, 0))
			if err != nil {
				return err
			}
			var res struct {
				Deployments []deployment `json:"deployments"`
			}
			return a.listPage("/services/"+esc(s.Svc)+"/deployments"+pageQuery(*limit, *cursor, nil), &res, func() ([]string, [][]string, string) {
				rows := [][]string{}
				for _, d := range res.Deployments {
					state := strings.ReplaceAll(d.State, "_", " ")
					if d.ErrorCode != "" {
						state += " (" + d.ErrorCode + ")"
					}
					commit := d.SHA
					if len(commit) > 7 {
						commit = commit[:7]
					}
					rows = append(rows, []string{d.Dep, when(time.Unix(d.CreatedAt, 0).Format(time.RFC3339)), state, dash(d.Branch), dash(commit)})
				}
				return []string{"DEPLOYMENT", "STARTED", "STATE", "BRANCH", "COMMIT"}, rows, s.Name + " was never deployed.\n> Deploy it: dcloud deploy " + s.Name
			})
		})
	}
}

// cmdCancel stops a deployment that is still on its way (default: the service's newest).
func cmdCancel(env Env, args []string) int {
	if len(args) < 1 || len(args) > 2 || (len(args) == 2 && !strings.HasPrefix(args[1], "dep_")) {
		return env.P.Refuse(refusal("usage", "usage: dcloud cancel <service> [dep_...]"))
	}
	return withTarget(env, func(a *App) error {
		s, err := a.service(args[0])
		if err != nil {
			return err
		}
		dep := arg(args, 1)
		if dep == "" {
			deps, err := a.deployments(s)
			if err != nil {
				return err
			}
			if len(deps) == 0 || finalStates[deps[0].State] {
				return a.refuse("nothing_to_cancel", s.Name+" has no deployment under way.")
			}
			dep = deps[0].Dep
		}
		var res map[string]any
		if err := a.do("POST", "/services/"+esc(s.Svc)+"/deployments/"+esc(dep)+"/cancel", nil, &res); err != nil {
			return err
		}
		return a.result(res, "Cancelled %s. What %s ran before keeps running.", dep, s.Name)
	})
}

func activityFlags(fs *flag.FlagSet) func(Env, []string) int {
	all := fs.Bool("all", false, "every environment of the project")
	limit := fs.Int("limit", 30, "how many, newest first (1 to 100)")
	cursor := fs.String("cursor", "", "the next page (next_cursor of the previous one)")
	return func(env Env, args []string) int {
		if len(args) > 0 {
			return env.P.Refuse(refusal("usage", "usage: dcloud activity [--all] [--limit N] [--cursor c]"))
		}
		return withTarget(env, func(a *App) error {
			var res struct {
				Events []struct {
					At      string          `json:"at"`
					Summary string          `json:"summary"`
					Name    string          `json:"name"`
					Svc     string          `json:"svc"`
					Vol     string          `json:"vol"`
					Actor   json.RawMessage `json:"actor"`
				} `json:"events"`
			}
			env := a.env
			if *all {
				env = ""
			}
			return a.listPage("/projects/"+esc(a.prj)+"/activity"+pageQuery(*limit, *cursor, map[string]string{"env": env}), &res, func() ([]string, [][]string, string) {
				rows := [][]string{}
				for _, e := range res.Events {
					rows = append(rows, []string{when(e.At), e.Summary, dash(firstNonEmpty(e.Name, firstNonEmpty(e.Svc, e.Vol)))})
				}
				return []string{"AT", "WHAT", "WHERE"}, rows, "Nothing happened yet."
			})
		})
	}
}

func callsFlags(fs *flag.FlagSet) func(Env, []string) int {
	filter := fs.String("filter", "", "errors, or slow (1 second or more)")
	key := fs.String("key", "", "only this key's calls (tok_...)")
	search := fs.String("search", "", "a request id, a code, or text in the route")
	limit := fs.Int("limit", 50, "how many, newest first (1 to 100)")
	cursor := fs.String("cursor", "", "the next page (next_cursor of the previous one)")
	return func(env Env, args []string) int {
		if len(args) > 0 || (*filter != "" && *filter != "errors" && *filter != "slow") {
			return env.P.Refuse(refusal("usage", "usage: dcloud calls [--filter errors|slow] [--key tok_...] [--search text] [--limit N] [--cursor c]"))
		}
		return withTarget(env, func(a *App) error {
			var res struct {
				Calls []struct {
					At         string `json:"at"`
					Method     string `json:"method"`
					Endpoint   string `json:"endpoint"`
					Code       string `json:"code"`
					DurationMS int64  `json:"duration_ms"`
					KeyName    string `json:"key_name"`
					RequestID  string `json:"request_id"`
				} `json:"calls"`
			}
			q := pageQuery(*limit, *cursor, map[string]string{"filter": *filter, "key": *key, "q": *search})
			return a.listPage("/projects/"+esc(a.prj)+"/api-calls"+q, &res, func() ([]string, [][]string, string) {
				rows := [][]string{}
				for _, c := range res.Calls {
					rows = append(rows, []string{when(c.At), c.Method + " " + c.Endpoint, c.Code, strconv.FormatInt(c.DurationMS, 10) + " ms", dash(c.KeyName), c.RequestID})
				}
				return []string{"AT", "CALL", "CODE", "TOOK", "KEY", "REQUEST"}, rows, "No calls with a developer key yet."
			})
		})
	}
}
