package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/out"
)

// deployFlags: deploy (apply what dcloud.yaml changes, then build the latest commit; for a service deployed from a folder, upload it and
// build that; without a dcloud.yaml only the build), redeploy
// (the live build again), rollback (an earlier deployment; default the one before the live one). --wait follows the deployment until it ends.
func deployFlags(action string) func(*flag.FlagSet) func(Env, []string) int {
	return func(fs *flag.FlagSet) func(Env, []string) int {
		wait := fs.Bool("wait", false, "wait until the deployment ends (exit 1 if it fails)")
		var path, file *string
		var noApply *bool
		if action == "deploy" {
			path = fs.String("path", "", "the folder to upload (default: the service's source.path in dcloud.yaml, else the current folder)")
			file = fs.String("f", "", "the dcloud.yaml to apply first (default: the one here or in a folder above)")
			noApply = fs.Bool("no-apply", false, "deploy what is there, without applying dcloud.yaml")
		}
		return func(env Env, args []string) int {
			var f *deployFile
			if action == "deploy" {
				if *noApply && *file != "" {
					return env.P.Refuse(refusal("usage", "-f names a file to apply, and --no-apply applies none: give one of them."))
				}
				if len(args) > 1 {
					return env.P.Refuse(refusal("usage", "usage: dcloud deploy [service] [-f dcloud.yaml] [--wait]: one service, or all of dcloud.yaml's without a name."))
				}
				if !*noApply {
					var code int
					if f, code = readDeployFile(env, *file); code != 0 {
						return code
					}
				}
				if f != nil {
					env = targetFromFile(env, f.path, f.cfg)
				}
			}
			return withTarget(env, func(a *App) error {
				if f != nil {
					if used, err := a.deployFromFile(f, arg(args, 0), *path, *wait); used {
						return err
					}
				}
				svc, err := a.service(arg(args, 0))
				if err != nil {
					return err
				}
				if action == "deploy" {
					dep, err := a.startDeploy(svc, *path, *file)
					if err != nil {
						return err
					}
					return a.deployStarted(svc, action, dep, *wait)
				}
				body := map[string]any{"action": action}
				if action == "rollback" {
					to := arg(args, 1)
					if to == "" {
						if to, err = a.previousDeployment(svc); err != nil {
							return err
						}
					}
					body["rollback_to_dep"] = to
				}
				dep, err := a.postDeployment(svc, body)
				if err != nil {
					return err
				}
				return a.deployStarted(svc, action, dep, *wait)
			})
		}
	}
}

// startDeploy builds the service's latest commit, pulls its image, or uploads its folder (folder, else source.path in file) and builds that.
func (a *App) startDeploy(svc service, folder, file string) (string, error) {
	body := map[string]any{"action": "deploy"}
	ref, err := a.folderDeploy(svc, folder, file)
	if err != nil {
		return "", err
	}
	if ref != "" {
		body["upload_ref"] = ref
	}
	return a.postDeployment(svc, body)
}

func (a *App) postDeployment(svc service, body map[string]any) (string, error) {
	var out struct {
		Dep string `json:"dep"`
	}
	err := a.do("POST", "/services/"+esc(svc.Svc)+"/deployments", body, &out)
	return out.Dep, err
}

// deployStarted says a deployment started, and follows it with wait.
func (a *App) deployStarted(svc service, action, dep string, wait bool) error {
	if a.JSON && !wait {
		a.P.Result(map[string]any{"status": "ok", "service": svc.Name, "svc": svc.Svc, "dep": dep})
		return nil
	}
	a.done("%s: %s started (%s).", svc.Name, action, dep)
	if !wait {
		a.say("> Follow it: dcloud logs %s --build %s", svc.Name, dep)
		return nil
	}
	return a.waitDeployment(svc, dep)
}

// deploying says a deployment of several started.
func (a *App) deploying(name, dep string, wait bool) {
	a.done("%s: deploying (%s).", name, dep)
	if !wait {
		a.say("> Follow it: dcloud logs %s --build %s", name, dep)
	}
}

// deploymentState says a deployment moved on.
func (a *App) deploymentState(name, dep, state string, after time.Duration) {
	if a.JSON || finalStates[state] { // how it ended has a line of its own
		return
	}
	l := a.P.ErrLook
	at := ""
	if after >= time.Second {
		at = " after " + out.Took(after)
	}
	a.P.Info("  %s %s", l.State(state), l.Dim(out.Clean(name+" "+dep+at)))
}

