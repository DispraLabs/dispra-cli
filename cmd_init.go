package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/dconfig"
	"github.com/DispraLabs/dispra-cli/internal/out"
	"github.com/DispraLabs/dispra-cli/internal/pick"
)

var (
	initName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`) // a service's name, as the server takes it
	initPlain  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._/-]*$`)
	initBranch = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,255}$`)
	initExpose = regexp.MustCompile(`(?im)^\s*EXPOSE\s+(\d{1,5})`)
	notInName  = regexp.MustCompile(`[^a-z0-9-]+`)
)

// initFlags writes a first dcloud.yaml from the folder: the GitHub repository of its origin remote and the current branch (or the folder
// itself, uploaded by dcloud deploy), a service name and a port. It only writes the file: dcloud deploy does the rest, connecting the
// repository included. The file names the project and environment it is for: --project and --env, or the ones a person picks. Signed out it
// offers to sign in, else leaves them out, and a later run adds them: that is all init does to a file that is there and names no project.
func initFlags(fs *flag.FlagSet) func(Env, []string) int {
	name := fs.String("name", "", "the service's name (default: the repository's or the folder's)")
	port := fs.Int("port", 0, "the port the app listens on (default: the Dockerfile's EXPOSE, else 8080)")
	branch := fs.String("branch", "", "the branch whose pushes deploy it (default: the current one)")
	upload := fs.Bool("upload", false, "deploy by uploading this folder with dcloud deploy, not from GitHub")
	return func(env Env, args []string) int {
		if len(args) > 0 {
			return env.P.Refuse(refusal("usage", "usage: dcloud init [--project <project>] [--env name] [--name web] [--port 3000] [--branch main] [--upload]"))
		}
		env.Stdin = bufio.NewReader(env.Stdin) // one reader for the questions of both Apps below
		a := &App{Env: env}
		wd, err := os.Getwd()
		if err != nil {
			return env.P.Refuse(refusal("error", err.Error()))
		}
		canAsk := !env.AgentMode && !env.JSON && !env.Yes
		signIn := func() bool { // a person signs in on the way; without a sign-in the file is written without a project
			if signedIn(env) {
				return true
			}
			return canAsk && env.Project == "" && a.askYes("You aren't signed in. Sign in now, to choose a project?") && cmdLogin(env, false, 90*time.Second) == 0
		}
		top := git("rev-parse", "--show-toplevel")
		if have := existingConfig(wd, top); have != "" {
			if prj, _, err := dconfig.Target(have); err == nil && prj == "" {
				signIn()
				return initTarget(env, have)
			}
			return env.P.Refuse(refusal("file_exists", have+" already describes this repository: add the service to it, then run dcloud deploy. To work in another project, change its project: and environment:."))
		}
		var to *chosenTarget
		if signIn() || env.Project != "" {
			if code := withApp(env, func(a *App) (err error) { to, err = a.chooseTarget(wd, ""); return err }); code != 0 {
				return code
			}
		}

		repo, sub, br := "", "", ""
		if !*upload {
			if repo = githubRepo(gitOrigin()); repo != "" {
				sub = strings.TrimSuffix(git("rev-parse", "--show-prefix"), "/")
				br = firstNonEmpty(*branch, git("branch", "--show-current"), strings.TrimPrefix(git("symbolic-ref", "--short", "refs/remotes/origin/HEAD"), "origin/"), "main")
				if !initBranch.MatchString(br) {
					return env.P.Refuse(refusal("invalid_branch", "Dispra can't follow the branch "+strconv.Quote(br)+": name another with --branch."))
				}
			} else {
				a.say("This folder's origin isn't a GitHub repository, so dcloud deploy uploads the folder.")
			}
		}
		svc := *name
		if svc == "" {
			def := filepath.Base(wd)
			if repo != "" && sub == "" {
				_, def, _ = strings.Cut(repo, "/")
			}
			svc = a.ask("Service name", serviceName(def))
		}
		if !initName.MatchString(svc) {
			return env.P.Refuse(refusal("invalid_name", "A service's name has letters, digits, - and _, up to 63 of them: pass --name."))
		}
		p := *port
		if p == 0 {
			if p, err = strconv.Atoi(a.ask("Port the app listens on", strconv.Itoa(exposedPort(wd)))); err != nil {
				p = -1
			}
		}
		if p < 1 || p > 65535 {
			return env.P.Refuse(refusal("invalid_port", "The port is a number from 1 to 65535: pass --port."))
		}

		source, kind := "{ path: . }", "upload"
		if repo != "" {
			source, kind = "{ repo: "+yamlWord(repo)+", branch: "+yamlWord(br), "github"
			if sub != "" {
				source += ", root_dir: " + yamlWord(sub)
			}
			source += " }"
		}
		target := ""
		if to != nil {
			target = dconfig.TargetLines(to.Project, to.Name, to.Environment) + "\n"
		}
		text := fmt.Sprintf(`%s# The services of this environment. dcloud deploy applies them and deploys; dcloud plan only shows what would change.
