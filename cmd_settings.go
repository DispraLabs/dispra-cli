package main

import (
	"flag"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/out"
)

// serviceSettings is the part of GET /services/{svc}/settings that dcloud settings shows; dcloud scale shows the rest.
type serviceSettings struct {
	Generation    flexNum  `json:"generation"`
	SourceKind    string   `json:"source_kind"`
	RepoID        string   `json:"repo_id"`
	Branch        string   `json:"branch"`
	RootDir       string   `json:"root_dir"`
	WatchPaths    []string `json:"watch_paths"`
	ImageRef      string   `json:"image_ref"`
	Builder       string   `json:"builder"`
	Dockerfile    string   `json:"dockerfile_path"`
	BuildCmd      string   `json:"build_cmd"`
	StartCmd      string   `json:"start_cmd"`
	RestartPolicy string   `json:"restart_policy"`
	MaxRestarts   flexNum  `json:"max_restarts"`
	HealthPath    string   `json:"healthcheck_path"`
	HealthPort    flexNum  `json:"healthcheck_port"`
}

// settingsFlags: `dcloud settings <service>` shows where a service comes from and how it is built and started; with flags it changes only what
// is named. An empty value clears a setting.
func settingsFlags(fs *flag.FlagSet) func(Env, []string) int {
	repo := fs.String("repo", "", "the GitHub repository, owner/name (dcloud github lists the ones Dispra can read)")
	branch := fs.String("branch", "", "the branch whose pushes deploy it")
	root := fs.String("root-dir", "", "the folder of the repository to build (empty: the whole repository)")
	watch := fs.String("watch-paths", "", "optional: only pushes that change one of these paths deploy it, comma-separated (apps/api,packages/shared); empty: every push")
	builder := fs.String("builder", "", "dockerfile or railpack (detects how to build)")
	dockerfile := fs.String("dockerfile", "", "the Dockerfile, relative to the root folder")
	build := fs.String("build-command", "", "the build command, with railpack (empty: detected)")
	start := fs.String("start-command", "", "the start command (empty: the image's)")
	health := fs.String("health-path", "", "the health check path, like /healthz (empty: a TCP check)")
	healthPort := fs.String("health-port", "", "the port the health check goes to, 1 to 65535 (empty: the port of the web address)")
	restart := fs.String("restart", "", "when it stops: always, on-failure or never")
	maxRestarts := fs.Int("max-restarts", 0, "restarts in a row before it stays stopped, 0 to 100 (0 is the default, 10)")
	redeploy := fs.Bool("redeploy", false, "deploy now when the change needs it")
	return func(env Env, args []string) int {
		given := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
		if len(args) > 1 {
			return env.P.Refuse(refusal("usage", "usage: dcloud settings <service> [flags]"))
		}
		body := map[string]any{}
		for _, x := range []struct {
			flag, key string
			v         *string
		}{{"branch", "branch", branch}, {"root-dir", "root_dir", root}, {"dockerfile", "dockerfile_path", dockerfile}, {"build-command", "build_cmd", build},
			{"start-command", "start_cmd", start}, {"health-path", "healthcheck_path", health}} {
			if given[x.flag] {
				body[x.key] = strings.TrimSpace(*x.v)
			}
		}
		if given["health-port"] {
			if v := strings.TrimSpace(*healthPort); v == "" {
				body["healthcheck_port"] = nil
			} else if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 65535 {
				return env.P.Refuse(refusal("invalid_healthcheck_port", "--health-port is a port from 1 to 65535, or empty."))
			} else {
				body["healthcheck_port"] = n
			}
		}
		if given["watch-paths"] {
			paths, msg := watchPaths(*watch)
			if msg != "" {
				return env.P.Refuse(refusal("invalid_watch_paths", msg))
			}
			body["watch_paths"] = paths
		}
		if given["builder"] {
			if *builder != "dockerfile" && *builder != "railpack" {
				return env.P.Refuse(refusal("invalid_builder", "--builder is dockerfile or railpack."))
			}
			body["builder"] = *builder
		}
		if given["restart"] {
			p := strings.ReplaceAll(*restart, "-", "_")
			if p != "always" && p != "on_failure" && p != "never" {
				return env.P.Refuse(refusal("invalid_restart_policy", "--restart is always, on-failure or never."))
			}
			body["restart_policy"] = p
		}
		if given["max-restarts"] {
			if *maxRestarts < 0 || *maxRestarts > 100 {
				return env.P.Refuse(refusal("invalid_max_restarts", "--max-restarts is a whole number from 0 to 100."))
			}
			body["max_restarts"] = *maxRestarts
		}
		if *redeploy && len(body) == 0 && !given["repo"] {
			return env.P.Refuse(refusal("usage", "Give a setting to change with --redeploy. To deploy the live build again: dcloud redeploy <service>."))
		}
		return withTarget(env, func(a *App) error {
			svc, err := a.service(arg(args, 0))
			if err != nil {
				return err
			}
			var set serviceSettings
			if err := a.get("/services/"+esc(svc.Svc)+"/settings", &set); err != nil {
				return err
			}
			if given["repo"] {
				id, err := a.repoID(*repo)
				if err != nil {
					return err
				}
				body["repo_id"] = id
			}
			if len(body) == 0 {
				return a.showSettings(svc, set)
			}
			body["base_generation"] = set.Generation
			if *redeploy {
				body["redeploy"] = 1
			}
			var res map[string]any
			if err := a.do("PATCH", "/services/"+esc(svc.Svc)+"/settings", body, &res); err != nil {
				return err
			}
			if a.JSON {
				res["service"] = svc.Name
				a.P.Result(res)
				return nil
			}
			switch res["apply"] {
			case "needs_redeploy":
				a.done("%s: saved. It applies at the next deployment.\n> Deploy it now: dcloud deploy %s", svc.Name, svc.Name)
			case "deploy_started":
				a.done("%s: saved, deploying (%v).", svc.Name, res["dep"])
			default:
				a.done("%s: applied.", svc.Name)
			}
			return nil
		})
	}
}

