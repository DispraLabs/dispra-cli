package main

import (
	"strings"
	"testing"
)

func TestMetrics(t *testing.T) {
	f := newFakeAPI(t)
	pt := map[string]any{"t": "2026-12-18T10:00:00Z", "replicas": 1, "cpu_millis": 410.0, "memory_bytes": 500 << 20, "memory_peak_bytes": 600 << 20, "egress_bps": 2048.0}
	now := map[string]any{"t": "2026-12-18T10:02:00Z", "replicas": 1, "cpu_millis": 250.0, "memory_bytes": 500 << 20, "egress_bps": 2048.0}
	f.on("GET /v1/cloud/services/svc_1/metrics", map[string]any{"range": "3h", "step_s": 180, "current": now, "limits": map[string]any{"cpu_millis": 1000, "memory_mb": 1024},
		"series": []any{pt}, "replicas": []any{map[string]any{"node": "node_1", "slot": 0, "cell": "cell-in", "state": "running", "latest": pt}},
		"disk": map[string]any{"used_bytes": 1 << 30, "size_bytes": 4 << 30}, "replica_disk": map[string]any{"used_bytes": 256 << 20, "quota_bytes": 1 << 30, "series": []any{}},
		"requests": map[string]any{"series": []any{map[string]any{"t": "2026-12-18T10:00:00Z", "requests": 360}},
			"summary": map[string]any{"requests": 360, "rps": 0.0333, "app_5xx": 3, "edge_failed": 1, "p50_ms": 30, "p95_ms": 150}}})
	code, out, errOut := f.dcloud(t, "metrics", "api", "--range", "3h")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{"0.25 vCPU (25% of 1 vCPU)", "600 MiB (59% of 1 GiB)", "360 (2.0/min)", "1.11% (3 app 5xx, 1 at the edge)", "p50 30 ms, p95 150 ms", "cell-in", "Disk (all replicas)", "256 MiB (25% of 1 GiB)", "Volumes", "1 GiB (25% of 4 GiB)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if c := f.called("GET /v1/cloud/services/svc_1/metrics"); len(c) != 1 || !strings.Contains(c[0], "range=3h") {
		t.Fatalf("calls %v", c)
	}
	if code, _, _ := f.dcloud(t, "metrics", "api", "--range", "2h"); code == 0 {
		t.Fatal("a range outside the list must be refused")
	}
}
