package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/dconfig"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

type fieldChange struct {
	Field string `json:"field"`
	From  any    `json:"from"`
	To    any    `json:"to"`
}

type planChange struct {
	Action string        `json:"action"`
	Kind   string        `json:"kind"`
	Target string        `json:"target"`
	Fields []fieldChange `json:"fields,omitempty"`
}

type configPlan struct {
	Hash      string       `json:"plan_hash"`
	Changes   []planChange `json:"changes"`
	Unmanaged []string     `json:"unmanaged"`
	Warnings  []string     `json:"warnings"`
	// MissingRepos: the services left out because the workspace's GitHub app can't read their repository
	MissingRepos []missingRepo `json:"missing_repos,omitempty"`
}

// configFlags: plan and apply dcloud.yaml against the environment, export the environment as dcloud.yaml, or validate a file offline.
func configFlags(mode string) func(*flag.FlagSet) func(Env, []string) int {
	return func(fs *flag.FlagSet) func(Env, []string) int {
		file := fs.String("f", "", "the dcloud.yaml to read (default: the one here or in a folder above)")
		var prune, noDeploy *bool
		if mode != "config" {
			prune = fs.Bool("prune", false, "also delete what the file leaves out (services, resource groups, variables, addresses, domains, regions; never volumes)")
		}
		if mode == "apply" {
			noDeploy = fs.Bool("no-deploy", false, "apply without deploying the services it changes")
		}
		return func(env Env, args []string) int {
			if mode == "config" {
				switch {
				case arg(args, 0) == "validate" && len(args) == 1:
					return configValidate(env, *file)
				case arg(args, 0) == "export" && len(args) == 1:
					return configExport(env, *file)
				}
				return env.P.Refuse(refusal("usage", "usage: dcloud config export [-f dcloud.yaml] | validate [-f dcloud.yaml]"))
			}
			if len(args) > 0 {
				return env.P.Refuse(refusal("usage", fmt.Sprintf("usage: dcloud %s [-f dcloud.yaml] [--prune]", mode)))
			}
			path, cfg, code := loadConfig(env, *file)
			if code != 0 {
				return code
			}
			env = targetFromFile(env, path, cfg)
			return withTarget(env, func(a *App) error {
				p, err := a.plan(cfg, *prune)
				if err != nil {
					return err
				}
				if p, err = a.connectMissing(cfg, p, *prune, mode == "apply"); err != nil {
					return err
				}
				if mode == "plan" {
					if a.JSON {
						a.P.Result(p)
					} else {
						a.P.Title("Plan of " + path + " for " + a.envNm)
						a.showPlan(p)
					}
					return nil
				}
				return a.apply(cfg, p, *prune, !*noDeploy)
			})
		}
	}
}

// targetFromFile makes the file a command reads (-f, or the one found) the one that says which project and environment it works in.
func targetFromFile(env Env, path string, cfg json.RawMessage) Env {
	t := &fileTarget{}
	_ = json.Unmarshal(cfg, t) // the file was read strictly: both are text
	t.Path = path
	env.File = t
	return env
}

func loadConfig(env Env, file string) (string, json.RawMessage, int) {
	path := file
	if path == "" {
		wd, _ := os.Getwd()
		p, err := dconfig.Find(wd)
		if err != nil {
			return "", nil, env.P.Refuse(refusal("config_not_found", err.Error()))
		}
		if dconfig.IsLegacy(p) {
			env.P.Info("%s", dconfig.RenameHint(p))
		}
		path = p
	}
	cfg, err := dconfig.Load(path)
	if err != nil {
		return path, nil, env.P.Refuse(refusal("invalid_config", err.Error()))
	}
	return path, cfg, 0
}

func configValidate(env Env, file string) int {
	path, _, code := loadConfig(env, file)
	if code != 0 {
		return code
	}
	if env.JSON {
		env.P.Result(map[string]any{"status": "ok", "file": path})
	} else {
		env.P.Done("%s reads well.\n> The server checks the rest: dcloud plan", path)
	}
	return 0
}

// configExport writes the environment as dcloud.yaml: to stdout, or to -f (an existing file is replaced only with --yes).
func configExport(env Env, file string) int {
	return withTarget(env, func(a *App) error {
		var resp struct {
			Config map[string]any `json:"config"`
		}
		if err := a.get("/environments/"+esc(a.env)+"/config", &resp); err != nil {
			return err
		}
		if a.JSON {
			a.P.Result(resp)
			return nil
		}
		y, err := dconfig.ToYAML(resp.Config)
		if err != nil {
			return a.refuse("export_failed", err.Error())
		}
		if file == "" {
			_, err := a.stdout().Write(y)
			return err
		}
		if _, err := os.Stat(file); err == nil && !a.Yes {
			return a.refuse("file_exists", file+" exists: run again with --yes to replace it.")
		}
		if err := os.WriteFile(file, y, 0o644); err != nil {
			return a.refuse("write_failed", err.Error())
		}
		a.done("Wrote %s / %s to %s.", a.projectName(), a.envNm, file)
		return nil
	})
}

func (a *App) plan(cfg json.RawMessage, prune bool) (configPlan, error) {
	var p configPlan
	err := a.do("POST", "/environments/"+esc(a.env)+"/config/plan", map[string]any{"config": cfg, "prune": prune}, &p)
	return p, err
}

