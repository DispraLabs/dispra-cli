package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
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
			prune = fs.Bool("prune", false, "also delete what the file leaves out (services, groups, variables, domains, regions; never volumes)")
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
			env = targetFromFile(env, cfg)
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
						a.say("Plan of %s for %s:", path, a.envNm)
						a.showPlan(p)
					}
					return nil
				}
				return a.apply(cfg, p, *prune, !*noDeploy)
			})
		}
	}
}

// targetFromFile: the file's own project and environment (dcloud.yaml's project: and environment:) are the target when no flag names
// one, ahead of the folder's link: the server refuses a file applied anywhere else anyway.
func targetFromFile(env Env, cfg json.RawMessage) Env {
	var f struct {
		Project     string `json:"project"`
		Environment string `json:"environment"`
	}
	if json.Unmarshal(cfg, &f) != nil {
		return env
	}
	if env.Project == "" && f.Project != "" {
		env.Project = f.Project
	}
	if env.Env == "" && f.Environment != "" {
		env.Env = f.Environment
	}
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
		env.P.Info("%s reads well. The server checks the rest: dcloud plan.", path)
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
		a.say("Wrote %s / %s to %s.", firstNonEmpty(a.prjNm, a.prj), a.envNm, file)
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
			Message: fmt.Sprintf("Applying makes %d changes to %s. Review the plan and run again with --yes.", len(p.Changes), a.envNm),
			Extra:   map[string]any{"plan": p}}))
	}
	if !a.JSON {
		a.showPlan(p)
	}
	if err := a.confirm(fmt.Sprintf("Apply %d changes to %s?", len(p.Changes), a.envNm)); err != nil {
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
	a.say("Applied %d changes to %s.", len(res.Applied), a.envNm)
	for _, d := range res.Deployments {
		if d.Error != "" {
			a.say("  %s: %s", d.Service, d.Error)
		} else {
			a.say("  %s: deploying (%s). Follow it: dcloud logs %s --build %s", d.Service, d.Dep, d.Service, d.Dep)
		}
	}
	return nil
}

func (a *App) showPlan(p configPlan) {
	w := a.stdout()
	if len(p.Changes) == 0 {
		fmt.Fprintln(w, "No changes: the environment matches the file.")
	}
	for _, c := range p.Changes {
		sign := map[string]string{"create": "+", "add": "+", "attach": "+", "delete": "-"}[c.Action]
		if sign == "" {
			sign = "~"
		}
		fmt.Fprintf(w, "%s %s %s %s\n", sign, c.Action, c.Kind, c.Target)
		for _, f := range c.Fields {
			fmt.Fprintf(w, "    %s: %s -> %s\n", f.Field, planValue(f.From), planValue(f.To))
		}
	}
	if len(p.Unmanaged) > 0 {
		fmt.Fprintf(w, "Not in the file, left as is (--prune deletes them): %s\n", strings.Join(p.Unmanaged, ", "))
	}
	for _, x := range p.Warnings {
		fmt.Fprintf(w, "warning: %s\n", x)
	}
}

func planValue(v any) string {
	if v == nil {
		return "(none)"
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}
