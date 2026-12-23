package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/link"
)

type projectItem struct {
	Prj    string `json:"prj"`
	Name   string `json:"name"`
	Region string `json:"region"`
}

// cmdLink writes .dcloud/config.json: the project and environment this folder works with. --project and --env choose them; otherwise a
// person picks from their workspace's projects (a project key knows only its own: give --project).
func cmdLink(env Env, _ []string) int {
	a, err := open(env)
	if err != nil {
		return exit(err)
	}
	defer a.close()
	return exit(a.link())
}

func (a *App) link() error {
	prj, prjName := a.Project, ""
	if prj == "" {
		if a.key {
			return a.refuse("project_required", "A project key works in one project: pass --project prj_... (Project settings > Developer shows it).")
		}
		var out struct {
			Projects []projectItem `json:"projects"`
		}
		if err := a.get("/orgs/"+esc(a.org)+"/projects", &out); err != nil {
			return err
		}
		if len(out.Projects) == 0 {
			return a.refuse("no_projects", "Your workspace has no projects yet: create one with dcloud project create <name> --link.")
		}
		names := make([]string, len(out.Projects))
		for i, p := range out.Projects {
			names[i] = fmt.Sprintf("%s (%s, %s)", p.Name, p.Prj, p.Region)
		}
		i, err := 0, error(nil)
		if len(out.Projects) > 1 {
			if i, err = a.choose("Project", names); err != nil {
				return a.refuse("project_required", "Pass --project: "+strings.Join(names, "; "))
			}
		}
		prj, prjName = out.Projects[i].Prj, out.Projects[i].Name
	}
	a.prj = prj
	if prjName == "" {
		var p struct {
			Name string `json:"name"`
		}
		if err := a.get("/projects/"+esc(prj), &p); err != nil {
			return err
		}
		prjName = p.Name
	}
	envs, err := a.environments()
	if err != nil {
		return err
	}
	var chosen *environment
	for i, e := range envs {
		if a.Env.Env != "" && (e.Env == a.Env.Env || strings.EqualFold(e.Name, a.Env.Env)) {
			chosen = &envs[i]
		}
	}
	switch {
	case chosen == nil && a.Env.Env != "":
		return a.refuse("environment_not_found", fmt.Sprintf("No environment %q in %s.", a.Env.Env, prjName))
	case chosen == nil && len(envs) == 1:
		chosen = &envs[0]
	case chosen == nil:
		names := make([]string, len(envs))
		for i, e := range envs {
			names[i] = e.Name
		}
		i, err := a.choose("Environment", names)
		if err != nil {
			return a.refuse("environment_required", "Pass --env: "+strings.Join(names, ", "))
		}
		chosen = &envs[i]
	}
	wd, _ := os.Getwd()
	l := link.Link{Org: a.org, Project: prj, ProjectName: prjName, Environment: chosen.Env, EnvironmentName: chosen.Name}
	if err := link.Save(wd, l); err != nil {
		return a.refuse("link_failed", err.Error())
	}
	if a.JSON {
		a.P.Result(map[string]any{"status": "ok", "project": prj, "project_name": prjName, "environment": chosen.Env, "environment_name": chosen.Name})
	} else {
		a.say("Linked to %s / %s.", prjName, chosen.Name)
	}
	return nil
}

func cmdUnlink(env Env, _ []string) int {
	wd, _ := os.Getwd()
	_, root, err := link.Find(wd)
	if err != nil {
		env.P.Result(map[string]any{"status": "ok", "message": "This folder isn't linked."})
		return 0
	}
	if err := link.Remove(root); err != nil {
		return env.P.Refuse(refusal("unlink_failed", err.Error()))
	}
	env.P.Result(map[string]any{"status": "ok", "message": "Unlinked " + root + "."})
	return 0
}
