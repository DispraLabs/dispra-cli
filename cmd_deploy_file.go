package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/api"
	"github.com/DispraLabs/dispra-cli/internal/dconfig"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

// dcloud deploy with a dcloud.yaml: what the file changes is shown and asked about once, applied, and every service of the file (or the one
// named) deploys. A file that matches the environment only deploys. Nothing is ever deleted here: that is dcloud apply --prune.

// deployFile is a dcloud.yaml as deploy reads it. The server checks the rest.
type deployFile struct {
	path string
	cfg  json.RawMessage

	Project     string                     `json:"project"`
	Environment string                     `json:"environment"`
	Groups      []string                   `json:"groups"`
	Services    map[string]json.RawMessage `json:"services"`
	Volumes     map[string]json.RawMessage `json:"volumes"`
}

type fileService struct {
	Source *struct {
		Repo    string `json:"repo"`
		Branch  string `json:"branch"`
		RootDir string `json:"root_dir"`
		Path    string `json:"path"`
	} `json:"source"`
	Group string `json:"group"`
	Build struct {
		Builder    string `json:"builder"`
		Dockerfile string `json:"dockerfile"`
	} `json:"build"`
	Volumes map[string]string `json:"volumes"`
}

func (f *deployFile) service(name string) fileService {
	var s fileService
	_ = json.Unmarshal(f.Services[name], &s) // a wrong type is the server's to refuse, with its place in the file
	return s
}

// find is the file's own spelling of a service's name.
func (f *deployFile) find(name string) (string, bool) {
	if _, ok := f.Services[name]; ok {
		return name, true
	}
	for n := range f.Services {
		if strings.EqualFold(n, name) {
			return n, true
		}
	}
	return "", false
}

// only is the file cut down to one service, with its group and volumes, so that deploying it changes nothing else.
func (f *deployFile) only(name string) json.RawMessage {
	s := f.service(name)
	m := map[string]any{"services": map[string]any{name: f.Services[name]}}
	if f.Project != "" {
		m["project"] = f.Project
	}
	if f.Environment != "" {
		m["environment"] = f.Environment
	}
	for _, g := range f.Groups {
		if s.Group != "" && strings.EqualFold(strings.TrimSpace(g), strings.TrimSpace(s.Group)) {
			m["groups"] = []string{g}
		}
	}
	vols := map[string]any{}
	for v := range s.Volumes {
		if raw, ok := f.Volumes[v]; ok {
			vols[v] = raw
		}
	}
	if len(vols) > 0 {
		m["volumes"] = vols
	}
	b, _ := json.Marshal(m)
	return b
}

// readDeployFile is the dcloud.yaml deploy works from: -f, else the one here or in a folder above; nil when there is none.
func readDeployFile(env Env, file string) (*deployFile, int) {
	if file == "" {
		if _, err := dconfig.Find("."); err != nil {
			return nil, 0
		}
	}
	p, cfg, code := loadConfig(env, file)
	if code != 0 {
		return nil, code
	}
	f := &deployFile{path: p, cfg: cfg}
	if err := json.Unmarshal(cfg, f); err != nil {
		return nil, env.P.Refuse(refusal("invalid_config", p+": services and volumes are maps, by name (dcloud plan says more)."))
	}
	return f, 0
}

