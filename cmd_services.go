package main

import (
	"flag"
	"os"
	"strings"
	"time"
)

const serviceUsage = "usage: dcloud service delete <service> | restore <svc_...>"

// serviceFlags: `dcloud service delete|restore`. Creating and changing services is dcloud.yaml's (dcloud deploy) and scale's.
func serviceFlags(*flag.FlagSet) func(Env, []string) int {
	return func(env Env, args []string) int {
		if len(args) != 2 || (args[0] != "delete" && args[0] != "restore") {
			return env.P.Refuse(refusal("usage", serviceUsage))
		}
		if args[0] == "delete" {
			return cmdDelete(env, args[1:])
		}
		return withApp(env, func(a *App) error { return a.serviceRestore(args[1]) })
	}
}

// cmdDelete is `dcloud delete <service>`, beside stop and restart; the same as `dcloud service delete`.
func cmdDelete(env Env, args []string) int {
	if len(args) != 1 || args[0] == "" { // never "the only service": a delete names what it deletes
		return env.P.Refuse(refusal("usage", "usage: dcloud delete <service>"))
	}
	return withTarget(env, func(a *App) error {
		s, err := a.service(args[0])
		if err != nil {
			return err
		}
		return a.serviceDelete(s)
	})
}

func (a *App) serviceDelete(s service) error {
	if err := a.confirm("Delete service " + s.Name + " from " + a.envNm + "? It stops at once, and its addresses and custom domains stop working. Its volumes are kept. You can restore it for 7 days."); err != nil {
		return err
	}
	var res map[string]any
	if err := a.do("DELETE", "/services/"+esc(s.Svc), map[string]any{"confirm": true}, &res); err != nil {
		return err
	}
	if res == nil {
		res = map[string]any{}
	}
	res["svc"], res["service"] = s.Svc, s.Name
	until := ""
	if at, _ := res["purge_at"].(string); at != "" {
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			until = " until " + t.Local().Format("2 Jan 15:04")
		}
	}
	note := ""
	if _, err := os.Stat("dcloud.yaml"); err == nil {
		note = "\nIf dcloud.yaml still has it, the next dcloud deploy creates it again."
	}
	return a.result(res, "Deleted %s. Restore it%s with: dcloud service restore %s%s", s.Name, until, s.Svc, note)
}

// serviceRestore takes the id only: a deleted service is in no list to find its name in.
func (a *App) serviceRestore(svc string) error {
	if !strings.HasPrefix(svc, "svc_") {
		return a.refuse("service_id_required", "Give the deleted service's id (svc_...): dcloud service delete printed it, and the project's activity shows it.")
	}
	var res map[string]any
	if err := a.do("POST", "/services/"+esc(svc)+"/undelete", nil, &res); err != nil {
		return err
	}
	return a.result(res, "Restored %s. It is stopped: start it with dcloud deploy <service>.", svc)
}
