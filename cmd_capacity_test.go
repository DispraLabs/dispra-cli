package main

import (
	"net/http"
	"strings"
	"testing"
)

// "Try again in 24 hours" is said at once, not after the client's own retries.
func TestTryAgainTomorrowIsNotRetried(t *testing.T) {
	f := newFakeAPI(t)
	calls := 0
	f.on("POST /v1/cloud/environments/env_1/buckets", func(*http.Request) (int, any) {
		calls++
		return 503, apiErr{"BUCKET_NO_POOL", "This can't be created right now. Please try again in 24 hours."}
	})
	code, out, e := f.dcloud(t, "bucket", "create", "uploads", "--region", "us")
	if code == 0 || calls != 1 || !strings.Contains(out+e, "try again in 24 hours") {
		t.Fatalf("exit %d after %d calls: %q %q", code, calls, out, e)
	}
}

func TestADeploymentWithoutAServerSaysTryAgainTomorrow(t *testing.T) {
	f := newFakeAPI(t)
	f.on("POST /v1/cloud/services/svc_1/deploy", map[string]any{"dep": "dep_1"})
	f.on("POST /v1/cloud/services/svc_1/deployments", map[string]any{"dep": "dep_1"})
	f.on("GET /v1/cloud/services/svc_1/settings", map[string]any{"source": "git", "source_kind": "repo", "branch": "main"})
	f.on("GET /v1/cloud/services/svc_1/deployments/dep_1", map[string]any{"dep": "dep_1", "state": "failed", "error_code": "CAPACITY_UNAVAILABLE"})
	code, out, e := f.dcloud(t, "deploy", "api", "--wait")
	if code != 1 || !strings.Contains(out+e, "Please try again in 24 hours") || strings.Contains(out+e, "CAPACITY") || strings.Contains(out+e, "build log") {
		t.Fatalf("exit %d: %q %q", code, out, e)
	}
}
