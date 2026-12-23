---
name: deploy
description: Deploy a service to Dispra Cloud with dcloud and fix it until it is live.
argument-hint: "[service]"
disable-model-invocation: true
---

Deploy the Dispra Cloud service `$ARGUMENTS` with dcloud. If no service is named, `dcloud deploy` deploys every service of the
repository's `dcloud.yaml`; without that file, and with more than one service in the environment, ask which.
Follow the dcloud skill's deploy loop:

1. `dcloud status --json` to see the services and the environment. If it refuses with exit code 2, show the person the message and
   `action_url`, and stop.
2. If the service builds from GitHub, make sure the change is committed and pushed.
3. `dcloud deploy [service] --wait --json`. If it answers `CONFIRMATION_REQUIRED`, `dcloud.yaml` changes the environment: show the
   person the changes in `plan` and add `--yes` only after they agree.
4. If it fails, read `dcloud logs <service> --build <dep_...> --json` and `dcloud logs <service> --no-follow -n 200 --json`, fix the
   cause, and deploy again. Stop after three failed attempts and report what you found.

If the environment is production, say so before deploying. Finish with the deployment id, its state, and the service's address.
