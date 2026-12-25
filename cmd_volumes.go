package main

import (
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/out"
)

type volume struct {
	Vol          string `json:"vol"`
	Name         string `json:"name"`
	SizeBytes    int64  `json:"size_bytes"`
	UsedBytes    int64  `json:"used_bytes"`
	State        string `json:"state"`
	Region       string `json:"region"`
	City         string `json:"city"`
	BackupPolicy struct {
		Enabled   bool `json:"enabled"`
		IntervalS int  `json:"interval_s"`
		Retention int  `json:"retention"`
	} `json:"backup_policy"`
	// The backups that can be restored, and what they take in the backup storage: the size they are billed on (null until measured).
	BackupCount      int     `json:"backup_count"`
	BackupBytes      *int64  `json:"backup_bytes"`
	BackupMeasuredAt *string `json:"backup_measured_at"`
	Attachments      []struct {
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
			rows = append(rows, []string{v.Name, human(v.SizeBytes), human(v.UsedBytes), backupsUse(v), dash(v.State), dash(strings.Join(att, ", ")), v.Vol})
		}
		a.table([]string{"VOLUME", "SIZE", "USED", "BACKUPS", "STATE", "ATTACHED", "ID"}, rows)
		return nil
	})
}

const volumeUsage = "usage: dcloud volume create <name> --size 10Gi | show <name> | update <name> [--name <new>] [--size 20Gi] [--shrink] [--backups on|off] [--backup-every 6h] [--keep 14] | " +
	"attach <name> <service> <path> | detach <name> <service> | backups <name> | backup <name> | restore <name> <bkp_...> [--in-place] | delete <name> | undelete <vol_...> | purge <vol_...>"

// volumeFlags: what `dcloud volume` does with one volume.
func volumeFlags(fs *flag.FlagSet) func(Env, []string) int {
	size := fs.String("size", "", "create, update: its size, whole Gi: 10Gi (1Gi to 700Gi)")
	name := fs.String("name", "", "update: a new name")
	shrink := fs.Bool("shrink", false, "update: allow a smaller --size (its data has to fit)")
	backups := fs.String("backups", "", "update: scheduled backups, on or off")
	every := fs.String("backup-every", "", "update: how often it is backed up, 5m to 720h")
	keep := fs.Int("keep", 0, "update: how many backups are kept, 1 to 365")
	inPlace := fs.Bool("in-place", false, "restore: move the service that uses it onto the restored data (default: only make a new volume)")
	return func(env Env, args []string) int {
		want := map[string]int{"create": 2, "show": 2, "update": 2, "attach": 4, "detach": 3, "backups": 2, "backup": 2, "restore": 3, "delete": 2, "undelete": 2, "purge": 2}[arg(args, 0)]
		if want == 0 || len(args) != want || args[1] == "" {
			return env.P.Refuse(refusal("usage", volumeUsage))
		}
		changes := map[string]any{}
		if args[0] == "update" {
			policy := map[string]any{}
			if *name != "" {
				changes["name"] = *name
			}
			if *size != "" {
				b, ok := volumeSize(*size)
				if !ok {
					return env.P.Refuse(refusal("invalid_size", volumeSizeHelp))
				}
				changes["size_bytes"] = b
				if *shrink {
					changes["confirm"] = true
				}
			}
			if *backups != "" {
				on, ok := onOff(*backups)
				if !ok {
					return env.P.Refuse(refusal("usage", "--backups is on or off."))
				}
				policy["enabled"] = on
			}
			if *every != "" {
				d, err := time.ParseDuration(*every)
				if err != nil || d < 5*time.Minute || d > 720*time.Hour || d%time.Second != 0 {
					return env.P.Refuse(refusal("usage", "--backup-every is 5m to 720h (30 days), like 6h."))
				}
				policy["interval_s"] = int(d.Seconds())
			}
			if *keep != 0 {
				if *keep < 1 || *keep > 365 {
					return env.P.Refuse(refusal("usage", "--keep is 1 to 365."))
				}
				policy["retention"] = *keep
			}
			if len(policy) > 0 {
				changes["backup_policy"] = policy
			}
			if len(changes) == 0 {
				return env.P.Refuse(refusal("usage", "Say what to change: --name, --size, --backups, --backup-every or --keep."))
			}
		}
		if args[0] == "undelete" { // a deleted volume is found by its id, in any environment
			return withApp(env, func(a *App) error { return a.volumeUndelete(args[1]) })
		}
		if args[0] == "purge" {
			return withApp(env, func(a *App) error { return a.volumePurge(args[1]) })
		}
		return withTarget(env, func(a *App) error {
			if args[0] == "create" {
				return a.volumeCreate(args[1], *size)
			}
			v, err := a.volumeByName(args[1])
			if err != nil {
				return err
			}
			switch args[0] {
			case "show":
				return a.volumeShow(v)
			case "update":
				return a.volumeUpdate(v, changes)
			case "attach":
				return a.volumeAttach(v, args[2], args[3])
			case "detach":
				return a.volumeDetach(v, args[2])
			case "backups":
				return a.volumeBackups(v)
			case "backup":
				return a.volumeBackup(v)
			case "delete":
				return a.volumeDelete(v)
			}
			return a.volumeRestore(v, args[2], *inPlace)
		})
	}
}

