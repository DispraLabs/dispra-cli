package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestSettings(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/services/svc_1/settings", map[string]any{"generation": "7", "source_kind": "repo", "repo_id": "gh-1", "branch": "main", "root_dir": "", "watch_paths": []any{},
		"builder": "dockerfile", "dockerfile_path": "Dockerfile", "restart_policy": "on_failure", "max_restarts": "5", "healthcheck_path": "/healthz", "healthcheck_port": 9090})
	f.on("PATCH /v1/cloud/services/svc_1/settings", map[string]any{"generation": 8, "apply": "applied_now"})
	f.on("GET /v1/cloud/me", map[string]any{"org": "ws_1"})
	f.on("GET /v1/cloud/orgs/ws_1/github/repos", map[string]any{"repositories": []any{map[string]any{"repo_id": "gh-1", "full_name": "acme/shop"}, map[string]any{"repo_id": "gh-2", "full_name": "acme/api"}}})
	code, out, e := f.dcloud(t, "settings", "api")
	for _, want := range []string{"acme/shop", "every push", "/healthz on port 9090", "stops after 5 in a row"} {
		if code != 0 || !strings.Contains(out+e, want) {
			t.Fatalf("show lacks %q: %d %q %s", want, code, out, e)
		}
	}
	for _, bad := range [][]string{{"--watch-paths", "/apps"}, {"--watch-paths", "apps,../x"}, {"--builder", "nix"}, {"--restart", "maybe"}, {"--max-restarts", "101"}, {"--health-port", "0"}, {"--health-port", "web"}, {"--redeploy"}, {"--repo", "acme/none"}} {
		if code, _, _ := f.dcloud(t, append([]string{"settings", "api"}, bad...)...); code == 0 {
			t.Errorf("%v: exit 0", bad)
		}
	}
	if len(f.called("PATCH")) != 0 {
		t.Fatal("showing or a refused flag changed something")
	}
	if code, _, e := f.dcloud(t, "settings", "api", "--watch-paths", "apps/api, packages/shared/**", "--repo", "acme/api", "--start-command", ""); code != 0 {
		t.Fatalf("set: %d %s", code, e)
	}
	b := f.body(t, "PATCH /v1/cloud/services/svc_1/settings", 0)
	if !reflect.DeepEqual(b, map[string]any{"base_generation": float64(7), "watch_paths": []any{"apps/api", "packages/shared/**"}, "repo_id": "gh-2", "start_cmd": ""}) {
		t.Fatalf("body %v", b)
	}
	if code, _, e := f.dcloud(t, "settings", "api", "--watch-paths", ""); code != 0 {
		t.Fatalf("clear: %d %s", code, e)
	}
	if b := f.body(t, "PATCH /v1/cloud/services/svc_1/settings", 1); !reflect.DeepEqual(b["watch_paths"], []any{}) {
		t.Fatalf("clear body %v", b)
	}
	for i, x := range []struct {
		v    string
		want any
	}{{"8080", float64(8080)}, {"", nil}} {
		if code, _, e := f.dcloud(t, "settings", "api", "--health-port", x.v); code != 0 {
			t.Fatalf("health port: %d %s", code, e)
		}
		if got, ok := f.body(t, "PATCH /v1/cloud/services/svc_1/settings", 2+i)["healthcheck_port"]; !ok || got != x.want {
			t.Fatalf("health port %q: %v", x.v, got)
		}
	}
}