// watchPaths reads a comma-separated list, never nil: an empty list deploys on every push. The second value says what is wrong.
func watchPaths(v string) ([]string, string) {
	paths := []string{}
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if strings.HasPrefix(p, "/") || path.Clean(p) == ".." || strings.HasPrefix(path.Clean(p), "../") {
			return nil, fmt.Sprintf("%s: watch paths are relative to the repository, without '..'.", p)
		}
		paths = append(paths, p)
	}
	if len(paths) > 20 {
		return nil, "At most 20 watch paths."
	}
	return paths, ""
}

// repoID is the id of a repository the workspace's GitHub connection can read, by owner/name.
func (a *App) repoID(name string) (string, error) {
	repos, err := a.githubRepoList()
	if err != nil {
		return "", err
	}
	for _, r := range repos {
		if strings.EqualFold(r.FullName, strings.TrimSpace(name)) {
			return r.RepoID, nil
		}
	}
	return "", a.refuse("github_not_connected", fmt.Sprintf("Dispra can't read the repository %q. Connect it: dcloud github connect %s", name, name))
}

func (a *App) showSettings(svc service, set serviceSettings) error {
	if a.JSON {
		var raw map[string]any
		if err := a.get("/services/"+esc(svc.Svc)+"/settings", &raw); err != nil {
			return err
		}
		raw["service"] = svc.Name
		a.P.Result(raw)
		return nil
	}
	fields := []out.Field{}
	add := func(name, v string) { fields = append(fields, out.Field{Name: name, Value: v}) }
	switch set.SourceKind {
	case "repo":
		repo := set.RepoID
		if repos, err := a.githubRepoList(); err == nil { // the settings carry the id; without the list, show that
			for _, r := range repos {
				if r.RepoID == set.RepoID {
					repo = r.FullName
				}
			}
		}
		add("Repository", repo)
		add("Branch", set.Branch)
		add("Root folder", firstNonEmpty(set.RootDir, "the whole repository"))
		if len(set.WatchPaths) > 0 {
			add("Deploys on", "pushes that change "+strings.Join(set.WatchPaths, ", "))
		} else {
			add("Deploys on", "every push")
		}
	case "image":
		add("Image", set.ImageRef)
	default:
		add("Source", "a folder dcloud deploy uploads")
	}
	if set.SourceKind != "image" {
		if set.Builder == "railpack" {
			add("Build", firstNonEmpty(set.BuildCmd, "detected from the code"))
		} else {
			add("Build", firstNonEmpty(set.Dockerfile, "Dockerfile"))
		}
	}
	add("Start", firstNonEmpty(set.StartCmd, "the image's command"))
	check := firstNonEmpty(set.HealthPath, "TCP")
	if set.HealthPort > 0 {
		check += fmt.Sprintf(" on port %d", int(set.HealthPort))
	}
	add("Health check", check)
	restarts := strings.ReplaceAll(firstNonEmpty(set.RestartPolicy, "always"), "_", " ")
	if set.RestartPolicy != "never" {
		n := int(set.MaxRestarts)
		if n == 0 {
			n = 10 // the default of Dispra Cloud
		}
		restarts += fmt.Sprintf(", stops after %d in a row", n)
	}
	add("Restarts", restarts)
	a.card(svc.Name, fields...)
	return nil
}
