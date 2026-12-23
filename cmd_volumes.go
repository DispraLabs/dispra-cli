package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/out"
)

type volume struct {
	Vol         string `json:"vol"`
	Name        string `json:"name"`
	SizeBytes   int64  `json:"size_bytes"`
	UsedBytes   int64  `json:"used_bytes"`
	State       string `json:"state"`
	Attachments []struct {
		Svc       string `json:"svc"`
		Name      string `json:"name"`
		MountPath string `json:"mount_path"`
	} `json:"attachments"`
}

func (a *App) volumes() ([]volume, error) {
	var out struct {
		Volumes []volume `json:"volumes"`
	}
	err := a.get("/environments/"+esc(a.env)+"/volumes", &out)
	return out.Volumes, err
}

// volumeByName finds a volume of the environment by name or id (a live one before one in its deletion window).
func (a *App) volumeByName(name string) (volume, error) {
	vols, err := a.volumes()
	if err != nil {
		return volume{}, err
	}
	var found *volume
	names := []string{}
	for i, v := range vols {
		if v.Vol == name || v.Name == name {
			if found == nil || found.State == "soft_deleted" {
				found = &vols[i]
			}
		}
		names = append(names, v.Name)
	}
	if found == nil {
		return volume{}, a.refuse("volume_not_found", fmt.Sprintf("No volume %q in %s (it has: %s).", name, a.envNm, dash(strings.Join(names, ", "))))
	}
	return *found, nil
}

func cmdVolumes(env Env, _ []string) int {
	return withTarget(env, func(a *App) error {
		vols, err := a.volumes()
		if err != nil {
			return err
		}
		if vols == nil {
			vols = []volume{}
		}
		if a.JSON {
			a.P.Result(map[string]any{"environment": a.env, "volumes": vols})
			return nil
		}
		if len(vols) == 0 {
			a.say("%s has no volumes.\n> Create one: dcloud volume create <name> --size 10Gi", a.envNm)
			return nil
		}
		rows := [][]string{}
		for _, v := range vols {
			att := []string{}
			for _, x := range v.Attachments {
				att = append(att, firstNonEmpty(x.Name, x.Svc)+":"+x.MountPath)
			}
			rows = append(rows, []string{v.Name, human(v.SizeBytes), human(v.UsedBytes), dash(v.State), dash(strings.Join(att, ", ")), v.Vol})
		}
		a.table([]string{"VOLUME", "SIZE", "USED", "STATE", "ATTACHED", "ID"}, rows)
		return nil
	})
}

// volumeFlags: create, attach, backup, restore.
func volumeFlags(fs *flag.FlagSet) func(Env, []string) int {
	size := fs.String("size", "", "the new volume's size, whole Gi: 10Gi (1Gi to 1Ti)")
	return func(env Env, args []string) int {
		want := map[string]int{"create": 2, "attach": 4, "backup": 2, "restore": 3}[arg(args, 0)]
		if want == 0 || len(args) != want {
			return env.P.Refuse(refusal("usage", "usage: dcloud volume create <name> --size 10Gi | attach <name> <service> <path> | backup <name> | restore <name> <bkp_...>"))
		}
		return withTarget(env, func(a *App) error {
			switch args[0] {
			case "create":
				return a.volumeCreate(args[1], *size)
			case "attach":
				return a.volumeAttach(args[1], args[2], args[3])
			case "backup":
				return a.volumeBackup(args[1])
			}
			return a.volumeRestore(args[1], args[2])
		})
	}
}

func (a *App) volumeCreate(name, size string) error {
	if size == "" {
		return a.refuse("usage", "Give the size: dcloud volume create "+name+" --size 10Gi")
	}
	mb, ok := mebibytes(size)
	if t, found := strings.CutSuffix(size, "Ti"); found {
		mb, ok = mebibytes(t + "Gi")
		mb *= 1024
	}
	if !ok || mb%1024 != 0 {
		return a.refuse("invalid_size", "The size is whole Gi, like 10Gi (1Gi to 1Ti).")
	}
	var v volume
	if err := a.do("POST", "/environments/"+esc(a.env)+"/volumes", map[string]any{"name": name, "size_bytes": int64(mb) << 20}, &v); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(v)
	} else {
		a.done("Created the volume %s.", v.Name)
		a.card(v.Name, out.Field{Name: "ID", Value: v.Vol}, out.Field{Name: "Size", Value: human(v.SizeBytes)}, out.Field{Name: "State", Value: v.State})
		a.say("> Attach it: dcloud volume attach %s <service> <path>", v.Name)
	}
	return nil
}

func (a *App) volumeAttach(name, svcName, path string) error {
	v, err := a.volumeByName(name)
	if err != nil {
		return err
	}
	svc, err := a.service(svcName)
	if err != nil {
		return err
	}
	var out map[string]any
	if err := a.do("POST", "/volumes/"+esc(v.Vol)+"/attachments", map[string]any{"svc": svc.Svc, "mount_path": path}, &out); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(out)
	} else {
		a.done("Attached %s to %s at %s.\n> It mounts at the next deployment: dcloud redeploy %s", v.Name, svc.Name, path, svc.Name)
	}
	return nil
}

func (a *App) volumeBackup(name string) error {
	v, err := a.volumeByName(name)
	if err != nil {
		return err
	}
	var out struct {
		Bkp    string `json:"bkp"`
		Status string `json:"status"`
	}
	if err := a.do("POST", "/volumes/"+esc(v.Vol)+"/backups", nil, &out); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(map[string]any{"status": out.Status, "vol": v.Vol, "bkp": out.Bkp})
	} else {
		a.done("Backup of %s requested (%s).", v.Name, out.Bkp)
	}
	return nil
}

func (a *App) volumeRestore(name, bkp string) error {
	if !strings.HasPrefix(bkp, "bkp_") {
		return a.refuse("invalid_arguments", "Name the backup to restore: a bkp_... id (dcloud api GET /v1/cloud/volumes/<vol>/backups lists them).")
	}
	v, err := a.volumeByName(name)
	if err != nil {
		return err
	}
	var out struct {
		Vol    string `json:"vol"`
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if err := a.do("POST", "/volumes/"+esc(v.Vol)+"/restores", map[string]any{"bkp": bkp}, &out); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(map[string]any{"status": out.Status, "from": v.Vol, "bkp": bkp, "vol": out.Vol, "name": out.Name})
	} else {
		a.done("Restoring %s into a new volume %s (%s). %s itself is unchanged.", bkp, out.Name, out.Vol, v.Name)
	}
	return nil
}