const volumeSizeHelp = "The size is whole Gi, like 10Gi (1Gi to 700Gi)."

// volumeSize reads a volume's size in bytes: whole Gi, or Ti.
func volumeSize(size string) (int64, bool) {
	mb, ok := mebibytes(size)
	if t, found := strings.CutSuffix(size, "Ti"); found {
		mb, ok = mebibytes(t + "Gi")
		mb *= 1024
	}
	return int64(mb) << 20, ok && mb > 0 && mb%1024 == 0
}

func every(seconds int) string {
	if seconds == 86400 {
		return "every day"
	}
	if seconds == 3600 {
		return "every hour"
	}
	return "every " + strings.TrimSuffix(strings.TrimSuffix((time.Duration(seconds)*time.Second).String(), "0s"), "0m")
}

// backupsUse is what a volume's backups take, "-" before the first one is measured.
func backupsUse(v volume) string {
	if v.BackupBytes == nil {
		return "-"
	}
	return human(*v.BackupBytes)
}

func (a *App) volumeCard(v volume) {
	uses := []string{}
	for _, x := range v.Attachments {
		uses = append(uses, firstNonEmpty(x.Name, x.Svc)+" at "+x.MountPath)
	}
	backups := "off"
	if p := v.BackupPolicy; p.Enabled {
		backups = fmt.Sprintf("%s, the last %d kept", every(p.IntervalS), p.Retention)
	}
	if v.BackupBytes != nil {
		backups += fmt.Sprintf("; %d use %s", v.BackupCount, human(*v.BackupBytes))
	}
	a.card(v.Name, out.Field{Name: "ID", Value: v.Vol}, out.Field{Name: "State", Value: v.State}, out.Field{Name: "Region", Value: where(v.City, v.Region)},
		out.Field{Name: "Size", Value: human(v.SizeBytes) + ", " + human(v.UsedBytes) + " used"}, out.Field{Name: "Attached", Value: dash(strings.Join(uses, ", "))}, out.Field{Name: "Backups", Value: backups})
}

func (a *App) volumeShow(v volume) error {
	if a.JSON {
		a.P.Result(v)
		return nil
	}
	a.volumeCard(v)
	return nil
}

func (a *App) volumeUpdate(v volume, changes map[string]any) error {
	var res volume
	if err := a.do("PATCH", "/volumes/"+esc(v.Vol), changes, &res); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(res)
		return nil
	}
	a.done("Updated %s.", v.Name)
	a.volumeCard(res)
	return nil
}

func (a *App) volumeDetach(v volume, svcName string) error {
	svc, err := a.service(svcName)
	if err != nil {
		return err
	}
	if err := a.confirm(fmt.Sprintf("Detach %s from %s? At its next deployment %s runs without this data. The volume and its data are kept.", v.Name, svc.Name, svc.Name)); err != nil {
		return err
	}
	var res map[string]any
	if err := a.do("DELETE", "/volumes/"+esc(v.Vol)+"/attachments/"+esc(svc.Svc), nil, &res); err != nil {
		return err
	}
	return a.result(res, "Detached %s from %s.\n> It takes effect at the next deployment: dcloud redeploy %s", v.Name, svc.Name, svc.Name)
}

func (a *App) volumeDelete(v volume) error {
	if err := a.confirm(fmt.Sprintf("Delete volume %s (%s used)? You can bring it back for 7 days; then its data is gone for good.", v.Name, human(v.UsedBytes))); err != nil {
		return err
	}
	var res map[string]any
	if err := a.doAdmin("Deleting a volume", "DELETE", "/volumes/"+esc(v.Vol), nil, &res); err != nil {
		return err
	}
	until := ""
	if at, _ := res["purge_after"].(string); at != "" {
		until = " until " + when(at)
	}
	return a.result(res, "Deleted %s.\n> Bring it back%s: dcloud volume undelete %s\n> Or delete it for good now: dcloud volume purge %s", v.Name, until, v.Vol, v.Vol)
}