// tryPlan is plan without prune, its error left for the caller to read.
func (a *App) tryPlan(cfg json.RawMessage) (configPlan, error) {
	var p configPlan
	err := a.cl.Do(a.ctx, "POST", "/environments/"+esc(a.env)+"/config/plan", map[string]any{"config": cfg, "prune": false}, &p)
	return p, err
}

// applied is what an apply did.
type applied struct {
	Hash        string       `json:"plan_hash"`
	Applied     []planChange `json:"applied"`
	Deployments []deployed   `json:"deployments"`
	Unmanaged   []string     `json:"unmanaged"`
	Warnings    []string     `json:"warnings"`
}

// applyPlan applies exactly the plan p (plan_hash).
func (a *App) applyPlan(cfg json.RawMessage, p configPlan, prune, deploy bool) (applied, error) {
	var res applied
	body := map[string]any{"config": cfg, "plan_hash": p.Hash, "prune": prune, "deploy": deploy}
	err := a.do("POST", "/environments/"+esc(a.env)+"/config/apply", body, &res)
	return res, err
}

// apply shows the plan, asks, then applies exactly that plan (plan_hash: a plan that changed meanwhile is refused, nothing runs).
func (a *App) apply(cfg json.RawMessage, p configPlan, prune, deploy bool) error {
	if len(p.Changes) == 0 {
		if a.JSON {
			a.P.Result(map[string]any{"status": "ok", "plan_hash": p.Hash, "applied": []any{}, "deployments": []any{}, "unmanaged": p.Unmanaged, "warnings": p.Warnings})
		} else {
			a.showPlan(p)
		}
		return nil
	}
	if !a.Yes && a.JSON { // one object: the refusal carries the plan to review
		return fail(a.P.Refuse(out.Refusal{Status: "action_required", Code: "confirmation_required", Action: "confirm",
			Message: fmt.Sprintf("Applying makes %s to %s. Review the plan and run again with --yes.", count(int64(len(shownChanges(p.Changes))), "change", "changes"), a.envNm),
			Extra:   map[string]any{"plan": p}}))
	}
	if !a.JSON {
		a.showPlan(p)
	}
	if err := a.confirm(fmt.Sprintf("Apply %s to %s?", count(int64(len(shownChanges(p.Changes))), "change", "changes"), a.envNm)); err != nil {
		return err
	}
	res, err := a.applyPlan(cfg, p, prune, deploy)
	if err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(map[string]any{"status": "ok", "plan_hash": res.Hash, "applied": res.Applied, "deployments": res.Deployments, "unmanaged": res.Unmanaged, "warnings": res.Warnings})
		return nil
	}
	a.done("Applied %s to %s.", count(int64(len(shownChanges(res.Applied))), "change", "changes"), a.envNm)
	for _, d := range res.Deployments {
		if d.Error != "" {
			a.P.Warn(d.Service + ": " + d.Error)
		} else {
			a.deploying(d.Service, d.Dep, false)
		}
	}
	return nil
}

// shownChanges are the changes as a person reads them: the API makes a new service or volume in several steps (create, then its port, size or
// backups), which are one new thing here.
func shownChanges(changes []planChange) []planChange {
	out, created := []planChange{}, map[string]int{}
	for _, c := range changes {
		k := c.Kind + " " + c.Target
		if i, ok := created[k]; ok && c.Action == "update" {
			out[i].Fields = append(slices.Clone(out[i].Fields), c.Fields...)
			continue
		}
		if c.Action == "create" {
			created[k] = len(out)
		}
		out = append(out, c)
	}
	return out
}

func (a *App) showPlan(p configPlan) {
	w := a.P.PlanWriter()
	if len(p.Changes) == 0 {
		fmt.Fprintln(w, "No changes: the environment matches the file.")
	}
	n := map[string]int{}
	for _, c := range shownChanges(p.Changes) {
		sign := map[string]string{"create": "+", "add": "+", "attach": "+", "link": "+", "unlink": "-", "delete": "-"}[c.Action]
		if sign == "" {
			sign = "~"
		}
		n[sign]++
		fmt.Fprintf(w, "%s %s %s %s\n", sign, c.Action, c.Kind, c.Target)
		for _, f := range c.Fields {
			if sign == "+" { // new: there is no value before
				fmt.Fprintf(w, "    %s: %s\n", f.Field, planValue(f.To))
				continue
			}
			fmt.Fprintf(w, "    %s: %s -> %s\n", f.Field, planValue(f.From), planValue(f.To))
		}
	}
	if len(p.Changes) > 0 {
		fmt.Fprintf(w, "%d to add, %d to change, %d to delete.\n", n["+"], n["~"], n["-"])
	}
	if len(p.Unmanaged) > 0 {
		fmt.Fprintf(w, "Not in the file, left as is (--prune deletes them): %s\n", strings.Join(p.Unmanaged, ", "))
	}
	for _, x := range p.Warnings {
		fmt.Fprintf(w, "warning: %s\n", x)
	}
}

func planValue(v any) string {
	if v == nil || v == "" {
		return "(none)"
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}