// deploymentEnded says how a deployment ended: live, with the addresses it answers on, or not, with where to read why.
func (a *App) deploymentEnded(name, svc, dep, state, code string, took time.Duration) {
	if a.JSON {
		return
	}
	if state == "live" {
		msg := fmt.Sprintf("%s is live (%s, took %s).", name, dep, out.Took(took))
		var res struct {
			Endpoints []endpoint `json:"endpoints"`
		}
		if a.cl.Do(a.ctx, "GET", "/services/"+esc(svc)+"/endpoints", nil, &res) == nil {
			for _, e := range res.Endpoints {
				if e.Type == "public_http" && domainState(e) != "unverified" && e.URL != "" {
					msg += "\n> Open: " + e.URL
				}
			}
		}
		a.done("%s", msg)
		return
	}
	if code == "CAPACITY_UNAVAILABLE" || code == "GPU_CAPACITY_UNAVAILABLE" { // not the code's fault: its build log has nothing to say
		a.P.Fail("%s can't be deployed right now, so %s did not go live. What is running stays as it is.\n> Please try again in 24 hours: dcloud deploy %s", name, dep, name)
		return
	}
	why := strings.ReplaceAll(state, "_", " ")
	if code != "" {
		why += " (" + code + ")"
	}
	a.P.Fail("%s did not go live: %s ended %s.\n> Read its build log: dcloud logs %s --build %s", name, dep, why, name, dep)
}

func arg(args []string, i int) string {
	if i < len(args) {
		return args[i]
	}
	return ""
}

type deployment struct {
	Dep        string `json:"dep"`
	State      string `json:"state"`
	Branch     string `json:"branch"`
	SHA        string `json:"sha"`
	Trigger    string `json:"trigger"`
	CreatedAt  int64  `json:"created_at"`
	FinishedAt int64  `json:"finished_at"`
	ErrorCode  string `json:"error_code"`
}

func (a *App) deployments(svc service) ([]deployment, error) {
	var out struct {
		Deployments []deployment `json:"deployments"`
	}
	err := a.get("/services/"+esc(svc.Svc)+"/deployments", &out)
	return out.Deployments, err
}

// previousDeployment is the newest deployment that went live before the live one.
func (a *App) previousDeployment(svc service) (string, error) {
	deps, err := a.deployments(svc)
	if err != nil {
		return "", err
	}
	seenLive := false
	for _, d := range deps { // newest first
		if d.Dep == svc.Dep {
			seenLive = true
			continue
		}
		if seenLive && (d.State == "superseded" || d.State == "live") {
			return d.Dep, nil
		}
	}
	return "", a.refuse("nothing_to_roll_back_to", svc.Name+" has no earlier deployment that went live: name one with dcloud rollback "+svc.Name+" dep_...")
}

var finalStates = map[string]bool{"live": true, "failed": true, "superseded": true, "rolled_back": true, "cancelled": true}

