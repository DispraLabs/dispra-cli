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

const envUsage = "usage: dcloud env create <name> [--from production] | rename <environment> <new-name> | delete <environment>"

func envFlags(fs *flag.FlagSet) func(Env, []string) int {
	from := fs.String("from", "", "create: copy the services and settings of this environment")
	return func(env Env, args []string) int {
		if want := map[string]int{"create": 2, "rename": 3, "delete": 2}[arg(args, 0)]; want == 0 || len(args) != want || args[1] == "" {
			return env.P.Refuse(refusal("usage", envUsage))
		}
		return withTarget(env, func(a *App) error {
			switch args[0] {
			case "rename":
				return a.envRename(args[1], args[2])
			case "delete":
				return a.envDelete(args[1])
			}
			return a.envCreate(args[1], *from)
		})
	}
}

// environmentByName finds an environment of the project by name or id.
func (a *App) environmentByName(name string) (environment, error) {
	envs, err := a.environments()
	if err != nil {
		return environment{}, err
	}
	names := []string{}
	for _, e := range envs {
		if e.Env == name || strings.EqualFold(e.Name, name) {
			return e, nil
		}
		names = append(names, e.Name)
	}
	return environment{}, a.refuse("environment_not_found", fmt.Sprintf("No environment %q in %s (it has: %s).", name, a.projectName(), strings.Join(names, ", ")))
}

func (a *App) envCreate(name, from string) error {
	body := map[string]any{"name": name}
	if from != "" {
		e, err := a.environmentByName(from)
		if err != nil {
			return err
		}
		body["copy_from"] = e.Env
	}
	var res map[string]any
	if err := a.do("POST", "/projects/"+esc(a.prj)+"/environments", body, &res); err != nil {
		return err
	}
	return a.result(res, "Created the environment %s (%v).\n> Use it for one command: dcloud status --env %s\n> Use it in this folder, in dcloud.yaml: environment: %s", name, res["env"], name, name)
}

func (a *App) envRename(name, to string) error {
	e, err := a.environmentByName(name)
	if err != nil {
		return err
	}
	var res map[string]any
	if err := a.do("PATCH", "/environments/"+esc(e.Env), map[string]any{"name": to}, &res); err != nil {
		return err
	}
	return a.result(res, "Renamed %s to %s.%s", e.Name, to, a.fileNames(e, "\n%s still says environment: "+e.Name+". Change it to "+to+"."))
}

// envDelete deletes an environment and what is in it, for good: a person types its name.
func (a *App) envDelete(name string) error {
	e, err := a.environmentByName(name)
	if err != nil {
		return err
	}
	var pv struct {
		Services []named `json:"services"`
		Volumes  []named `json:"volumes"`
		Buckets  []named `json:"buckets"`
		Domains  []named `json:"domains"`
	}
	if err := a.get("/environments/"+esc(e.Env)+"/delete-preview", &pv); err != nil {
		return err
	}
	if err := a.confirmGone("environment", e.Name, e.Env, []gone{{"services", pv.Services}, {"volumes with their backups", pv.Volumes}, {"buckets with their files", pv.Buckets}, {"custom domains", pv.Domains}}); err != nil {
		return err
	}
	var res map[string]any
	if err := a.do("DELETE", "/environments/"+esc(e.Env), nil, &res); err != nil {
		return err
	}
	return a.result(res, "Deleted the environment %s.%s", e.Name, a.fileNames(e, "\n%s still names it: change its environment: before the next command here."))
}

// fileNames is note, about the dcloud.yaml here, when that file names the environment; "" otherwise.
func (a *App) fileNames(e environment, note string) string {
	t, err := findTarget()
	if err != nil || t == nil || t.Project != a.prj || (t.Environment != e.Env && !strings.EqualFold(t.Environment, e.Name)) {
		return ""
	}
	return fmt.Sprintf(note, t.Path)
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
