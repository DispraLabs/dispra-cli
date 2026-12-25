# dcloud

The Dispra Cloud CLI, for people and for AI agents (Claude Code, Cursor). Docs: https://docs.dispralabs.com

## Install

Homebrew (macOS, Linux):

    brew install dispralabs/tap/dcloud

Install script (macOS, Linux):

    curl -fsSL https://dispralabs.com/downloads/dcloud-cli.sh | sh

The script downloads the latest release for your system, checks it against the release's `checksums.txt`, and puts `dcloud` in
`/usr/local/bin` (or `~/.local/bin` when that is not writable). Pin a version with `DCLOUD_VERSION=1.0.0`, or choose the folder
with `DCLOUD_INSTALL_DIR=...`:

    curl -fsSL https://dispralabs.com/downloads/dcloud-cli.sh | DCLOUD_VERSION=1.0.0 sh

Windows, in PowerShell (no administrator needed; open a new terminal afterwards):

    $dir = "$env:LOCALAPPDATA\Programs\dcloud"
    $arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
    $url = "https://github.com/DispraLabs/dispra-cli/releases/latest/download/dcloud_windows_$arch.zip"
    Invoke-WebRequest $url -OutFile "$env:TEMP\dcloud.zip"
    Expand-Archive "$env:TEMP\dcloud.zip" $dir -Force
    $path = [Environment]::GetEnvironmentVariable("Path", "User")
    [Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User")

Or download the zip from the [latest release](https://github.com/DispraLabs/dispra-cli/releases/latest) and put `dcloud.exe` on your `PATH`.

Upgrade with `dcloud upgrade` (the latest release) or `dcloud upgrade 1.0.0` (a given version): it downloads the release for your
system, checks it against `checksums.txt` and replaces itself. A Homebrew install says to run `brew upgrade dcloud` instead.
`dcloud upgrade --check` only says whether a newer version exists. Every few hours dcloud checks for a new release in the
background. When there is one, a line after every 5 to 7 commands reminds you, in a terminal only; never with `--json`, in a pipe, in
agent mode or CI, or with `DCLOUD_NO_UPDATE_CHECK=1`.

## Uninstall

    dcloud logout                                      # ends the session and removes the sign-in (from the keychain, or the folder below)
    brew uninstall dcloud                              # or, after the install script: rm "$(which dcloud)"
    rm -rf ~/Library/Application\ Support/dcloud       # macOS; Linux: ~/.config/dcloud

Windows, in PowerShell:

    dcloud logout
    $dir = "$env:LOCALAPPDATA\Programs\dcloud"
    Remove-Item $dir -Recurse
    Remove-Item "$env:APPDATA\dcloud" -Recurse
    $path = [Environment]::GetEnvironmentVariable("Path", "User") -split ";" | Where-Object { $_ -ne $dir }
    [Environment]::SetEnvironmentVariable("Path", ($path -join ";"), "User")

Projects keep running and `dcloud.yaml` files stay.

## Get started

    dcloud login              # sign in through the browser
    dcloud init               # write dcloud.yaml: this folder's project, environment and first service
    dcloud status             # the environment's services
    dcloud deploy --wait      # deploy and follow it until it is live
    dcloud delete <service>   # delete a service for good (asks first; its volumes stay)
    dcloud projects           # the workspace's projects; dcloud project create|show|update|delete works on them
    dcloud credits            # the workspace's credits; dcloud credits warn 500 sets when it is warned that they are low
    dcloud partner            # for Dispra partners: what you earned; also partner customers, payouts, payout <id> and page
    dcloud help               # every command

`dcloud.yaml` says which project and environment a folder works in. Every command run in that folder, or below it, uses them:

    version: 1
    project: prj_01jdk3m9x2v7c4q8w5n6b1t0ra # Shop
    environment: production

`project:` is the project's id (`dcloud projects` lists them). `--project` and `--env` pick others for one command. To use one file for
several environments, leave `environment:` out and pass `--env` each time.

`dcloud init` writes the file from the folder you are in: it asks for the project (or creates a new one) and environment, and takes the GitHub repository, branch,
name and port from the folder. Move with the arrow keys, or type to filter; a name you have no project for is offered as a new one, and
signed out it offers to sign in first. In a folder whose `dcloud.yaml` names no project, it only adds those lines (from the folder's old
`dcloud link`, if it had one: `link` and `.dcloud/` are gone since 0.14). Then deploy it:

    dcloud deploy

`dcloud deploy` compares `dcloud.yaml` with the environment. When the file changes something, it shows what, asks once, applies it and
deploys every service of the file; when nothing changed, it only deploys. `dcloud deploy api` does the same for one service. It never
deletes anything. `--yes` skips the question (CI, agents) and `--no-apply` leaves the file out of it. `dcloud plan` only shows the
changes, and `dcloud apply` only applies them (`--prune` also deletes what the file leaves out).

A service built from GitHub deploys on every push to its branch once Dispra can read the repository:

    dcloud github connect     # connect this folder's origin: opens the browser, then goes on here
    dcloud github             # the repositories Dispra can deploy

`dcloud deploy`, `dcloud plan` and `dcloud apply` notice a repository in `dcloud.yaml` that isn't connected yet and offer the same.

Start from a template on the [Marketplace](https://dispralabs.com/cloud/templates):

    dcloud templates postgres          # search (--tag t filters)
    dcloud template <slug>             # what it creates and the variables you'll need to set (--docs [path] for its docs)
    dcloud import <slug> --wait        # shows the preview, asks for the values it needs, imports, and follows every deployment
                                       # (--set <service>.NAME=value gives one without asking)
    dcloud imports                     # the environment's past imports

In CI, set `DCLOUD_TOKEN` to a developer key instead of signing in. The committed `dcloud.yaml` says the rest.

## Versions

dcloud follows [semantic versioning](https://semver.org). Within 1.x, a command, flag, exit code or `--json` field you use keeps working:
new ones are added, and a change that would break a script waits for 2.0. The words and layout people see are not part of that, so
scripts use `--json`. Pin a version in CI with `DCLOUD_VERSION`.

`dcloud.yaml` has a version of its own, that of its format. `version: 1` is the only one today, and a file without it is read as
version 1, for good. New optional keys are added inside version 1; a change to what a file already says would be version 2, and files
that say 1 keep working. dcloud before 1.0 doesn't know the key: upgrade it, or leave the line out.

## What it prints

For people, dcloud answers in words: one line when a change is done (`✓ Signed out.`), an object as a title with a line per field, a list as a table, and the
next command to run where there is one. Ids are always shown whole and nothing is boxed in, so any of it can be selected and pasted into
an AI assistant or a ticket. On a terminal, states have a colour (green is well, yellow is on its way, red needs a look), and a table too
wide for the window becomes one block per row. In a pipe or a file the same words come out plain. `NO_COLOR=1` turns the colours off.

JSON is for scripts: add `--json` to any command. `dcloud api` is the one command that always prints the API's own answer.

## AI coding agents

`dcloud agents` writes the instructions Claude Code, Codex, Cursor and other agents read into the repository: a block in
`AGENTS.md`, and an `@AGENTS.md` import in `CLAUDE.md` when the repository has one (or with `--claude`). The block tells the agent
to call dcloud with `--json`, how to read refusals, the deploy loop (status, deploy, logs, fix), variables, domains,
`dcloud.yaml` and importing templates, what not to run on production without asking, and that `dcloud.yaml` names the project and environment. It sits between
`<!-- dcloud:start -->` and `<!-- dcloud:end -->`: running `dcloud agents` again replaces it and leaves the rest of the file alone.
`dcloud agents --print` writes it to stdout instead. No sign-in needed.

    dcloud agents

### Claude Code plugin

This repository is also a Claude Code plugin marketplace. The `dcloud` plugin adds a skill, so Claude Code knows the Dispra
workflow (install, sign-in, the deploy loop, logs, variables, domains, safety) without being told, plus `/dcloud:deploy [service]`
and `/dcloud:logs [service] [search]`. In Claude Code:

    /plugin marketplace add DispraLabs/dispra-cli
    /plugin install dcloud@dispra

From a terminal: `claude plugin marketplace add DispraLabs/dispra-cli && claude plugin install dcloud@dispra`. Update it with
`/plugin marketplace update dispra`.

## Agent contract

- `--json` / `--yes` work before or after the subcommand.
- With `--json`: one JSON object per line on stdout; human text on stderr.
- Refusals: `{"status":"refused|action_required|login_required","code","message","action","action_url"}`. `code` is UPPER_SNAKE: the API's business code (`DEPLOYMENT_NOT_FOUND`, `KEY_INVALID`) when the API refused, or dcloud's own (`CONFIRMATION_REQUIRED`).
- Exit codes: 0 done, 1 error, 2 the person must act.
- Agent mode (never prompts, never long-polls): `CLAUDECODE=1`, `DCLOUD_AGENT=1` (or `DISPRA_AGENT=1`), or stdin not a terminal.
  `--yes` does not turn it on.

## Environment

- `DCLOUD_TOKEN` - a developer key, used instead of the sign-in (CI).
- `DCLOUD_API_URL` (or `DISPRA_API_URL`) - API base, default `https://api.dispralabs.com`. Must be `https` unless the host is
  `localhost`, `127.0.0.1` or `::1`.
- `DCLOUD_APP_URL` - the dashboard, default `https://cloud.dispralabs.com`. Links to connect GitHub are opened only on this address.
- `DCLOUD_AGENT=1` - force agent mode.
- `DCLOUD_DEBUG=1` - print one line per API request to stderr: method, route, status, time, the server's request id and this run's
  trace id. Never a token or a query string.
- `NO_COLOR=1` - no colours.
- `DCLOUD_NO_UPDATE_CHECK=1` - no check for a new release and no reminder to upgrade.

Every request of one run carries the same `X-Trace-Id` and the flow `cli.<command>:<key>` (`X-Flow`), so the server files a run's
calls together. A failed call's `request_id` is in the `--json` refusal (and in the message for a server error): quote it to support.

## Build and test

    go build -ldflags "-X main.version=1.0.0" -o dcloud .
    go test ./... && go vet ./...

## Release

Push a tag: `git tag v1.0.0 && git push origin v1.0.0`. The release workflow (GoReleaser) builds every platform, publishes the
GitHub release with `checksums.txt`, and attaches the Homebrew formula (`dcloud.rb`), which [DispraLabs/homebrew-tap](https://github.com/DispraLabs/homebrew-tap) copies within 30 minutes (or run its `sync` workflow).

The plugin's `version` in `plugins/dcloud/.claude-plugin/plugin.json` pins what Claude Code installs: raise it when the plugin
changes (validate with `claude plugin validate .` and `claude plugin validate plugins/dcloud`).

## License

Apache License 2.0: see [LICENSE](LICENSE) and [NOTICE](NOTICE). Copyright 2026 Dispra Labs (OPC) Private Limited.