services:
  %s:
    source: %s
    start: { port: %d }
    size: { cpu: 500m, memory: 512Mi }
`, target, yamlWord(svc), source, p)
		if _, err := dconfig.Parse([]byte(text)); err != nil {
			return env.P.Refuse(refusal("error", err.Error()))
		}
		file := filepath.Join(wd, dconfig.FileName)
		f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			_, err = f.WriteString(text)
			err = errors.Join(err, f.Close())
		}
		if err != nil {
			return env.P.Refuse(refusal("write_failed", err.Error()))
		}
		next := []string{}
		if to == nil {
			next = append(next, "dcloud login", "dcloud init") // the second adds the project to the file
		}
		next = append(next, "dcloud deploy")
		next = append(next, "dcloud endpoint add "+svc+" public_http --port "+strconv.Itoa(p))
		if a.JSON {
			res := map[string]any{"status": "ok", "file": file, "service": svc, "source": kind, "repo": repo, "branch": br, "root_dir": sub, "port": p, "next": next}
			if to != nil {
				res["project"], res["project_name"], res["environment"] = to.Project, to.Name, to.Environment
			}
			a.P.Result(res)
			return 0
		}
		a.done("Wrote %s", file)
		look := a.P.ErrLook
		a.P.Info("\n%s\n\n%s", look.Dim(strings.TrimSpace(text)), look.Bold("Next"))
		for _, n := range next {
			a.say("> %s", n)
		}
		if kind == "github" {
			a.say("Commit and push first: Dispra Cloud builds what is on GitHub. A push to %s then deploys %s.", br, svc)
		}
		return 0
	}
}

// chosenTarget is the project and environment init writes: the project's id, and its name for people; the environment by name.
type chosenTarget struct{ Project, Name, Environment string }

// signedIn: this device has a sign-in, or DCLOUD_TOKEN is set. It asks nothing of the server and says nothing.
func signedIn(env Env) bool {
	env.P = out.Printer{Out: io.Discard, Err: io.Discard}
	a, err := open(env)
	a.close()
	return err == nil
}

// chooseTarget is --project and --env, else what `dcloud link` (before 0.14) saved for this folder, else what a person picks or creates. environment is what the file already says, if anything.
func (a *App) chooseTarget(dir, environment string) (*chosenTarget, error) {
	want, wantEnv := a.Project, firstNonEmpty(a.Env.Env, environment)
	if old := oldLink(dir); want == "" && old.Project != "" {
		want, wantEnv = old.Project, firstNonEmpty(wantEnv, old.Environment)
	}
	var p project
	var err error
	switch {
	case want != "" && !strings.HasPrefix(want, "prj_") && !a.key && !a.AgentMode && !a.JSON:
		if p, err = a.namedOrNew(want); err != nil {
			return nil, err
		}
	case want != "":
		if p, err = a.projectByName(want); err != nil {
			return nil, err
		}
	case a.key:
		return nil, a.refuse("project_required", "A project key works in one project: pass --project prj_... (Project settings > Developer shows it).")
	default:
		if p, err = a.pickProject(filepath.Base(dir)); err != nil {
			return nil, err
		}
	}
	a.prj = p.Prj
	envs, err := a.environments()
	if err != nil {
		return nil, err
	}
	names := make([]string, len(envs))
	for i, e := range envs {
		names[i] = e.Name
		if wantEnv != "" && (e.Env == wantEnv || strings.EqualFold(e.Name, wantEnv)) {
			return &chosenTarget{p.Prj, p.Name, e.Name}, nil
		}
	}
	if wantEnv != "" || len(envs) == 0 {
		return nil, a.refuse("environment_not_found", fmt.Sprintf("No environment %q in %s (it has: %s).", wantEnv, p.Name, strings.Join(names, ", ")))
	}
	i := 0
	if len(envs) > 1 {
		if i, err = a.choose("Environment", names); err != nil {
			return nil, a.refuse("environment_required", "Pass --env: "+strings.Join(names, ", "))
		}
	}
	return &chosenTarget{p.Prj, p.Name, envs[i].Name}, nil
}

// pickProject is the project a person picks, or a new one made here (def is the name it suggests). With nobody to ask it takes the only
// project there is and never makes one.
func (a *App) pickProject(def string) (project, error) {
	all, err := a.projects()
	if err != nil {
		return project{}, err
	}
	var live []project
	var names []string
	for _, p := range all {
		if p.Deletion == nil {
			live, names = append(live, p), append(names, fmt.Sprintf("%s (%s)", p.Name, p.Prj))
		}
	}
	if a.AgentMode || a.JSON {
		switch len(live) {
		case 0:
			return project{}, a.refuse("no_projects", "Your workspace has no projects yet: create one with dcloud project create <name>, then run dcloud init again.")
		case 1:
			return live[0], nil
		}
		return project{}, a.refuse("project_required", "Pass --project: "+strings.Join(names, "; "))
	}
	i := 0
	if len(live) > 0 {
		m := pick.Menu{Title: "Project", Options: names, Create: "Create a new project"}
		for k, p := range live {
			if serviceName(p.Name) == serviceName(def) { // the folder's namesake is the likely one
				m.Start = k
				break
			}
		}
		var typed string
		if i, typed, err = a.pick(m); err != nil {
			return project{}, a.refuse("project_required", "Pass --project: "+strings.Join(names, "; "))
		}
		if i < len(live) {
			return live[i], nil
		}
		return a.newProject(typed, def)
	}
	a.say("Your workspace has no projects yet, so this makes the first one.")
	return a.newProject("", def)
}

// namedOrNew is the project called name, or, when the workspace has none and the person agrees, a new one.
func (a *App) namedOrNew(name string) (project, error) {
	all, err := a.projects()
	if err != nil {
		return project{}, err
	}
	for _, p := range all {
		if strings.EqualFold(p.Name, name) && p.Deletion == nil {
			return a.projectByName(name)
		}
	}
	if a.Yes || !a.askYes(fmt.Sprintf("Your workspace has no project %q. Create it?", name)) {
		return a.projectByName(name) // says which there are
	}
	return a.newProject(name, name)
}

// newProject creates a project with a person's answers; it asks for the name unless they typed one.
func (a *App) newProject(name, def string) (project, error) {
	if name == "" {
		name = a.ask("New project's name", def)
	}
	r, err := a.choose("Region", []string{"India", "United States"})
	if err != nil {
		return project{}, a.refuse("region_required", "No region chosen, so no project was created.")
	}
	_, prj, err := a.createProject(name, []string{"india", "us"}[r])
	if err != nil {
		return project{}, err
	}
	a.done("Created %s (%s).", name, prj)
	return project{Prj: prj, Name: name}, nil
}

// oldLink is .dcloud/config.json at or above dir, which `dcloud link` wrote before 0.14. Only init reads it, to carry it into dcloud.yaml.
func oldLink(dir string) (l fileTarget) {
	for d := dir; ; {
		if b, err := os.ReadFile(filepath.Join(d, ".dcloud", "config.json")); err == nil {
			_ = json.Unmarshal(b, &l)
			return l
		}
		parent := filepath.Dir(d)
		if parent == d {
			return l
		}
		d = parent
	}
}

// initTarget adds project: and environment: to a dcloud.yaml that names no project.
func initTarget(env Env, file string) int {
	return withApp(env, func(a *App) error {
		_, environment, err := dconfig.Target(file)
		if err != nil {
			return a.refuse("invalid_config", err.Error())
		}
		to, err := a.chooseTarget(filepath.Dir(file), environment)
		if err != nil {
			return err
		}
		if environment != "" && !strings.EqualFold(environment, to.Environment) {
			return a.refuse("environment_mismatch", fmt.Sprintf("%s is for %s, not %s: change its environment: first.", file, environment, to.Environment))
		}
		raw, err := os.ReadFile(file)
		if err == nil {
			raw, err = dconfig.AddTarget(raw, to.Project, to.Name, to.Environment)
		}
		if err != nil {
			return a.refuse("invalid_config", fmt.Sprintf("Couldn't add the project to %s (%s). Add these lines to it:\n%s", file, err, dconfig.TargetLines(to.Project, to.Name, to.Environment)))
		}
		if err := os.WriteFile(file, raw, 0o644); err != nil {
			return a.refuse("write_failed", err.Error())
		}
		return a.result(map[string]any{"status": "ok", "file": file, "project": to.Project, "project_name": to.Name, "environment": to.Environment, "next": []string{"dcloud deploy"}},
			"%s now works in %s / %s.\n> Next: dcloud deploy", file, to.Name, to.Environment)
	})
}

// existingConfig is the dcloud.yaml that already covers wd: in it, or above it in the same git repository. One further up is another's.
func existingConfig(wd, top string) string {
	have, err := dconfig.Find(wd)
	if err != nil {
		return ""
	}
	if dir := filepath.Dir(have); dir == wd || (top != "" && (dir == top || strings.HasPrefix(dir, top+string(filepath.Separator)))) {
		return have
	}
	return ""
}

// ask is one question with a default; nobody to ask (agent mode, --json, --yes) takes the default.
func (a *App) ask(question, def string) string {
	if a.AgentMode || a.JSON || a.Yes {
		return def
	}
	fmt.Fprintf(os.Stderr, "%s [%s]: ", question, def)
	line, _ := a.input().ReadString('\n')
	return firstNonEmpty(strings.TrimSpace(line), def)
}

func serviceName(s string) string {
	s = strings.Trim(notInName.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 63 {
		s = strings.TrimRight(s[:63], "-")
	}
	return firstNonEmpty(s, "web")
}

func exposedPort(dir string) int {
	if b, err := os.ReadFile(filepath.Join(dir, "Dockerfile")); err == nil {
		if m := initExpose.FindSubmatch(b); m != nil {
			if p, err := strconv.Atoi(string(m[1])); err == nil && p > 0 && p <= 65535 {
				return p
			}
		}
	}
	return 8080
}

// yamlWord writes s so that YAML reads it as text (a branch named 1.0 or no would be read as something else).
func yamlWord(s string) string {
	switch strings.ToLower(s) {
	case "y", "n", "yes", "no", "on", "off", "true", "false", "null":
		return strconv.Quote(s)
	}
	if initPlain.MatchString(s) {
		return s
	}
	return strconv.Quote(s)
}
