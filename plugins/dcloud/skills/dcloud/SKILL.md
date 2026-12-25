---
name: dcloud
description: Work with Dispra Cloud through dcloud, the Dispra Cloud CLI. Use when the person wants to deploy a service to Dispra Cloud, check what is deployed or why a deployment failed, read build or runtime logs, set or list environment variables, add or verify a custom domain, change dcloud.yaml (plan and apply), connect a GitHub repository, start from a Marketplace template (search and import), or set a repository's Dispra project. Also use when the repository has a dcloud.yaml file, or an AGENTS.md or CLAUDE.md that mentions dcloud.
---

# Dispra Cloud with dcloud

`dcloud` is the Dispra Cloud CLI. Use it, not the dashboard or hand-written API calls, for anything inside a Dispra project:
services, deployments, logs, variables, domains, volumes, environments and `dcloud.yaml`, and for the projects themselves. Inviting
people, buying credits and making developer keys happen on the dashboard (https://cloud.dispralabs.com).

## 1. Make sure dcloud is installed

Run `dcloud --version`. If the command is missing, install it (ask the person first if you are on their own machine):

- macOS or Linux with Homebrew: `brew install dispralabs/tap/dcloud`
- macOS or Linux without Homebrew: `curl -fsSL https://dispralabs.com/downloads/dcloud-cli.sh | sh`
  (installs to `/usr/local/bin`, or `~/.local/bin` when that isn't writable; `DCLOUD_INSTALL_DIR=...` picks the folder)
- Windows: download `dcloud_windows_amd64.zip` (or `_arm64`) from https://github.com/DispraLabs/dispra-cli/releases/latest and
  put `dcloud.exe` on the `PATH`.

## 2. Call it the agent way

- Add `--json` to every command. Each line on stdout is one JSON object; human text goes to stderr.
- Exit codes: `0` done, `1` error, `2` a person must act.
- A refusal looks like `{"status":"refused|action_required|login_required","code":"...","message":"...","action":"...","action_url":"..."}`.
- On exit `2`: show the person the `message` and the `action_url` (if any), and stop. Don't retry or work around it.
- `code: CONFIRMATION_REQUIRED` means the command changes something the person should approve (stop a service, delete
  variables, apply dcloud.yaml, remove a domain). Tell them what will happen; add `--yes` only after they say yes.
- dcloud never prompts when `CLAUDECODE=1` is set (Claude Code sets it), so it never hangs waiting for input.
- `dcloud help` lists every command; `dcloud <command> -h` shows its flags.

## 3. Sign in and name the project

Check with `dcloud status --json`: it answers the services, or a refusal that says what's missing.

- `login_required` on the person's own machine: run `dcloud login --json`. It exits 2 with an `action_url` and a `user_code`.
  Show both to the person and ask them to open the link and allow the device; once they say they have, run `dcloud login --json`
  again: it finishes the sign-in (it waits up to 90 seconds; `--wait 5m` waits longer). They can also run `dcloud login` themselves.
- In a sandbox, CI, or the cloud (no browser): the person sets `DCLOUD_TOKEN` to a developer key, made in the dashboard
  under Workspace settings > Developer. Recommend the least access that works (`read` to look, `deploy` to deploy, `full` only for
  variables, domains and dcloud.yaml) and a key limited to one project and a non-production environment. Never ask them to paste the key into the chat.
- `NO_PROJECT`: `dcloud.yaml` names the project (`project: prj_...`) and `environment:` every command in its folder works in, and
  there is none, or it names no project. Ask the person which to use (`dcloud projects --json` lists them), then
  `dcloud init --project <name or prj_...> --env <name> --json` writes the file, or adds the lines to the one there. `--project` and `--env` on a command override the file.
- `dcloud agents` writes these instructions into the repository's `AGENTS.md` (and `CLAUDE.md`), so other agents get them too.

## 4. The deploy loop

1. `dcloud status --json`: the environment's services, each with its latest deployment and state.
2. A service built from GitHub deploys its branch's latest commit: commit and push first. A service whose `dcloud.yaml` has
   `source: {path: ...}` deploys the folder (`--path` overrides it).
3. `dcloud deploy <service> --wait --json`: starts the deployment and waits until it is `live` or ends otherwise. The last line has
   `status` (`ok` or `failed`), `dep` (the deployment id), `state` and `error_code`. Exit 1 means it didn't go live.
   With a `dcloud.yaml`, deploy first applies what the file changes, so it also creates a service that doesn't exist yet. It then
   stops with `code: CONFIRMATION_REQUIRED` (exit 2) and the changes in `plan`: show them to the person, and run it again with
   `--yes` once they agree. `dcloud deploy` without a service deploys every service of the file (each in `deployments`), and
   `--no-apply` deploys without the file. It never deletes anything. Read `warnings`: they say when commits aren't pushed.
4. On failure, read why:
   - the build: `dcloud logs <service> --build <dep_...> --json`
   - the running service (crashes, failed health checks): `dcloud logs <service> --no-follow -n 200 --json`
   - every service of the environment, build logs and live logs together: `dcloud logs -n 200 --json`
   - search: `dcloud logs <service> --page --search "error" --json`
5. Fix the cause in the code or configuration, push, and deploy again. Stop after a few failed attempts and tell the person what you found.

`dcloud logs <service>` without `--no-follow`, `--page` or `--build` follows the live log forever: don't run it that way.

Is it healthy and how busy is it: `dcloud metrics <service> [--range 1h|3h|24h|7d|30d] --json` gives CPU, memory and network per
replica against its limits, and the requests, errors and p50/p95 latency the edges counted.

Other deployment commands: `dcloud redeploy <service>` (the live build again, for new variables), `dcloud restart <service>`,
`dcloud rollback <service> [dep_...]` (to the one before by default).

Settings: `dcloud settings <service> --json` shows the repository, branch, root folder, watch paths, build and start commands and health
check; flags change them (`--branch`, `--root-dir`, `--start-command`, ...). By default every push to the branch deploys the service. In a
repository with several services, `dcloud settings <service> --watch-paths apps/api,packages/shared` deploys it only when a push changes one
of these paths; `--watch-paths ""` goes back to every push. If `dcloud.yaml` has the service, change it there too
(`source: { repo: acme/shop, branch: main, watch_paths: [apps/api, packages/shared] }`), or the next deploy puts the old value back.

Services and projects: `dcloud delete <service>` deletes a service for good, with its variables, secrets and addresses (its volumes stay;
to only pause it, use `dcloud stop <service>`; take it out of `dcloud.yaml` too, or the next deploy creates it again). `dcloud projects --json` lists the workspace's projects,
`dcloud project create <name>` makes one, `dcloud project update <project> --name <new>` renames it, and
`dcloud project delete <project>` deletes it and everything in it for good. Both deletes answer `CONFIRMATION_REQUIRED` with what goes.

Everything else the dashboard does has a command too:

- Credits: `dcloud credits --json` shows the balance, how long it lasts and the low credit warning (amounts in paise). `dcloud credits warn 500`
  warns the owners below ₹500, `dcloud credits warn off` stops it. Change it only when the person asks.
- Partner program: only for people who are Dispra partners, with their own sign-in (not a developer key). `dcloud partner --json` is what they
  earned (paise), `dcloud partner customers`, `payouts` and `payout <id>` list the rest. Their public page: `dcloud partner page export page.json`,
  edit the file (`about` and each section's `body` are Markdown), `dcloud partner page edit page.json`. Visitors see it only after
  `dcloud partner page publish`: show the person the draft and ask first.
- Deployments: `dcloud deployments <service>` lists them, `dcloud cancel <service>` stops the one under way. `dcloud activity` shows what
  happened in the environment.
- Regions: `dcloud regions <service>`, `dcloud region add|remove <service> india|us` (it is billed in each region).
- Environments: `dcloud env create|rename|delete`. Deleting one deletes everything in it for good.
- Volumes: `dcloud volume show|update|attach|detach|backups|backup|restore|delete|undelete`.
- Webhooks: `dcloud webhooks`, `dcloud webhook create|update|delete|test|deliveries`. `dcloud webhook secret --reveal` prints a secret: only
  when the person asks. Calls made with developer keys: `dcloud calls --filter errors`.
- Resource groups (the dashboard's sections): `dcloud groups`, `dcloud group create|rename|delete|move`.

## 5. Variables, domains, dcloud.yaml

- Variables: `dcloud vars --json` (the environment's) or `dcloud vars --service <service> --json` list names, never values.
  `dcloud vars set KEY=value --service <service>`, `dcloud vars import .env`, `dcloud vars unset KEY`. A running service picks
  up changes at its next deployment: `dcloud redeploy <service>`.
- Never print, log, echo or commit secret values. Prefer asking the person to set secrets themselves.
- A public address: `dcloud endpoint add <service> public_http --port 3000 --name acme-shop` gives
  `https://acme-shop.global.dispracloud.app` (`--name` is optional). For `public_tcp` and `public_udp`, `--region india` sends the traffic
  to one region the service runs in; left out, it goes to the closest one. `dcloud endpoint set <service> <name> --region us` changes it.
  In `dcloud.yaml`: `endpoints: { public: { type: public_http, port: 3000, name: acme-shop } }`.
- Domains: `dcloud domain add <service> <domain> --json` answers the DNS records to create. Give them to the person, then
  `dcloud domain verify <domain> --json` once they're set. `dcloud domains --json` lists them with their state.
- Another service's address in a variable: reference its endpoint by name, `{{ db.$URL.private }}` for the URL, or `.$HOST`,
  `.$PORT`, `.$PROTOCOL` for a part. `dcloud domains --json` shows each endpoint's `label`; `dcloud domain rename <service>
  <name> <new-name>` renames one and rewrites its references. Put such values in single quotes so the shell keeps `$URL`.
- `dcloud.yaml` describes an environment (services, variables, addresses, domains, volumes, buckets and their links, networks). It starts with `version: 1`, the version of its
  format: keep the line, and never write another number (a file without it is version 1 too). `dcloud config validate` checks the file,
  `dcloud init --json --project <project> --env <name> [--name web] [--port 3000]` writes a first one for a repository that has none, and `dcloud config export`
  writes the current environment as one. `dcloud deploy` applies it and deploys; `dcloud plan --json` only shows the changes, and
  `dcloud apply` only applies them. `apply --prune` also deletes what the file leaves out: read its plan first.
- `code: GITHUB_NOT_CONNECTED` (exit 2, from `dcloud deploy`, `dcloud apply` or `dcloud github connect owner/repo --json`): Dispra can't read that GitHub
  repository yet. Show the person the `action_url` and ask them to connect it there; once they say they have, run the same command
  again: it waits up to 90 seconds and goes on. `dcloud plan --json` lists these repositories in `missing_repos`. `--yes`
  goes on without them. `GITHUB_AWAITING_APPROVAL` means their GitHub organisation's owner has to approve the app first.
  `dcloud github --json` lists the repositories Dispra can deploy.

## 6. Start from a template

The Marketplace (https://dispralabs.com/cloud/templates) has ready-made sets of services, volumes, resource groups and variables that
anyone with deploy access can import into an environment.

1. `dcloud templates <search words> --json` (or `--tag <tag>`) lists them; `dcloud template <slug> --json` shows what one
   creates and the variables you'll need to set; `dcloud template <slug> --docs` lists its docs, `--docs <path>` prints one.
2. `dcloud import <slug> --json` answers the plan with `code: CONFIRMATION_REQUIRED` (exit 2): the services and volumes it
   creates (a taken name gets `-2`, `-3`...), resource groups merged into existing ones, shared variables it keeps, variables that need
   values (`needs_values`), and warnings. Show it to the person and ask for those values; after they agree, run
   `dcloud import <slug> --yes --wait --json --set <service>.NAME=value` (one `--set` per value, `NAME=value` for a shared
   variable), which imports and follows every deployment until it is live or failed. A `code: IMPORT_REFUSED` answer says why it can't be imported.
3. A service that still misses a value is created but not deployed. Set it (`dcloud vars set KEY=value --service <service>`, or
   ask the person to set secrets), then `dcloud deploy <service>`. The environment must exist: a template is never imported
   without a project. Custom domains aren't copied and volumes start empty.
4. `dcloud imports --json` lists the environment's past imports.

## 7. Safety

- Never run a destructive command against production without the person's explicit say-so: `delete`, `project delete`, `rollback`, `stop`, `scale` down,
  `vars unset`, `domain remove`, `apply --prune`, `volume restore`, or any `dcloud api DELETE ...`.
- Use `--env` to work in a non-production environment when you can, e.g. `dcloud env create preview --from production`.
- Don't change the person's sign-in or keys, and don't work around a `key_access_denied` refusal: the key's access is a choice
  they made.

Docs: https://docs.dispralabs.com. To read them, fetch https://docs.dispralabs.com/llms.txt (every page with a summary) and
the page's markdown by adding `.md` to its address (e.g. https://docs.dispralabs.com/guides/install-the-cli.md). The developer API
spec is https://docs.dispralabs.com/openapi.json.

Keeping dcloud current: `dcloud upgrade --check --json` answers `{current, latest, update_available}`. `dcloud upgrade` (or
`dcloud upgrade <version>`) installs it; a Homebrew install answers `homebrew_install` with `brew upgrade dcloud` to run instead.
A failed call carries `request_id`: pass it on when the person contacts support. `DCLOUD_DEBUG=1` prints one line per request.
