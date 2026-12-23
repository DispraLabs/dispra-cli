package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/dconfig"
	"github.com/DispraLabs/dispra-cli/internal/link"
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
// repository included. It works signed out.
func initFlags(fs *flag.FlagSet) func(Env, []string) int {
	name := fs.String("name", "", "the service's name (default: the repository's or the folder's)")
	port := fs.Int("port", 0, "the port the app listens on (default: the Dockerfile's EXPOSE, else 8080)")
	branch := fs.String("branch", "", "the branch whose pushes deploy it (default: the current one)")
	upload := fs.Bool("upload", false, "deploy by uploading this folder with dcloud deploy, not from GitHub")
	return func(env Env, args []string) int {
		if len(args) > 0 {
			return env.P.Refuse(refusal("usage", "usage: dcloud init [--name web] [--port 3000] [--branch main] [--upload]"))
		}
		a := &App{Env: env}
		wd, err := os.Getwd()
		if err != nil {
			return env.P.Refuse(refusal("error", err.Error()))
		}
		top := git("rev-parse", "--show-toplevel")
		if have := existingConfig(wd, top); have != "" {
			return env.P.Refuse(refusal("file_exists", have+" already describes this repository: add the service to it, then run dcloud deploy."))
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
		text := fmt.Sprintf(`# The services of this environment. dcloud deploy applies them and deploys; dcloud plan only shows what would change.
services:
  %s:
    source: %s
    start: { port: %d }
    size: { cpu: 500m, memory: 512Mi }
`, yamlWord(svc), source, p)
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
		_, _, lerr := link.Find(wd)
		next := []string{}
		if lerr != nil && env.Project == "" {
			next = append(next, "dcloud link")
		}
		next = append(next, "dcloud deploy")
		next = append(next, "dcloud endpoint add "+svc+" public_http --port "+strconv.Itoa(p))
		if a.JSON {
			a.P.Result(map[string]any{"status": "ok", "file": file, "service": svc, "source": kind, "repo": repo, "branch": br, "root_dir": sub, "port": p, "next": next})
			return 0
		}
		a.say("Wrote %s:\n\n%s\nNext:", file, text)
		for _, n := range next {
			a.say("  %s", n)
		}
		if kind == "github" {
			a.say("Commit and push first: Dispra Cloud builds what is on GitHub. A push to %s then deploys %s.", br, svc)
		}
		return 0
	}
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
