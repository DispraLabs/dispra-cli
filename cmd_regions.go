package main

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
)

// The regions a service runs in: the same source, settings and addresses in each, billed in each.

type serviceRegion struct {
	Region   string `json:"region"`
	Svc      string `json:"svc"`
	Replicas int    `json:"replicas"`
	State    string `json:"state"`
	DepState string `json:"dep_state"`
	LiveDep  string `json:"live_dep"`
}

func (a *App) serviceRegions(s service) ([]serviceRegion, map[string]any, error) {
	var res struct {
		Regions []serviceRegion `json:"regions"`
	}
	raw, err := a.both("/services/"+esc(s.Svc)+"/regions", &res)
	return res.Regions, raw, err
}

func cmdRegions(env Env, args []string) int {
	if len(args) > 1 {
		return env.P.Refuse(refusal("usage", "usage: dcloud regions [service]"))
	}
	return withTarget(env, func(a *App) error {
		s, err := a.service(arg(args, 0))
		if err != nil {
			return err
		}
		rs, raw, err := a.serviceRegions(s)
		if err != nil {
			return err
		}
		if a.JSON {
			a.P.Result(raw)
			return nil
		}
		rows := [][]string{}
		for _, r := range rs {
			if r.Replicas > 0 {
				rows = append(rows, []string{r.Region, strconv.Itoa(r.Replicas), dash(firstNonEmpty(r.DepState, r.State)), dash(r.LiveDep)})
			}
		}
		if len(rows) == 0 {
			a.say("%s runs in no region yet.\n> Deploy it: dcloud deploy %s", s.Name, s.Name)
			return nil
		}
		a.table([]string{"REGION", "REPLICAS", "STATE", "LIVE DEPLOYMENT"}, rows)
		return nil
	})
}

const regionUsage = "usage: dcloud region add <service> <india|us> [--replicas N] | set <service> <india|us> --replicas N | remove <service> <india|us>"

func regionFlags(fs *flag.FlagSet) func(Env, []string) int {
	replicas := fs.Int("replicas", 0, "add, set: how many replicas run there, 1 to 100 (add default: the service's)")
	return func(env Env, args []string) int {
		sub := arg(args, 0)
		if len(args) != 3 || (sub != "add" && sub != "set" && sub != "remove") || (sub == "set" && *replicas == 0) {
			return env.P.Refuse(refusal("usage", regionUsage))
		}
		region := args[2]
		if !validRegion(region) {
			return env.P.Refuse(refusal("usage", "The region is india or us."))
		}
		if *replicas < 0 || *replicas > 100 {
			return env.P.Refuse(refusal("usage", "--replicas is 1 to 100."))
		}
		return withTarget(env, func(a *App) error {
			s, err := a.service(args[1])
			if err != nil {
				return err
			}
			body, path := map[string]any{}, "/services/"+esc(s.Svc)+"/regions"
			if *replicas > 0 {
				body["replicas"] = *replicas
			}
			var res map[string]any
			switch sub {
			case "add":
				body["region"] = region
				if err := a.do("POST", path, body, &res); err != nil {
					return err
				}
				return a.result(res, "%s now also runs in %s, behind the same addresses. It is billed there too.\n> See it start: dcloud regions %s", s.Name, region, s.Name)
			case "set":
				if err := a.do("PATCH", path+"/"+region, body, &res); err != nil {
					return err
				}
				return a.result(res, "%s runs %s in %s.", s.Name, count(int64(*replicas), "replica", "replicas"), region)
			}
			rs, _, err := a.serviceRegions(s)
			if err != nil {
				return err
			}
			others, there := []string{}, false
			for _, r := range rs {
				switch {
				case r.Replicas == 0:
				case r.Region == region:
					there = true
				default:
					others = append(others, r.Region)
				}
			}
			if there && len(others) == 0 {
				return a.refuse("last_region", fmt.Sprintf("%s runs only in %s. Stop it (dcloud stop %s) or delete it (dcloud delete %s).", s.Name, region, s.Name, s.Name))
			}
			if err := a.confirm(fmt.Sprintf("Stop running %s in %s? It keeps running in %s, which then takes that traffic.", s.Name, region, strings.Join(others, " and "))); err != nil {
				return err
			}
			if err := a.do("DELETE", path+"/"+region, nil, &res); err != nil {
				return err
			}
			return a.result(res, "%s no longer runs in %s.", s.Name, region)
		})
	}
}
