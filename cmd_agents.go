package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/link"
)

const (
	agentsStart = "<!-- dcloud:start -->"
	agentsEnd   = "<!-- dcloud:end -->"
)

// agentsFlags: dcloud agents writes the instructions AI coding agents read (AGENTS.md; CLAUDE.md too when it exists or with --claude) at the
// repository's root, inside a marked block that a later run replaces. --print writes the block to stdout instead. No sign-in needed.
func agentsFlags(fs *flag.FlagSet) func(Env, []string) int {
	toStdout := fs.Bool("print", false, "write the block to stdout instead of the files")
	claude := fs.Bool("claude", false, "also write CLAUDE.md (an @AGENTS.md import), even if it doesn't exist yet")
	return func(env Env, args []string) int {
		if len(args) > 0 {
			return env.P.Refuse(refusal("usage", "usage: dcloud agents [--print] [--claude]"))
		}
		wd, _ := os.Getwd()
		l, _, err := link.Find(wd)
		if err != nil && !errors.Is(err, link.ErrNotLinked) {
			return env.P.Refuse(refusal("link_unreadable", err.Error()))
		}
		block := agentsBlock(l)
		if *toStdout {
			if env.JSON {
				env.P.Result(map[string]any{"status": "ok", "block": block})
			} else {
				fmt.Fprint(env.P.Out, block)
			}
			return 0
		}
		root := repoRoot(wd)
		files := []map[string]string{}
		write := func(name, content string) bool {
			path := filepath.Join(root, name)
			action, err := upsertBlock(path, content)
			if err != nil {
				env.P.Refuse(refusal("write_failed", err.Error()))
				return false
			}
			files = append(files, map[string]string{"path": path, "action": action})
			return true
		}
		if !write("AGENTS.md", block) {
			return 1
		}
		claudePath := filepath.Join(root, "CLAUDE.md")
		if _, err := os.Stat(claudePath); err == nil || *claude {
			raw, _ := os.ReadFile(claudePath)
			if importsAgents(string(raw)) {
				files = append(files, map[string]string{"path": claudePath, "action": "unchanged"})
			} else if !write("CLAUDE.md", agentsStart+"\n@AGENTS.md\n"+agentsEnd+"\n") {
				return 1
			}
		}
		if env.JSON {
			res := map[string]any{"status": "ok", "files": files}
			if l.Project != "" {
				res["project"], res["environment"] = l.Project, l.Environment
			}
			env.P.Result(res)
			return 0
		}
		for _, f := range files {
			env.P.Info("%s: %s", f["path"], f["action"])
		}
		if l.Project == "" {
			env.P.Info("This folder isn't linked: run `dcloud link`, then `dcloud agents` again to name the project in the block.")
		}
		return 0
	}
}

// repoRoot is the nearest folder at or above dir holding .git (a folder, or a file in a worktree); dir itself outside a repository.
func repoRoot(dir string) string {
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		parent := filepath.Dir(d)
		if parent == d {
			return dir
		}
		d = parent
	}
}

// importsAgents: a CLAUDE.md that already imports AGENTS.md (on a line of its own, outside our block) needs nothing.
func importsAgents(s string) bool {
	if i := strings.Index(s, agentsStart); i >= 0 {
		if j := strings.Index(s[i:], agentsEnd); j >= 0 {
			s = s[:i] + s[i+j+len(agentsEnd):]
		}
	}
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t == "@AGENTS.md" || t == "@./AGENTS.md" {
			return true
		}
	}
	return false
}

// upsertBlock puts block (which starts with agentsStart and ends with agentsEnd and a newline) in the file at path: replacing the marked
// block if there is one, else appended after a blank line; the rest of the file is kept byte for byte. It answers created, updated or
// unchanged.
func upsertBlock(path, block string) (string, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "created", os.WriteFile(path, []byte(block), 0o644)
	}
	if err != nil {
		return "", err
	}
	old := string(raw)
	var next string
	i := strings.Index(old, agentsStart)
	switch {
	case i >= 0:
		j := strings.Index(old[i:], agentsEnd)
		if j < 0 {
			return "", fmt.Errorf("%s has %s but no %s after it: fix or remove the block, then run dcloud agents again", path, agentsStart, agentsEnd)
		}
		end := i + j + len(agentsEnd)
		if strings.HasPrefix(old[end:], "\r\n") {
			end += 2
		} else if strings.HasPrefix(old[end:], "\n") {
			end++
		}
		if strings.Contains(old[end:], agentsStart) {
			return "", fmt.Errorf("%s has more than one %s block: keep one, then run dcloud agents again", path, agentsStart)
		}
		next = old[:i] + block + old[end:]
	case old == "":
		next = block
	case strings.HasSuffix(old, "\n\n"):
		next = old + block
	case strings.HasSuffix(old, "\n"):
		next = old + "\n" + block
	default:
		next = old + "\n\n" + block
	}
	if next == old {
		return "unchanged", nil
	}
	return "updated", os.WriteFile(path, []byte(next), 0o644)
}