// waitDeployment polls the deployment until it ends: live is success, anything else a failure.
func (a *App) waitDeployment(svc service, dep string) error {
	last, start := "", time.Now()
	var sp *out.Spinner
	defer func() { sp.Stop() }()
	for {
		var d deployment
		if err := a.get("/services/"+esc(svc.Svc)+"/deployments/"+esc(dep), &d); err != nil {
			return err
		}
		if d.State != last {
			sp.Stop()
			a.deploymentState(svc.Name, dep, d.State, time.Since(start))
			sp, last = a.spin("Waiting for %s to go live", svc.Name), d.State
		}
		if finalStates[d.State] {
			sp.Stop()
			if a.JSON {
				a.P.Result(map[string]any{"status": map[bool]string{true: "ok", false: "failed"}[d.State == "live"], "service": svc.Name, "dep": dep, "state": d.State, "error_code": d.ErrorCode})
			}
			a.deploymentEnded(svc.Name, svc.Svc, dep, d.State, d.ErrorCode, time.Since(start))
			if d.State != "live" {
				return fail(1)
			}
			return nil
		}
		select {
		case <-a.ctx.Done():
			return a.apiFail(a.ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}

// lifecycleFlags: restart, stop, start (no build).
func lifecycleFlags(action string) func(*flag.FlagSet) func(Env, []string) int {
	return func(fs *flag.FlagSet) func(Env, []string) int {
		return func(env Env, args []string) int {
			return withTarget(env, func(a *App) error {
				svc, err := a.service(arg(args, 0))
				if err != nil {
					return err
				}
				if action == "stop" {
					if err := a.confirm(fmt.Sprintf("Stop %s in %s? It stays stopped until you start it.", svc.Name, a.envNm)); err != nil {
						return err
					}
				}
				var out map[string]any
				if err := a.do("POST", "/services/"+esc(svc.Svc)+"/"+action, nil, &out); err != nil {
					return err
				}
				if a.JSON {
					out["service"] = svc.Name
					a.P.Result(out)
					return nil
				}
				switch action {
				case "restart":
					a.done("%s is restarting.", svc.Name)
				case "stop":
					a.done("%s is stopped.\n> Start it: dcloud start %s", svc.Name, svc.Name)
				default:
					a.done("%s is starting.", svc.Name)
				}
				return nil
			})
		}
	}
}

// The largest replica: what one bare metal server takes. The API refuses more too.
const (
	maxCPUMillis = 12000
	maxMemoryMB  = 96 * 1024
)

// scaleFlags shows or changes a service's size per replica, its replicas and its memory autoscaling: one settings change, applied as
// cloud-core applies it (replicas at the next deployment unless it says now; CPU, memory, raising disk and autoscaling at once). Without a
// flag it prints what is in force. The autoscale values are checked here as the API checks them: a threshold is never empty, a whole
// number from 0 to 99, and Scale down at stays below Scale up at.
func scaleFlags(fs *flag.FlagSet) func(Env, []string) int {
	cpu := fs.String("cpu", "", "CPU per replica: 0.5, 1, 500m (at most 12 cores)")
	mem := fs.String("memory", "", "memory per replica, 256Mi to 96Gi: 512Mi, 1Gi (with autoscaling on, the most it gives a replica)")
	disk := fs.String("disk", "", "temporary disk per replica, whole Gi, 1Gi to 100Gi: 2Gi")
	replicas := fs.Int("replicas", 0, "replicas in the service's first region, 1 to 100 (another region: dcloud region set)")
	auto := fs.String("autoscale", "", "memory autoscaling: on or off")
	upAt := fs.String("scale-up-at", "", "Scale up at: % of memory, a whole number from 0 to 99 (default 85)")
	downAt := fs.String("scale-down-at", "", "Scale down at: % of memory, a whole number from 0 to 99, below --scale-up-at (default 50)")
	minMem := fs.String("min-memory", "", "the least memory autoscaling gives a replica, 256Mi or more")
	redeploy := fs.Bool("redeploy", false, "deploy now so the new replicas apply")
	mode := fs.String("mode", "", "scaling: always-on (replicas run all the time) or on-demand (started by requests, asleep when idle)")
	odMin := fs.String("min", "", "on demand: replicas kept awake with no requests, 0 to 100 (default 0: it sleeps)")
	odMax := fs.String("max", "", "on demand: most replicas in each region, 1 to 100 (default 10)")
	conc := fs.String("concurrency", "", "on demand: concurrent requests per replica (in flight at the same time, not per second) before another starts, 1 to 1000 (default 80)")
	sleepAfter := fs.String("sleep-after", "", "on demand: quiet time before a replica stops, 30s to 1h (default 60s; billed)")
	reqTimeout := fs.String("request-timeout", "", "the longest a request may take, cold start included, 1s to 1h (default 300s)")
	cpuType := fs.String("cpu-type", "", "advanced: auto (shared vCPUs billed on use, the default) or dedicated (vCPUs held for each replica, billed on --cpu)")
	gpu := fs.String("gpu", "", "advanced: none, a16, l4 or a100: one whole GPU per replica (dcloud gpus lists them; always on only)")
	return func(env Env, args []string) int {
		given := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
		return withTarget(env, func(a *App) error {
			svc, err := a.service(arg(args, 0))
			if err != nil {
				return err
			}
			var set scaleSettings
			if err := a.get("/services/"+esc(svc.Svc)+"/settings", &set); err != nil {
				return err
			}
			body := map[string]any{"base_generation": set.Generation}
			if *cpu != "" {
				m, ok := millicores(*cpu)
				if !ok {
					return a.refuse("invalid_cpu", "CPU is a number of cores (0.5, 1) or millicores (500m).")
				}
				if m > maxCPUMillis {
					return a.refuse("invalid_cpu", fmt.Sprintf("CPU is at most %d cores per replica.", maxCPUMillis/1000))
				}
				body["cpu_millis"] = m
			}
			for _, x := range []struct {
				v, key, what string
			}{{*mem, "memory_mb", "Memory"}, {*disk, "disk_mb", "Disk"}, {*minMem, "autoscale_min_mb", "--min-memory"}} {
				if x.v == "" {
					continue
				}
				mb, ok := mebibytes(x.v)
				if !ok {
					return a.refuse("invalid_size", x.what+" is a size with a unit, like 512Mi or 2Gi.")
				}
				if (x.key == "memory_mb" || x.key == "autoscale_min_mb") && mb < 256 {
					return a.refuse("invalid_size", x.what+" is at least 256Mi.")
				}
				if (x.key == "memory_mb" || x.key == "autoscale_min_mb") && mb > maxMemoryMB {
					return a.refuse("invalid_size", fmt.Sprintf("%s is at most %dGi per replica.", x.what, maxMemoryMB/1024))
				}
				body[x.key] = mb
			}
			if *replicas != 0 {
				body["replicas"] = *replicas
			}
			if given["autoscale"] {
				switch strings.ToLower(*auto) {
				case "on", "true", "yes":
					body["autoscale_enabled"] = true
				case "off", "false", "no":
					body["autoscale_enabled"] = false
				default:
					return a.refuse("invalid_autoscale", "--autoscale is on or off.")
				}
			}
			up, down := set.UpPct, set.DownPct
			for _, x := range []struct {
				flag, key, label string
				v                *string
				def              int
				dst              *int
			}{{"scale-up-at", "autoscale_up_pct", "Scale up at", upAt, 85, &up}, {"scale-down-at", "autoscale_down_pct", "Scale down at", downAt, 50, &down}} {
				if !given[x.flag] {
					continue
				}
				n, msg := pctFlag(x.flag, x.label, *x.v, x.def)
				if msg != "" {
					return a.refuse("invalid_autoscale", msg)
				}
				*x.dst = n
				body[x.key] = n
			}
			if (given["scale-up-at"] || given["scale-down-at"]) && down >= up {
				return a.refuse("invalid_autoscale", fmt.Sprintf("--scale-down-at (%d%%) must be below --scale-up-at (%d%%).", down, up))
			}
			if given["mode"] {
				switch strings.ReplaceAll(strings.ToLower(strings.TrimSpace(*mode)), "-", "_") {
				case "always_on", "always":
					body["scale_mode"] = "always_on"
				case "on_demand", "ondemand":
					body["scale_mode"] = "on_demand"
				default:
					return a.refuse("invalid_scale", "--mode is always-on or on-demand.")
				}
			}
			lo, hi := set.ScaleMin, set.ScaleMax
			for _, x := range []struct {
				flag, key string
				v         *string
				min, max  int
				secs      bool
				dst       *int
			}{{"min", "scale_min", odMin, 0, 100, false, &lo}, {"max", "scale_max", odMax, 1, 100, false, &hi}, {"concurrency", "scale_concurrency", conc, 1, 1000, false, nil},
				{"sleep-after", "scale_sleep_after_s", sleepAfter, 30, 3600, true, nil}, {"request-timeout", "request_timeout_s", reqTimeout, 1, 3600, true, nil}} {
				if !given[x.flag] {
					continue
				}
				n, msg := scaleFlag(x.flag, *x.v, x.min, x.max, x.secs)
				if msg != "" {
					return a.refuse("invalid_scale", msg)
				}
				if x.dst != nil {
					*x.dst = n
				}
				body[x.key] = n
			}
			if (given["min"] || given["max"]) && lo > hi {
				return a.refuse("invalid_scale", fmt.Sprintf("--min (%d) must be at most --max (%d).", lo, hi))
			}
			if given["cpu-type"] {
				switch t := strings.ToLower(strings.TrimSpace(*cpuType)); t {
				case "auto", "dedicated":
					body["cpu_type"] = t
				default:
					return a.refuse("invalid_cpu_type", "--cpu-type is auto or dedicated.")
				}
			}
			if given["gpu"] {
				switch t := strings.ToLower(strings.TrimSpace(*gpu)); t {
				case "none", "off", "":
					body["gpu_type"] = "none"
				case "a16", "l4", "a100":
					if set.HasVolume {
						return a.refuse("invalid_gpu", svc.Name+" has a volume: a GPU service can't have one (each replica runs on its own rented GPU machine).")
					}
					mode := set.Mode
					if m, ok := body["scale_mode"].(string); ok {
						mode = m
					}
					if mode == "on_demand" {
						return a.refuse("invalid_gpu", "A GPU service is always on for now: add --mode always-on.")
					}
					body["gpu_type"], body["gpu_count"] = t, 1
				default:
					return a.refuse("invalid_gpu", "--gpu is none, a16, l4 or a100 (dcloud gpus lists what each region has).")
				}
			}
			if body["scale_mode"] == "on_demand" && set.GPUType != "" && set.GPUType != "none" && body["gpu_type"] != "none" {
				return a.refuse("invalid_scale", svc.Name+" has a GPU: GPU services are always on for now.")
			}
			{
				cpu, mode := set.CPUType, set.Mode
				if t, ok := body["cpu_type"].(string); ok {
					cpu = t
				}
				if m, ok := body["scale_mode"].(string); ok {
					mode = m
				}
				if cpu == "dedicated" && mode == "on_demand" {
					return a.refuse("invalid_cpu_type", "Dedicated CPU is always on for now: use --cpu-type auto with --mode on-demand, or --mode always-on.")
				}
			}
			if body["scale_mode"] == "on_demand" && set.HasVolume {
				return a.refuse("invalid_scale", svc.Name+" has a volume: a service with a volume stays always on.")
			}
			if len(body) == 1 {
				if given["redeploy"] {
					return a.refuse("usage", "Give --cpu, --memory, --disk, --replicas, --cpu-type, --gpu, --mode, a scaling or an autoscale flag with --redeploy.")
				}
				return printScale(a, svc, set)
			}
			if *redeploy {
				body["redeploy"] = 1
			}
			var out map[string]any
			if err := a.do("PATCH", "/services/"+esc(svc.Svc)+"/settings", body, &out); err != nil {
				return err
			}
			if a.JSON {
				out["service"] = svc.Name
				a.P.Result(out)
				return nil
			}
			switch out["apply"] {
			case "needs_redeploy":
				a.done("%s: saved. It applies at the next deployment.\n> Deploy it now: dcloud redeploy %s", svc.Name, svc.Name)
			case "deploy_started":
				a.done("%s: saved, deploying (%v).", svc.Name, out["dep"])
			default:
				a.done("%s: applied.", svc.Name)
			}
			return nil
		})
	}
}

// scaleSettings is the part of GET /services/{svc}/settings that dcloud scale shows; the API fills the autoscale defaults in.
type scaleSettings struct {
	Generation flexNum `json:"generation"`
	CPUMillis  flexNum `json:"cpu_millis"`
	MemoryMB   flexNum `json:"memory_mb"`
	DiskMB     flexNum `json:"disk_mb"`
	Replicas   flexNum `json:"replicas"`
	Enabled    *bool   `json:"autoscale_enabled"`
	UpPctRaw   *int    `json:"autoscale_up_pct"`
	DownPctRaw *int    `json:"autoscale_down_pct"`
	MinMB      *int    `json:"autoscale_min_mb"`
	MaxMB      *int    `json:"autoscale_max_mb"`
	UpPct      int     `json:"-"`
	DownPct    int     `json:"-"`
	HasVolume  bool    `json:"has_volume"`
	// advanced (an older API leaves these out: auto, none)
	CPUType string `json:"cpu_type"`
	GPUType string `json:"gpu_type"`
	GPU     *struct {
		Type     string `json:"type"`
		Waiting  bool   `json:"waiting"`
		WaitingS int    `json:"waiting_s"`
	} `json:"gpu"`
	// on demand (an older API leaves these out: always on, and the defaults below)
	Mode        string   `json:"scale_mode"`
	ScaleMinRaw *flexNum `json:"scale_min"`
	ScaleMaxRaw *flexNum `json:"scale_max"`
	ConcRaw     *flexNum `json:"scale_concurrency"`
	SleepRaw    *flexNum `json:"scale_sleep_after_s"`
	TimeoutRaw  *flexNum `json:"request_timeout_s"`
	ScaleMin    int      `json:"-"`
	ScaleMax    int      `json:"-"`
	Concurrency int      `json:"-"`
	SleepAfterS int      `json:"-"`
	TimeoutS    int      `json:"-"`
}

func (s *scaleSettings) UnmarshalJSON(b []byte) error {
	type plain scaleSettings
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*s = scaleSettings(p)
	s.UpPct, s.DownPct = 85, 50 // an older API says nothing: the defaults apply
	if s.UpPctRaw != nil {
		s.UpPct = *s.UpPctRaw
	}
	if s.DownPctRaw != nil {
		s.DownPct = *s.DownPctRaw
	}
	if s.Mode == "" {
		s.Mode = "always_on"
	}
	if s.CPUType == "" {
		s.CPUType = "auto"
	}
	if s.GPUType == "" {
		s.GPUType = "none"
	}
	for _, x := range []struct {
		raw *flexNum
		dst *int
		def int
	}{{s.ScaleMinRaw, &s.ScaleMin, 0}, {s.ScaleMaxRaw, &s.ScaleMax, 10}, {s.ConcRaw, &s.Concurrency, 80}, {s.SleepRaw, &s.SleepAfterS, 60}, {s.TimeoutRaw, &s.TimeoutS, 300}} {
		*x.dst = x.def
		if x.raw != nil {
			*x.dst = int(*x.raw)
		}
	}
	return nil
}

// scaleFlag checks one on-demand number: a whole number in range; with secs, a number of seconds or a duration (90s, 5m, 1h).
func scaleFlag(flag, v string, lo, hi int, secs bool) (int, string) {
	t := strings.TrimSpace(v)
	unit := ""
	if secs {
		unit = " seconds"
	}
	n, err := strconv.Atoi(t)
	if err != nil && secs {
		if d, derr := time.ParseDuration(t); derr == nil && d%time.Second == 0 {
			n, err = int(d/time.Second), nil
		}
	}
	if err != nil || n < lo || n > hi {
		return 0, fmt.Sprintf("--%s must be a whole number from %d to %d%s.", flag, lo, hi, unit)
	}
	return n, ""
}

// flexNum is a whole number the settings answer sends as a number or as a string of digits.
type flexNum int

func (n *flexNum) UnmarshalJSON(b []byte) error {
	t := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if t == "" || t == "null" {
		*n = 0
		return nil
	}
	v, err := strconv.Atoi(t)
	*n = flexNum(v)
	return err
}

// pctFlag checks one threshold flag: never empty, a whole number from 0 to 99.
func pctFlag(flag, label, v string, def int) (int, string) {
	t := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "%"))
	if t == "" {
		return 0, fmt.Sprintf("--%s (%s) cannot be empty: give a whole number from 0 to 99 (default %d).", flag, label, def)
	}
	n, err := strconv.Atoi(t)
	switch {
	case err != nil:
		if f, ferr := strconv.ParseFloat(t, 64); ferr == nil && f < 0 {
			return 0, fmt.Sprintf("--%s (%s) cannot be below 0: give a whole number from 0 to 99.", flag, label)
		}
		return 0, fmt.Sprintf("--%s (%s) must be a whole number from 0 to 99.", flag, label)
	case n < 0:
		return 0, fmt.Sprintf("--%s (%s) cannot be below 0: give a whole number from 0 to 99.", flag, label)
	case n > 99:
		return 0, fmt.Sprintf("--%s (%s) must be below 100: give a whole number from 0 to 99.", flag, label)
	}
	return n, ""
}

// printScale shows what is in force: the size per replica, the replicas, and how memory autoscales.
func printScale(a *App, svc service, s scaleSettings) error {
	name := svc.Name
	on := s.Enabled == nil || *s.Enabled
	lo, hi := 256, int(s.MemoryMB)
	if s.MinMB != nil {
		lo = *s.MinMB
	}
	if s.MaxMB != nil {
		hi = *s.MaxMB
	}
	if a.JSON {
		a.P.Result(map[string]any{"service": name, "cpu_millis": int(s.CPUMillis), "memory_mb": int(s.MemoryMB), "disk_mb": int(s.DiskMB), "replicas": int(s.Replicas),
			"autoscale_enabled": on, "autoscale_up_pct": s.UpPct, "autoscale_down_pct": s.DownPct, "autoscale_min_mb": lo, "autoscale_max_mb": hi,
			"cpu_type": s.CPUType, "gpu_type": s.GPUType,
			"scale_mode": s.Mode, "scale_min": s.ScaleMin, "scale_max": s.ScaleMax, "scale_concurrency": s.Concurrency, "scale_sleep_after_s": s.SleepAfterS, "request_timeout_s": s.TimeoutS})
		return nil
	}
	fields := []out.Field{{Name: "CPU", Value: vcpu(int(s.CPUMillis)) + " per replica"}, {Name: "Memory", Value: memory(int(s.MemoryMB)) + " per replica"}, {Name: "Disk", Value: memory(int(s.DiskMB)) + " per replica"}}
	add := func(name, format string, args ...any) {
		fields = append(fields, out.Field{Name: name, Value: fmt.Sprintf(format, args...)})
	}
	if s.Mode == "on_demand" {
		add("Scaling", "on demand, %d to %d replicas in each region", s.ScaleMin, s.ScaleMax)
		add("New replica", "when replicas each have %d concurrent requests", s.Concurrency)
		add("Sleeps", "after %ds with no requests", s.SleepAfterS)
		add("Request limit", "%ds, cold start included", s.TimeoutS)
		add("Billing", "per second while replicas are awake, plus ₹30 per million requests")
		a.card(name, fields...)
		return nil
	}
	add("Scaling", "always on, %s", a.replicasByRegion(svc, max(int(s.Replicas), 1)))
	if s.CPUType == "dedicated" {
		add("CPU type", "dedicated (billed on the CPU limit)")
	}
	if s.GPUType != "none" {
		add("GPU", "%s (one whole GPU per replica, billed per second)", strings.ToUpper(s.GPUType))
		if s.GPU != nil && s.GPU.Waiting {
			add("GPU machine", "waiting for one (%s so far; it usually takes about 10 minutes)", out.Took(time.Duration(s.GPU.WaitingS)*time.Second))
		}
	}
	if !on {
		add("Autoscaling", "off (every replica keeps %s of memory)", memory(int(s.MemoryMB)))
	} else {
		add("Autoscaling", "on, %s to %s of memory per replica, each region on its own", memory(lo), memory(hi))
		add("Scales up", "at %d%%, when the busiest replica stays there 5 minutes", s.UpPct)
		add("Scales down", "at %d%%, when every replica stays under it for an hour", s.DownPct)
	}
	a.card(name, fields...)
	return nil
}

// replicasByRegion says how many replicas run where: "2 replicas in india, 1 replica in us". The settings know the first region's only, so
// without the regions (an older API) it says that number alone.
func (a *App) replicasByRegion(svc service, n int) string {
	var parts []string
	if rs, _, err := a.serviceRegions(svc); err == nil {
		for _, r := range rs {
			if r.Replicas > 0 {
				parts = append(parts, count(int64(r.Replicas), "replica", "replicas")+" in "+r.Region)
			}
		}
	}
	if len(parts) == 0 {
		return count(int64(n), "replica", "replicas")
	}
	return strings.Join(parts, ", ")
}

func millicores(s string) (int, bool) {
	if strings.HasSuffix(s, "m") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "m"))
		return n, err == nil && n > 0
	}
	f, err := strconv.ParseFloat(s, 64)
	return int(f*1000 + 0.5), err == nil && f > 0
}

func mebibytes(s string) (int, bool) {
	mult := 1.0
	for _, u := range []struct {
		suf string
		m   float64
	}{{"Gi", 1024}, {"GB", 1024}, {"G", 1024}, {"Mi", 1}, {"MB", 1}, {"M", 1}} {
		if strings.HasSuffix(s, u.suf) {
			s, mult = strings.TrimSuffix(s, u.suf), u.m
			break
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	return int(f*mult + 0.5), err == nil && f > 0
}
