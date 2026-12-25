package main

import (
	"flag"
	"fmt"
	"net/url"
	"sort"
	"strconv"

	"github.com/DispraLabs/dispra-cli/internal/out"
)

// metricsFlags prints a service's metrics over a range: CPU, memory and network out per replica (the agents' one-minute usage windows) and
// the service's traffic as its edges counted it (requests, errors, p50 and p95 latency). GET /v1/cloud/services/{svc}/metrics.
func metricsFlags(fs *flag.FlagSet) func(Env, []string) int {
	rng := fs.String("range", "1h", "1h, 3h, 24h, 7d or 30d")
	return func(env Env, args []string) int {
		return withTarget(env, func(a *App) error {
			switch *rng {
			case "1h", "3h", "24h", "7d", "30d":
			default:
				return a.refuse("invalid_range", "--range is 1h, 3h, 24h, 7d or 30d.")
			}
			svc, err := a.service(arg(args, 0))
			if err != nil {
				return err
			}
			var m metrics
			if err := a.get("/services/"+esc(svc.Svc)+"/metrics?range="+url.QueryEscape(*rng), &m); err != nil {
				return err
			}
			if a.JSON {
				a.P.Result(m)
				return nil
			}
			printMetrics(a, svc.Name, *rng, m)
			return nil
		})
	}
}

type metricPoint struct {
	T               string  `json:"t"`
	Replicas        int     `json:"replicas,omitempty"`
	CPUMillis       float64 `json:"cpu_millis"`
	CPUTotalMillis  float64 `json:"cpu_total_millis,omitempty"`
	MemoryBytes     int64   `json:"memory_bytes"`
	MemoryPeakBytes int64   `json:"memory_peak_bytes"`
	EgressBps       float64 `json:"egress_bps,omitempty"`
}

type requestSummary struct {
	Requests   int64    `json:"requests"`
	RPS        *float64 `json:"rps,omitempty"` // over the whole range, or since the service was created
	App5xx     int64    `json:"app_5xx"`
	EdgeFailed int64    `json:"edge_failed"`
	P50ms      *int     `json:"p50_ms,omitempty"`
	P95ms      *int     `json:"p95_ms,omitempty"`
}

type metrics struct {
	Range  string `json:"range"`
	StepS  int    `json:"step_s"`
	Since  string `json:"since"`
	Limits struct {
		CPUMillis int `json:"cpu_millis"`
		MemoryMB  int `json:"memory_mb"`
		DiskMB    int `json:"disk_mb"`
	} `json:"limits"`
	Current  *metricPoint  `json:"current"` // what the live replicas use now, whatever the range
	Series   []metricPoint `json:"series"`
	Replicas []struct {
		Node   string       `json:"node"`
		Slot   int          `json:"slot"`
		Dep    string       `json:"dep"`
		Cell   string       `json:"cell"`
		State  string       `json:"state"`
		Since  string       `json:"since"`
		Latest *metricPoint `json:"latest"`
		Disk   *struct {
			T          string `json:"t"`
			UsedBytes  int64  `json:"used_bytes"`
			QuotaBytes int64  `json:"quota_bytes"`
		} `json:"disk,omitempty"` // its temporary disk
	} `json:"replicas"`
	Disk *struct {
		UsedBytes int64 `json:"used_bytes"`
		SizeBytes int64 `json:"size_bytes"`
	} `json:"disk"` // its volumes
	ReplicaDisk *struct {
		UsedBytes  *int64           `json:"used_bytes"`
		QuotaBytes *int64           `json:"quota_bytes"`
		Series     []map[string]any `json:"series,omitempty"`
	} `json:"replica_disk,omitempty"` // the live replicas' temporary disk together
	Requests *struct {
		Series  []map[string]any `json:"series"`
		Summary requestSummary   `json:"summary"`
	} `json:"requests,omitempty"`
}