// agentsBlock is the instructions block, naming the linked project and environment when there is a link.
func agentsBlock(l link.Link) string {
	var b strings.Builder
	b.WriteString(agentsStart + "\n")
	b.WriteString(`## Dispra Cloud (dcloud)

This project runs on Dispra Cloud. Use ` + "`dcloud`" + `, the Dispra Cloud CLI, to deploy, read logs, and manage variables and domains.
`)
	if l.Project != "" {
		fmt.Fprintf(&b, "\nLinked in `.dcloud/`: project %s (%s), environment %s (%s). Commands use them; `--env <name>` picks another environment.\n",
			firstNonEmpty(l.ProjectName, l.Project), l.Project, firstNonEmpty(l.EnvironmentName, l.Environment), l.Environment)
	} else {
		b.WriteString("\nNot linked yet: `dcloud link --project prj_... --env <name> --json` (or pass `--project` and `--env` to each command).\n")
	}
	b.WriteString(`
How to call it:
- Add ` + "`--json`" + ` to every command: one JSON object per line on stdout. Exit 0 is done, 1 an error, 2 a person must act.
- A refusal is ` + "`{\"status\",\"code\",\"message\",\"action\",\"action_url\"}`" + `. On exit 2 (` + "`action_required`, `login_required`" + `), show the person
  the message and the ` + "`action_url`" + `, and stop. Don't work around it.
- ` + "`confirmation_required`" + ` (exit 2) means the command changes something the person should approve. Add ` + "`--yes`" + ` only after they say so.
- Not signed in: run ` + "`dcloud login --json`" + `. It exits 2 with an ` + "`action_url`" + ` and a ` + "`user_code`" + `: show both to the person, and once
  they have allowed it, run ` + "`dcloud login --json`" + ` again to finish. In a sandbox or CI, the person sets ` + "`DCLOUD_TOKEN`" + ` to a
  project developer key instead.
- ` + "`dcloud help`" + ` lists every command.

Deploy loop:
1. ` + "`dcloud status --json`" + `: the services and their latest deployments.
2. ` + "`dcloud deploy <service> --wait --json`" + `: builds and deploys, then waits until it is live or failed. A service built from
   GitHub builds its branch's latest commit, so commit and push first. When ` + "`dcloud.yaml`" + ` changes something, it stops with
   ` + "`CONFIRMATION_REQUIRED`" + ` and the changes in ` + "`plan`" + `: show them to the person, and add ` + "`--yes`" + ` once they agree. Without a
   service it deploys every service of the file.
3. On failure: ` + "`dcloud logs <service> --build <dep_...> --json`" + ` (the build log), and ` + "`dcloud logs <service> --no-follow -n 200 --json`" + `
   (the running service's log). Fix the cause, then deploy again.
- Without ` + "`--no-follow`" + ` (or ` + "`--page`" + `), ` + "`dcloud logs`" + ` follows the live log and never returns.
- How it runs: ` + "`dcloud metrics <service> --json`" + ` (CPU, memory and network per replica, requests, errors and p95 latency).
- A failed call's ` + "`request_id`" + ` is in the refusal: give it to the person if they contact support. ` + "`DCLOUD_DEBUG=1`" + ` prints every request.
- ` + "`dcloud upgrade --check --json`" + ` says whether a newer dcloud exists; upgrading is the person's call.

Variables, domains and dcloud.yaml:
- ` + "`dcloud vars --json`" + ` lists names, never values. ` + "`dcloud vars set K=V --service <service>`" + ` sets one; ` + "`dcloud redeploy <service>`" + ` applies it.
- Never print, log or commit secret values.
- ` + "`dcloud domain add <service> <domain> --json`" + ` answers the DNS records to create: give them to the person, then run
  ` + "`dcloud domain verify <domain> --json`" + ` once they're set. ` + "`dcloud domains --json`" + ` lists them.
- To use another service's address in a variable, reference its endpoint by name: ` + "`{{ db.$URL.private }}`" + ` (the URL), or
  ` + "`.$HOST`" + `, ` + "`.$PORT`" + `, ` + "`.$PROTOCOL`" + `. ` + "`dcloud domains --json`" + ` shows each endpoint's ` + "`label`" + `. Quote such values in single quotes.
- ` + "`dcloud.yaml`" + ` describes the environment. ` + "`dcloud deploy`" + ` applies it and deploys; ` + "`dcloud plan --json`" + ` only shows what it changes.
- ` + "`GITHUB_NOT_CONNECTED`" + ` (exit 2; ` + "`dcloud plan --json`" + ` lists such repositories in ` + "`missing_repos`" + `): Dispra can't read the GitHub
  repository yet. Show the person the ` + "`action_url`" + `; once they have connected it, run the same command again. ` + "`dcloud github connect owner/repo --json`" + `
  does the same for one repository.
- Templates: ` + "`dcloud templates <words> --json`" + ` searches the Marketplace, ` + "`dcloud template <slug> --json`" + ` reads one, and
  ` + "`dcloud import <slug> --json`" + ` answers the import plan (exit 2): show it to the person, add ` + "`--yes`" + ` once they approve.

Safety: never run destructive commands on production without the person's say-so: ` + "`delete`" + `, ` + "`project delete`" + `, ` + "`rollback`" + `, ` + "`stop`" + `, ` + "`scale`" + ` down,
` + "`vars unset`" + `, ` + "`domain remove`" + `, ` + "`apply --prune`" + `, or deleting anything (` + "`dcloud api DELETE ...`" + `).

Docs: https://docs.dispralabs.com (guides, the CLI, and the developer API). For agents: https://docs.dispralabs.com/llms.txt lists
every page; add ` + "`.md`" + ` to any page's address for its markdown, and https://docs.dispralabs.com/openapi.json is the API spec.
`)
	b.WriteString(agentsEnd + "\n")
	return b.String()
}