// deployed is one service's outcome.
type deployed struct {
	Service   string `json:"service"`
	Svc       string `json:"svc,omitempty"`
	Dep       string `json:"dep,omitempty"`
	State     string `json:"state,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
	Error     string `json:"error,omitempty"` // why it was not deployed
}

// deployFromFile deploys name ("": every service of the file). used is false when the file has no say: it is another environment's, it doesn't
// name the service, or this sign-in may deploy but not change settings. The caller then deploys as without a file.
func (a *App) deployFromFile(f *deployFile, name, folder string, wait bool) (used bool, err error) {
	if (f.Environment != "" && f.Environment != a.env && !strings.EqualFold(f.Environment, a.envNm)) || (f.Project != "" && f.Project != a.prj) {
		a.say("%s is for another environment, so nothing of it is applied to %s.", f.path, a.envNm)
		return false, nil
	}
	cfg, names := f.cfg, make([]string, 0, len(f.Services))
	for n := range f.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	if name != "" {
		if strings.HasPrefix(name, "svc_") {
			s, err := a.service(name)
			if err != nil {
				return true, err
			}
			name = s.Name
		}
		n, ok := f.find(name)
		if !ok {
			return false, nil
		}
		cfg, names = f.only(n), []string{n}
	}
	if len(names) == 0 {
		return false, nil
	}
	if folder != "" && len(names) > 1 {
		return true, a.refuse("service_required", "Name the service to upload the folder for: dcloud deploy <service> --path "+folder)
	}

	p, err := a.tryPlan(cfg)
	if err != nil {
		var ae *api.Error
		if errors.As(err, &ae) && ae.Status == http.StatusForbidden { // a deploy key in CI: it builds, it doesn't change settings
			a.say("This sign-in can't change settings, so %s isn't applied: deploying what is there.", f.path)
			return false, nil
		}
		return true, a.apiFail(err)
	}
	if p, err = a.connectMissing(cfg, p, false, true); err != nil {
		return true, err
	}
	if name != "" {
		p.Unmanaged = nil // the rest of the environment, which this run isn't about
	}
	notes := f.gitNotes(names)

	var res applied
	if len(p.Changes) > 0 {
		if err := a.confirmDeploy(f, p, notes); err != nil {
			return true, err
		}
		if res, err = a.applyPlan(cfg, p, false, true); err != nil {
			return true, err
		}
		a.done("Applied to %s.", a.envNm)
	} else {
		a.warnAll(append(append([]string{}, p.Warnings...), notes...))
	}

	list, stopped := a.deployNamed(f, p, res, names, name != "", folder, wait)
	failed := stopped != nil
	for _, d := range list {
		failed = failed || d.Error != ""
	}
	if wait && stopped == nil {
		bad, err := a.waitAll(list)
		if err != nil {
			return true, err
		}
		failed = failed || bad
	}
	if a.JSON {
		r := map[string]any{"status": map[bool]string{true: "failed", false: "ok"}[failed], "environment": a.env, "plan_hash": firstNonEmpty(res.Hash, p.Hash),
			"applied": append([]planChange{}, res.Applied...), "deployments": list, "warnings": append(append([]string{}, p.Warnings...), notes...)}
		if len(list) == 1 { // one service: its deployment is also at the top, as when there is no file
			d := list[0]
			r["service"], r["svc"], r["dep"] = d.Service, d.Svc, d.Dep
			if wait {
				r["state"], r["error_code"] = d.State, d.ErrorCode
			}
		}
		a.P.Result(r)
	}
	if stopped != nil {
		return true, stopped
	}
	if failed {
		return true, fail(1)
	}
	return true, nil
}

// confirmDeploy shows what the file changes and asks once. With nobody to ask it hands the plan back, unless --yes.
func (a *App) confirmDeploy(f *deployFile, p configPlan, notes []string) error {
	msg := fmt.Sprintf("Deploying first applies what %s changes in %s. Review the plan and run again with --yes.", filepath.Base(f.path), a.envNm)
	refusal := out.Refusal{Status: "action_required", Code: "confirmation_required", Action: "confirm", Message: msg, Extra: map[string]any{"plan": p, "warnings": notes}}
	if a.JSON {
		if a.Yes {
			return nil
		}
		return fail(a.P.Refuse(refusal))
	}
	a.P.Title(f.path + " changes " + a.envNm)
	unmanaged := p.Unmanaged
	p.Unmanaged = nil
	a.showPlan(p)
	if len(unmanaged) > 0 {
		a.say("Not in the file, left as is: %s", strings.Join(unmanaged, ", "))
	}
	a.warnAll(notes)
	switch {
	case a.Yes:
		return nil
	case a.AgentMode:
		return fail(a.P.Refuse(refusal))
	case a.askYes("Apply and deploy?"):
		return nil
	}
	return fail(a.P.Refuse(out.Refusal{Status: "refused", Code: "cancelled", Message: "Nothing changed."}))
}

func (a *App) warnAll(list []string) {
	for _, w := range list {
		if !a.JSON {
			a.P.Warn(w)
		}
	}
}

// deployNamed deploys each service apply hasn't deployed already. An error stops it, already printed; list then has what started before.
func (a *App) deployNamed(f *deployFile, p configPlan, res applied, names []string, asked bool, folder string, wait bool) (list []deployed, stopped error) {
	list = []deployed{}
	svcs, err := a.services()
	if err != nil {
		return list, err
	}
	byName, started, created, missing := map[string]service{}, map[string]deployed{}, map[string]bool{}, map[string]string{}
	for _, s := range svcs {
		byName[s.Name] = s
	}
	for _, d := range res.Deployments {
		started[d.Service] = d
	}
	for _, c := range res.Applied {
		created[c.Target] = created[c.Target] || (c.Action == "create" && c.Kind == "service")
	}
	for _, m := range p.MissingRepos {
		missing[m.Service] = m.Repo
	}
	for _, n := range names {
		s, src := byName[n], f.service(n).Source
		d := deployed{Service: n, Svc: s.Svc}
		done := started[n]
		switch {
		case done.Dep != "":
			d.Dep = done.Dep
		case missing[n] != "":
			d.Error = "Dispra Cloud can't read " + missing[n] + " on GitHub. Connect it with `dcloud github connect " + missing[n] + "`."
		case done.Error != "" && (src == nil || src.Path == ""): // a folder is ours to upload, anything else went wrong
			d.Error = done.Error
		case s.Svc == "":
			d.Error = "It isn't in " + a.envNm + " yet."
		case src == nil && (created[n] || (!asked && s.Dep == "")):
			d.Error = "It has no source to build: add source: to it in " + filepath.Base(f.path) + "."
		default:
			if d.Dep, err = a.startDeploy(s, folder, f.path); err != nil {
				return list, err
			}
		}
		if d.Error != "" {
			if !a.JSON {
				a.P.Warn(n + " was not deployed. " + d.Error)
			}
		} else {
			a.deploying(n, d.Dep, wait)
		}
		list = append(list, d)
	}
	return list, nil
}

// waitAll follows the started deployments until each ends and fills in how; bad when one didn't go live.
func (a *App) waitAll(list []deployed) (bad bool, err error) {
	var refs []depRef
	names := map[string]string{}
	for _, d := range list {
		if d.Dep != "" {
			refs = append(refs, depRef{Svc: d.Svc, Dep: d.Dep})
			names[d.Svc] = d.Service
		}
	}
	states, bad, err := a.waitDeployments(refs, names)
	if err != nil {
		return false, err
	}
	for _, s := range states {
		for i := range list {
			if list[i].Dep == str(s["dep"]) && list[i].Dep != "" {
				list[i].State, list[i].ErrorCode = str(s["state"]), str(s["error_code"])
			}
		}
	}
	return bad, nil
}

// gitNotes is what this folder has that a build from GitHub won't: commits not pushed, changes not committed, a Dockerfile that isn't on the
// branch. It only looks at what git knows here, and only for services built from this folder's own repository.
func (f *deployFile) gitNotes(names []string) []string {
	dir := filepath.Dir(f.path)
	in := func(args ...string) string { return git(append([]string{"-C", dir}, args...)...) }
	notes, seen := []string{}, map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			notes = append(notes, s)
		}
	}
	repo := githubRepo(in("remote", "get-url", "origin"))
	if repo == "" {
		return notes
	}
	current := in("branch", "--show-current")
	for _, n := range names {
		s := f.service(n)
		if s.Source == nil || s.Source.Branch == "" || !strings.EqualFold(githubRepo(s.Source.Repo), repo) {
			continue
		}
		branch := s.Source.Branch
		ref := "refs/remotes/origin/" + branch
		pushed := in("rev-parse", "--verify", "--quiet", ref) != ""
		if current == branch {
			switch ahead := in("rev-list", "--count", ref+"..HEAD"); {
			case !pushed:
				add("the branch " + branch + " isn't pushed: Dispra Cloud builds what is on GitHub.")
			case ahead != "" && ahead != "0":
				what := ahead + " commits that aren't pushed"
				if ahead == "1" {
					what = "1 commit that isn't pushed"
				}
				add(branch + " has " + what + ": Dispra Cloud builds what is on GitHub.")
			}
			if in("status", "--porcelain") != "" {
				add("this folder has changes that aren't committed: the build won't have them.")
			}
		}
		if pushed && (s.Build.Builder == "dockerfile" || s.Build.Dockerfile != "") {
			file := strings.TrimPrefix(path.Join("/", s.Source.RootDir, firstNonEmpty(s.Build.Dockerfile, "Dockerfile")), "/")
			if in("ls-tree", "--full-tree", "--name-only", ref, "--", file) == "" {
				add(n + ": " + file + " isn't on the branch " + branch + " on GitHub, so its build will fail: commit and push it first.")
			}
		}
	}
	return notes
}
