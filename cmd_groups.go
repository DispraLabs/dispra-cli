package main

import (
	"flag"
	"fmt"
	"strings"
)

// Resource groups are the sections an environment's services, volumes and buckets are sorted into on the dashboard.

type group struct {
	Grp  string `json:"grp"`
	Name string `json:"name"`
}

func (a *App) groups() ([]group, map[string]any, error) {
	var res struct {
		Groups []group `json:"groups"`
	}
	raw, err := a.both("/environments/"+esc(a.env)+"/groups", &res)
	return res.Groups, raw, err
}

func (a *App) groupByName(name string) (group, error) {
	gs, _, err := a.groups()
	if err != nil {
		return group{}, err
	}
	names := []string{}
	for _, g := range gs {
		if g.Grp == name || strings.EqualFold(g.Name, name) {
			return g, nil
		}
		names = append(names, g.Name)
	}
	return group{}, a.refuse("group_not_found", fmt.Sprintf("No resource group %q in %s (it has: %s).", name, a.envNm, dash(strings.Join(names, ", "))))
}

func cmdGroups(env Env, _ []string) int {
	return withTarget(env, func(a *App) error {
		gs, raw, err := a.groups()
		if err != nil {
			return err
		}
		if a.JSON {
			a.P.Result(raw)
			return nil
		}
		if len(gs) == 0 {
			a.say("%s has no resource groups.\n> Make one: dcloud group create <name>", a.envNm)
			return nil
		}
		rows := [][]string{}
		for _, g := range gs {
			rows = append(rows, []string{g.Name, g.Grp})
		}
		a.table([]string{"RESOURCE GROUP", "ID"}, rows)
		return nil
	})
}

const groupUsage = "usage: dcloud group create <name> | rename <group> <new-name> | delete <group> | move <service> <group>|none [--volume] [--bucket]"

func groupFlags(fs *flag.FlagSet) func(Env, []string) int {
	vol := fs.Bool("volume", false, "move: the name is a volume's")
	bkt := fs.Bool("bucket", false, "move: the name is a bucket's")
	return func(env Env, args []string) int {
		if want := map[string]int{"create": 2, "rename": 3, "delete": 2, "move": 3}[arg(args, 0)]; want == 0 || len(args) != want || args[1] == "" || (*vol && *bkt) {
			return env.P.Refuse(refusal("usage", groupUsage))
		}
		return withTarget(env, func(a *App) error {
			var res map[string]any
			path := "/environments/" + esc(a.env) + "/groups"
			switch args[0] {
			case "create":
				if err := a.do("POST", path, map[string]any{"name": args[1]}, &res); err != nil {
					return err
				}
				return a.result(res, "Created the resource group %s.\n> Put a service in it: dcloud group move <service> %q", args[1], args[1])
			case "move":
				return a.groupMove(args[1], args[2], *vol, *bkt)
			}
			g, err := a.groupByName(args[1])
			if err != nil {
				return err
			}
			if args[0] == "rename" {
				if err := a.do("PATCH", path+"/"+esc(g.Grp), map[string]any{"name": args[2]}, &res); err != nil {
					return err
				}
				return a.result(res, "Renamed %s to %s.", g.Name, args[2])
			}
			if err := a.do("DELETE", path+"/"+esc(g.Grp), nil, &res); err != nil {
				return err
			}
			return a.result(res, "Deleted the resource group %s. What was in it is still there, in no group.", g.Name)
		})
	}
}

func (a *App) groupMove(name, to string, vol, bkt bool) error {
	var path, what string
	switch {
	case vol:
		v, err := a.volumeByName(name)
		if err != nil {
			return err
		}
		path, what = "/volumes/"+esc(v.Vol), v.Name
	case bkt:
		b, err := a.bucketByName(name)
		if err != nil {
			return err
		}
		path, what = "/buckets/"+esc(b.Bkt), b.Name
	default:
		s, err := a.service(name)
		if err != nil {
			return err
		}
		path, what = "/services/"+esc(s.Svc), s.Name
	}
	var grp any
	where := "no group"
	if to != "none" {
		g, err := a.groupByName(to)
		if err != nil {
			return err
		}
		grp, where = g.Grp, g.Name
	}
	var res map[string]any
	if err := a.do("PUT", path+"/group", map[string]any{"grp": grp}, &res); err != nil {
		return err
	}
	return a.result(res, "%s is now in %s.", what, where)
}
