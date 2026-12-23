package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/link"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

// Projects (`dcloud projects`, `dcloud project ...`): list, create, change and delete them. A developer's sign-in is enough. A project key works
// inside its one project: it can show, change and delete that one, never list or create others.

const projectUsage = "usage: dcloud project create <name> [--region india|us] [--link] | show <project> | update <project> [--name <new>] [--description <text>] | delete <project>"

type project struct {
	Prj          string `json:"prj"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Region       string `json:"region"`
	Status       string `json:"status"`
	ServiceCount int    `json:"service_count"`
	Deletion     any    `json:"deletion"` // set while a deleted project is being removed
}

func (a *App) projects() ([]project, error) {
	if a.key {
		return nil, a.refuse("sign_in_required", "A project key works in one project. Run `dcloud login` to list or create projects.")
	}
	var out struct {
		Projects []project `json:"projects"`
	}
	err := a.get("/orgs/"+esc(a.org)+"/projects", &out)
	return out.Projects, err
}

// projectByName finds a project of the workspace by id, else by name; two of one name need the id.
func (a *App) projectByName(name string) (project, error) {
	if strings.HasPrefix(name, "prj_") {
		p := project{}
		if err := a.get("/projects/"+esc(name), &p); err != nil {
			return p, err
		}
		p.Prj = name
		return p, nil
	}
	if a.key {
		return project{}, a.refuse("project_required", "With a project key, give the project's id (prj_...).")
	}
	all, err := a.projects()
	if err != nil {
		return project{}, err
	}
	var found []project
	names := make([]string, 0, len(all))
	for _, p := range all {
		if strings.EqualFold(p.Name, name) && p.Deletion == nil {
			found = append(found, p)
		}
		names = append(names, p.Name)
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return project{}, a.refuse("project_not_found", fmt.Sprintf("No project %q in your workspace (it has: %s).", name, strings.Join(names, ", ")))
	}
	ids := make([]string, len(found))
	for i, p := range found {
		ids[i] = p.Prj
	}
	return project{}, a.refuse("project_ambiguous", fmt.Sprintf("%d projects are called %q: give the id (%s).", len(found), name, strings.Join(ids, ", ")))
}

func cmdProjects(env Env, _ []string) int {
	return withApp(env, func(a *App) error {
		ps, err := a.projects()
		if err != nil {
			return err
		}
		if a.JSON {
			if ps == nil {
				ps = []project{}
			}
			a.P.Result(map[string]any{"projects": ps})
			return nil
		}
		if len(ps) == 0 {
			a.say("No projects yet. Create one with: dcloud project create <name>")
			return nil
		}
		rows := make([][]string, 0, len(ps))
		for _, p := range ps {
			st := p.Status
			if p.Deletion != nil {
				st = "deleting"
			}
			rows = append(rows, []string{p.Name, dash(st), fmt.Sprint(p.ServiceCount), p.Prj})
		}
		a.table([]string{"PROJECT", "STATUS", "SERVICES", "ID"}, rows)
		return nil
	})
}

func projectFlags(fs *flag.FlagSet) func(Env, []string) int {
	region := fs.String("region", "", "create: india (default) or us")
	doLink := fs.Bool("link", false, "create: link this folder to the new project")
	name := fs.String("name", "", "update: the new name")
	desc := fs.String("description", "", "update: the description (\"\" clears it)")
	return func(env Env, args []string) int {
		if len(args) != 2 || args[1] == "" {
			return env.P.Refuse(refusal("usage", projectUsage))
		}
		changes := map[string]any{}
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "name":
				changes["name"] = *name
			case "description":
				changes["description"] = *desc
			}
		})
		return withApp(env, func(a *App) error {
			switch args[0] {
			case "create":
				return a.projectCreate(args[1], *region, *doLink)
			case "show", "update", "delete":
			default:
				return a.refuse("usage", projectUsage)
			}
			if args[0] == "update" && len(changes) == 0 {
				return a.refuse("usage", "Give --name or --description.")
			}
			p, err := a.projectByName(args[1])
			if err != nil {
				return err
			}
			switch args[0] {
			case "update":
				return a.projectUpdate(p, changes)
			case "delete":
				return a.projectDelete(p)
			}
			return a.projectShow(p)
		})
	}
}

func (a *App) projectCreate(name, region string, doLink bool) error {
	if a.key {
		return a.refuse("sign_in_required", "A project key can't create projects. Run `dcloud login`.")
	}
	body := map[string]any{"org": a.org, "name": name}
	if region != "" {
		body["region"] = region
	}
	var res map[string]any
	if err := a.do("POST", "/projects", body, &res); err != nil {
		return err
	}
	prj, _ := res["prj"].(string)
	if doLink {
		a.Project, a.Env.Env = prj, "" // the new project's one environment
		if !a.JSON {
			a.say("Created %s (%s).", name, prj)
		}
		return a.link()
	}
	return a.result(res, "Created %s (%s). Work in it from a folder with: dcloud link --project %s", name, prj, prj)
}

func (a *App) projectShow(p project) error {
	if a.JSON {
		a.P.Result(p)
		return nil
	}
	rows := [][]string{{"name", p.Name}, {"id", p.Prj}, {"description", dash(p.Description)}, {"status", dash(p.Status)}, {"services", fmt.Sprint(p.ServiceCount)}}
	a.table([]string{"PROJECT", ""}, rows)
	return nil
}

func (a *App) projectUpdate(p project, changes map[string]any) error {
	var res map[string]any
	if err := a.do("PATCH", "/projects/"+esc(p.Prj), changes, &res); err != nil {
		return err
	}
	return a.result(res, "Updated %s.", p.Name)
}

// projectDelete deletes a project for good. It says what goes with it, and a person types the project's name: there is no undo.
func (a *App) projectDelete(p project) error {
	var pv struct {
		Services     []named `json:"services"`
		Volumes      []named `json:"volumes"`
		Buckets      []named `json:"buckets"`
		Environments []named `json:"environments"`
		Domains      []named `json:"domains"`
	}
	if err := a.get("/projects/"+esc(p.Prj)+"/delete-preview", &pv); err != nil {
		return err
	}
	var with []string
	for _, k := range []struct {
		what string
		list []named
	}{{"environments", pv.Environments}, {"services", pv.Services}, {"volumes with their backups", pv.Volumes}, {"buckets with their files", pv.Buckets}, {"custom domains", pv.Domains}} {
		if len(k.list) == 0 {
			continue
		}
		names := make([]string, len(k.list))
		for i, n := range k.list {
			names[i] = n.Name
		}
		with = append(with, k.what+" ("+strings.Join(names, ", ")+")")
	}
	question := fmt.Sprintf("Delete project %s (%s) for good? There is no undo.", p.Name, p.Prj)
	if len(with) > 0 {
		question += " It deletes its " + strings.Join(with, "; ") + "."
	}
	switch {
	case a.Yes:
	case a.AgentMode || a.JSON:
		return a.confirm(question)
	default:
		fmt.Fprintf(os.Stderr, "%s\nType the project's name to delete it: ", question)
		line, _ := a.input().ReadString('\n')
		if strings.TrimSpace(line) != p.Name {
			return fail(a.P.Refuse(out.Refusal{Status: "refused", Code: "cancelled", Message: "Nothing changed."}))
		}
	}
	var res map[string]any
	if err := a.do("DELETE", "/projects/"+esc(p.Prj), map[string]any{"confirm": true}, &res); err != nil {
		return err
	}
	// a link to a project that is gone only makes the next command fail
	wd, _ := os.Getwd()
	unlinked := ""
	if l, root, err := link.Find(wd); err == nil && l.Project == p.Prj && link.Remove(root) == nil {
		unlinked = " This folder is no longer linked."
	}
	return a.result(res, "Deleting %s: its services stop now, and the rest is removed in the background.%s", p.Name, unlinked)
}

// named is one item of a delete preview.
type named struct {
	Name string `json:"name"`
}