func printMetrics(a *App, name, rng string, m metrics) {
	memLimit := int64(m.Limits.MemoryMB) << 20
	var peak int64
	for _, p := range m.Series {
		if p.MemoryPeakBytes > peak {
			peak = p.MemoryPeakBytes
		}
	}
	look := a.P.OutLook
	rows := []out.Field{}
	pct := func(v, limit float64) string { // the gauge, when there is a limit to fill
		if limit <= 0 {
			return ""
		}
		return look.Bar(100 * v / limit)
	}
	if len(m.Series) > 0 {
		last := m.Series[len(m.Series)-1]
		if m.Current != nil {
			last = *m.Current
		}
		rows = append(rows, out.Field{Name: "CPU (newest minute, per replica)", Gauge: pct(last.CPUMillis, float64(m.Limits.CPUMillis)), Value: vcpu(int(last.CPUMillis+0.5)) + ofLimit(last.CPUMillis, float64(m.Limits.CPUMillis), vcpu(m.Limits.CPUMillis))})
		rows = append(rows, out.Field{Name: "Memory (peak)", Gauge: pct(float64(peak), float64(memLimit)), Value: human(peak) + ofLimit(float64(peak), float64(memLimit), human(memLimit))})
		rows = append(rows, out.Field{Name: "Network out (newest minute)", Value: human(int64(last.EgressBps)) + "/s"})
	}
	if d := m.ReplicaDisk; d != nil && d.UsedBytes != nil && d.QuotaBytes != nil {
		rows = append(rows, out.Field{Name: "Disk (all replicas)", Gauge: pct(float64(*d.UsedBytes), float64(*d.QuotaBytes)), Value: human(*d.UsedBytes) + ofLimit(float64(*d.UsedBytes), float64(*d.QuotaBytes), human(*d.QuotaBytes))})
	}
	if m.Disk != nil {
		rows = append(rows, out.Field{Name: "Volumes", Gauge: pct(float64(m.Disk.UsedBytes), float64(m.Disk.SizeBytes)), Value: human(m.Disk.UsedBytes) + ofLimit(float64(m.Disk.UsedBytes), float64(m.Disk.SizeBytes), human(m.Disk.SizeBytes))})
	}
	if r := m.Requests; r != nil {
		s := r.Summary
		req := strconv.FormatInt(s.Requests, 10)
		if s.RPS != nil && s.Requests > 0 {
			req += " (" + perTime(*s.RPS) + ")"
		}
		rows = append(rows, out.Field{Name: "Requests", Value: req})
		if s.Requests > 0 {
			rows = append(rows, out.Field{Name: "Errors", Value: fmt.Sprintf("%.2f%% (%d app 5xx, %d at the edge)", 100*float64(s.App5xx+s.EdgeFailed)/float64(s.Requests), s.App5xx, s.EdgeFailed)})
		}
		if s.P95ms != nil && s.P50ms != nil {
			rows = append(rows, out.Field{Name: "Latency", Value: fmt.Sprintf("p50 %d ms, p95 %d ms", *s.P50ms, *s.P95ms)})
		}
	}
	if len(rows) == 0 {
		a.say("%s, last %s: nothing was reported in this range: numbers appear a minute after the service runs.", name, rng)
		return
	}
	a.card(name+", last "+rng, rows...)
	if len(m.Replicas) == 0 {
		return
	}
	sort.SliceStable(m.Replicas, func(i, j int) bool { return m.Replicas[i].Slot < m.Replicas[j].Slot })
	reps := [][]string{}
	for _, r := range m.Replicas {
		cpu, mem := "-", "-"
		if r.Latest != nil {
			cpu, mem = vcpu(int(r.Latest.CPUMillis+0.5)), human(r.Latest.MemoryBytes)
		}
		reps = append(reps, []string{strconv.Itoa(r.Slot), r.Cell, r.Node, dash(r.State), cpu, mem})
	}
	a.table([]string{"REPLICA", "CELL", "NODE", "STATE", "CPU", "MEMORY"}, reps)
}

// perTime is a rate per second; a slow one per minute or per hour, so it doesn't read as nothing.
func perTime(rps float64) string {
	switch {
	case rps >= 0.95:
		return fmt.Sprintf("%.1f/s", rps)
	case rps*60 >= 0.95:
		return fmt.Sprintf("%.1f/min", rps*60)
	}
	return fmt.Sprintf("%.1f/h", rps*3600)
}

// ofLimit is " (41% of 1000m)", or nothing when there is no limit.
func ofLimit(v, limit float64, limitText string) string {
	if limit <= 0 {
		return ""
	}
	return fmt.Sprintf(" (%.0f%% of %s)", 100*v/limit, limitText)
}
