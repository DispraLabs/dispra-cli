package main

import (
	"flag"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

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
		a.P.Title(a.projectName() + " / " + a.envNm)
		rows := make([][]string, 0, len(svcs))
		for _, s := range svcs {
			rows = append(rows, []string{s.Name, dash(s.DepState), dash(s.Dep), vcpu(s.CPUMillis), memory(s.MemoryMB), s.Svc})
		}
		if len(rows) == 0 {
			a.say("No services yet.\n> Write a first dcloud.yaml: dcloud init\n> Create and deploy what it has: dcloud deploy")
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
				mark = " (current)"
			}
			rows = append(rows, []string{e.Name + mark, dash(e.Status), fmt.Sprint(e.ServiceCount), e.Env})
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
				a.done("Created the environment %s (%v).\n> Use it for one command: dcloud status --env %s\n> Use it in this folder, in dcloud.yaml: environment: %s", args[1], out["env"], args[1], args[1])
			}
			return nil
		})
	}
}

// cmdOpen opens the dashboard on the project, or on a service.
func cmdOpen(env Env, args []string) int {
	return withTarget(env, func(a *App) error {
		_ = a.workspace() // a key asks for its workspace; when that fails, the dashboard's first page
		org := a.org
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
		if a.JSON {
			a.P.Result(map[string]any{"url": u})
			return nil
		}
		if a.AgentMode { // nobody's browser to open: the address is the answer
			fmt.Fprintln(a.stdout(), u)
			return nil
		}
		a.done("Opening %s", u)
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
