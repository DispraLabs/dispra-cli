package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/out"
)

// Projects (`dcloud projects`, `dcloud project ...`): list, create, change and delete them. A developer's sign-in is enough. A key of the
// whole workspace does the same with full access; a key limited to a project sees, changes and deletes that one, and creates none.

const projectUsage = "usage: dcloud project create <name> [--region india|us] | show <project> | update <project> [--name <new>] [--description <text>] | delete <project>"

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
	if err := a.workspace(); err != nil {
		return nil, err
	}
	if a.keyPrj != "" {
		p, err := a.projectByName(a.keyPrj)
		if err != nil {
			return nil, err
		}
		return []project{p}, nil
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
			a.say("No projects yet.\n> Create one: dcloud project create <name>")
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
				return a.projectCreate(args[1], *region)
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

func (a *App) projectCreate(name, region string) error {
	res, prj, err := a.createProject(name, region)
	if err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(res)
		return nil
	}
	a.done("Created the project %s.", name)
	a.projectCard(project{Prj: prj, Name: name, Description: str(res["description"]), Status: str(res["status"])})
	a.say("> Work in it from a folder: dcloud init --project %s", prj)
	return nil
}

// createProject makes a project in the workspace; region "" is the server's default (India).
func (a *App) createProject(name, region string) (res map[string]any, prj string, err error) {
	if err := a.workspace(); err != nil {
		return nil, "", err
	}
	if a.keyPrj != "" {
		return nil, "", a.refuse("key_limited_to_project", "This key works in one project only, so it can't create another. Use a key for the whole workspace, or run `dcloud login`.")
	}
	body := map[string]any{"org": a.org, "name": name}
	if region != "" {
		body["region"] = region
	}
	if err := a.do("POST", "/projects", body, &res); err != nil {
		return nil, "", err
	}
	prj = str(res["prj"])
	return res, prj, nil
}

func (a *App) projectShow(p project) error {
	if a.JSON {
		a.P.Result(p)
		return nil
	}
	a.projectCard(p, out.Field{Name: "Services", Value: fmt.Sprint(p.ServiceCount)})
	return nil
}

func (a *App) projectCard(p project, more ...out.Field) {
	fields := []out.Field{{Name: "ID", Value: p.Prj}, {Name: "Description", Value: p.Description}, {Name: "Status", Value: p.Status}}
	a.card(p.Name, append(append(fields, more...), out.Field{Name: "Dashboard", Value: a.dashboardURL(p.Prj)})...)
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
	if err := a.confirmGone("project", p.Name, p.Prj, []gone{{"environments", pv.Environments}, {"services", pv.Services}, {"volumes with their backups", pv.Volumes},
		{"buckets with their files", pv.Buckets}, {"custom domains", pv.Domains}}); err != nil {
		return err
	}
	var res map[string]any
	if err := a.do("DELETE", "/projects/"+esc(p.Prj), map[string]any{"confirm": true}, &res); err != nil {
		return err
	}
	note := ""
	if t, err := findTarget(); err == nil && t != nil && t.Project == p.Prj {
		note = "\n" + t.Path + " still names it: change its project: before the next command here."
	}
	return a.result(res, "Deleting %s: its services stop now, and the rest is removed in the background.%s", p.Name, note)
}

// named is one item of a delete preview.
type named struct {
	Name string `json:"name"`
}

// gone is one kind of thing a deletion takes with it.
type gone struct {
	what string
	list []named
}

// confirmGone is the question before a deletion with no undo: it lists what goes, and a person types the name.
func (a *App) confirmGone(kind, name, id string, kinds []gone) error {
	var with []string
	var goes []out.Field
	for _, k := range kinds {
		if len(k.list) == 0 {
			continue
		}
		names := make([]string, len(k.list))
		for i, n := range k.list {
			names[i] = n.Name
		}
		goes = append(goes, out.Field{Name: strings.ToUpper(k.what[:1]) + k.what[1:], Value: strings.Join(names, ", ")})
		with = append(with, k.what+" ("+strings.Join(names, ", ")+")")
	}
	question := fmt.Sprintf("Delete %s %s (%s) for good? There is no undo.", kind, name, id)
	if len(with) > 0 {
		question += " It deletes its " + strings.Join(with, "; ") + "."
	}
	if a.Yes || a.AgentMode || a.JSON {
		return a.confirm(question)
	}
	a.P.Info("%s", a.P.ErrLook.Card(fmt.Sprintf("This deletes %s (%s) for good. There is no undo.", name, id), goes))
	a.P.Ask("Type the "+kind+"'s name to delete it:", "")
	line, _ := a.input().ReadString('\n')
	if strings.TrimSpace(line) != name {
		return fail(a.P.Refuse(out.Refusal{Status: "refused", Code: "cancelled", Message: "Nothing changed."}))
	}
	return nil
}
