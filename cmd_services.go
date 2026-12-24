package main

import (
	"flag"
	"os"
)

const serviceUsage = "usage: dcloud service delete <service>"

// serviceFlags: `dcloud service delete`. Creating and changing services is dcloud.yaml's (dcloud deploy) and scale's.
func serviceFlags(*flag.FlagSet) func(Env, []string) int {
	return func(env Env, args []string) int {
		if len(args) != 2 || args[0] != "delete" {
			return env.P.Refuse(refusal("usage", serviceUsage))
		}
		return cmdDelete(env, args[1:])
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
	if err := a.confirm("Delete service " + s.Name + " from " + a.envNm + "? Its variables, secrets, addresses and custom domains are erased with it, and it can't be restored. Its volumes are kept. To only pause it, use dcloud stop."); err != nil {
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
	note := ""
	if _, err := os.Stat("dcloud.yaml"); err == nil {
		note = "\nIf dcloud.yaml still has it, the next `dcloud deploy` creates it again."
	}
	return a.result(res, "Deleted %s, with its variables and addresses.%s", s.Name, note)
}