func (a *App) volumeUndelete(vol string) error {
	if !strings.HasPrefix(vol, "vol_") {
		return a.refuse("volume_id_required", "Give the deleted volume's id (vol_...): dcloud volumes and dcloud volume delete print it.")
	}
	var v volume
	if err := a.doAdmin("Bringing back a volume", "POST", "/volumes/"+esc(vol)+"/undelete", nil, &v); err != nil {
		return err
	}
	return a.result(v, "Brought back %s with its data.", firstNonEmpty(v.Name, vol))
}

// volumePurge deletes a volume that is already deleted for good, before its 7 days end.
func (a *App) volumePurge(vol string) error {
	if !strings.HasPrefix(vol, "vol_") {
		return a.refuse("volume_id_required", "Give the deleted volume's id (vol_...): dcloud volumes and dcloud volume delete print it.")
	}
	var v volume
	if err := a.do("GET", "/volumes/"+esc(vol), nil, &v); err != nil {
		return err
	}
	name := firstNonEmpty(v.Name, vol)
	if v.State != "soft_deleted" {
		return a.refuse("volume_not_deleted", fmt.Sprintf("%s is not deleted. Delete it first: dcloud volume delete %s", name, name))
	}
	if err := a.confirm(fmt.Sprintf("Delete %s for good (%s used)? Its data and all its backups are destroyed now. This can't be undone.", name, human(v.UsedBytes))); err != nil {
		return err
	}
	var res map[string]any
	if err := a.doAdmin("Deleting a volume for good", "POST", "/volumes/"+esc(vol)+"/purge", map[string]any{"confirm": true}, &res); err != nil {
		return err
	}
	return a.result(res, "Deleted %s for good, with its backups.", name)
}

func (a *App) volumeBackups(v volume) error {
	var res struct {
		Backups []struct {
			Bkp       string `json:"bkp"`
			State     string `json:"state"`
			Kind      string `json:"kind"`
			SizeBytes int64  `json:"size_bytes"`
			TakenAt   string `json:"taken_at"`
			CreatedAt string `json:"created_at"`
		} `json:"backups"`
	}
	raw, err := a.both("/volumes/"+esc(v.Vol)+"/backups", &res)
	if err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(raw)
		return nil
	}
	if len(res.Backups) == 0 {
		a.say("%s has no backups yet.\n> Take one now: dcloud volume backup %s", v.Name, v.Name)
		return nil
	}
	rows := [][]string{}
	for _, b := range res.Backups {
		rows = append(rows, []string{b.Bkp, when(firstNonEmpty(b.TakenAt, b.CreatedAt)), human(b.SizeBytes), b.Kind, b.State})
	}
	a.table([]string{"BACKUP", "TAKEN", "SIZE", "KIND", "STATE"}, rows)
	return nil
}

func (a *App) volumeCreate(name, size string) error {
	if size == "" {
		return a.refuse("usage", "Give the size: dcloud volume create "+name+" --size 10Gi")
	}
	bytes, ok := volumeSize(size)
	if !ok {
		return a.refuse("invalid_size", volumeSizeHelp)
	}
	var v volume
	if err := a.do("POST", "/environments/"+esc(a.env)+"/volumes", map[string]any{"name": name, "size_bytes": bytes}, &v); err != nil {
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

func (a *App) volumeAttach(v volume, svcName, path string) error {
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

func (a *App) volumeBackup(v volume) error {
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

func (a *App) volumeRestore(v volume, bkp string, inPlace bool) error {
	if !strings.HasPrefix(bkp, "bkp_") {
		return a.refuse("invalid_arguments", "Name the backup to restore: a bkp_... id (dcloud volume backups "+v.Name+" lists them).")
	}
	if inPlace {
		return a.serviceRestoreBackup(v, bkp)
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

// serviceRestoreBackup puts the one service that uses the volume onto its data as of the backup.
func (a *App) serviceRestoreBackup(v volume, bkp string) error {
	if len(v.Attachments) != 1 {
		return a.refuse("not_one_service", fmt.Sprintf("--in-place moves the one service that uses the volume, and %d use %s. Without it, the backup becomes a new volume.", len(v.Attachments), v.Name))
	}
	x := v.Attachments[0]
	name := firstNonEmpty(x.Name, x.Svc)
	if err := a.confirm(fmt.Sprintf("Put %s back to %s? It moves onto a new volume made from the backup, without what was written since. %s is kept.", name, bkp, v.Name)); err != nil {
		return err
	}
	var res map[string]any
	if err := a.do("POST", "/services/"+esc(x.Svc)+"/restore", map[string]any{"bkp": bkp, "confirm": true}, &res); err != nil {
		return err
	}
	return a.result(res, "Restoring %s to %s. The volume %s is kept as it was.", name, bkp, v.Name)
}
