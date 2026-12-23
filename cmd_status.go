package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/link"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

func refusal(code, msg string) out.Refusal {
	return out.Refusal{Status: "refused", Code: code, Message: msg}
}

// withApp runs fn signed in, without choosing a project or an environment.
func withApp(env Env, fn func(a *App) error) int {
	a, err := open(env)
	if err != nil {
		return exit(err)
	}
	defer a.close()
	return exit(fn(a))
}

// withTarget opens the client and resolves the project and environment, then runs fn.
func withTarget(env Env, fn func(a *App) error) int {
	a, err := open(env)
	if err != nil {
		return exit(err)
	}
	defer a.close()
	if err := a.target(); err != nil {
		return exit(err)
	}
	return exit(fn(a))
}

func cmdStatus(env Env, _ []string) int {
	return withTarget(env, func(a *App) error {
		svcs, err := a.services()
		if err != nil {
			return err
		}
		if a.JSON {
			a.P.Result(map[string]any{"project": a.prj, "environment": a.env, "environment_name": a.envNm, "services": svcs})
			return nil
		}
		a.say("%s / %s", firstNonEmpty(a.prjNm, a.prj), a.envNm)
		rows := make([][]string, 0, len(svcs))
		for _, s := range svcs {
			rows = append(rows, []string{s.Name, dash(s.DepState), dash(s.Dep), fmt.Sprintf("%dm", s.CPUMillis), fmt.Sprintf("%dMi", s.MemoryMB), s.Svc})
		}
		if len(rows) == 0 {
			a.say("No services yet. Add them to dcloud.yaml and run dcloud apply.")
			return nil
		}
		a.table([]string{"SERVICE", "STATE", "DEPLOYMENT", "CPU", "MEMORY", "ID"}, rows)
		return nil
	})
}

func cmdEnvironments(env Env, _ []string) int {
	return withTarget(env, func(a *App) error {
		envs, err := a.environments()
		if err != nil {
			return err
		}
		if a.JSON {
			a.P.Result(map[string]any{"project": a.prj, "environments": envs})
			return nil
		}
		rows := [][]string{}
		for _, e := range envs {
			mark := ""
			if e.Env == a.env {
				mark = "*"
			}
			rows = append(rows, []string{mark + e.Name, dash(e.Status), fmt.Sprint(e.ServiceCount), e.Env})
		}
		a.table([]string{"ENVIRONMENT", "STATUS", "SERVICES", "ID"}, rows)
		return nil
	})
}

func envFlags(fs *flag.FlagSet) func(Env, []string) int {
	from := fs.String("from", "", "copy the services and settings of this environment")
	return func(env Env, args []string) int {
		if len(args) != 2 || args[0] != "create" {
			return env.P.Refuse(refusal("usage", "usage: dcloud env create <name> [--from production]"))
		}
		return withTarget(env, func(a *App) error {
			body := map[string]any{"name": args[1]}
			if *from != "" {
				envs, err := a.environments()
				if err != nil {
					return err
				}
				for _, e := range envs {
					if e.Env == *from || strings.EqualFold(e.Name, *from) {
						body["copy_from"] = e.Env
					}
				}
				if body["copy_from"] == nil {
					return a.refuse("environment_not_found", "No environment "+*from+" to copy.")
				}
			}
			var out map[string]any
			if err := a.do("POST", "/projects/"+esc(a.prj)+"/environments", body, &out); err != nil {
				return err
			}
			if a.JSON {
				a.P.Result(out)
			} else {
				a.say("Created %s (%v). Use it with --env %s, or dcloud link --env %s.", args[1], out["env"], args[1], args[1])
			}
			return nil
		})
	}
}

// cmdOpen opens the dashboard on the project, or on a service.
func cmdOpen(env Env, args []string) int {
	return withTarget(env, func(a *App) error {
		org := a.org
		if org == "" { // a project key: the project's workspace, from the link
			wd, _ := os.Getwd()
			l, _, _ := link.Find(wd)
			org = l.Org
		}
		base := firstNonEmpty(a.Getenv("DCLOUD_APP_URL"), defaultApp)
		u := base + "/w/" + esc(org) + "/" + esc(a.prj) + "/" + esc(a.env)
		if org == "" {
			u = base
		}
		if len(args) > 0 && org != "" {
			s, err := a.service(args[0])
			if err != nil {
				return err
			}
			u += "/" + esc(s.Svc)
		}
		if a.JSON || a.AgentMode {
			a.P.Result(map[string]any{"url": u})
			return nil
		}
		a.say("%s", u)
		return openURL(u)
	})
}

var openURL = func(u string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", u).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	}
	return exec.Command("xdg-open", u).Start()
}
