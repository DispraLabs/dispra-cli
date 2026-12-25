package main

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestEnvironmentRenameAndDelete(t *testing.T) {
	f := newFakeAPI(t)
	p := newPerson(t, f)
	inFolder(t, "project: prj_1\nenvironment: production\n")
	const one = "/v1/cloud/environments/env_1"
	f.on("PATCH "+one, map[string]any{"env": "env_1", "status": "updated"})
	if code, _, e := p.dcloud(true, "", "env", "rename", "Production", "live"); code != 0 || !strings.Contains(e, "Change it to live") {
		t.Fatalf("rename: %d %s", code, e)
	}
	if b := f.body(t, "PATCH "+one, 0); b["name"] != "live" {
		t.Fatalf("body %v", b)
	}
	f.on("GET "+one+"/delete-preview", map[string]any{"services": []any{map[string]any{"name": "web"}}, "volumes": []any{map[string]any{"name": "data"}}})
	f.on("DELETE "+one, map[string]any{"env": "env_1", "status": "deleted"})
	for _, answer := range []string{"\n", "y\n", "staging\n"} {
		if code, _, _ := p.dcloud(true, answer, "env", "delete", "production"); code == 0 || len(f.called("DELETE ")) != 0 {
			t.Fatalf("answer %q deleted it", answer)
		}
	}
	if code, o, _ := p.dcloud(false, "", "--json", "env", "delete", "production"); code != 2 || !strings.Contains(o, "web") || !strings.Contains(o, "data") || len(f.called("DELETE ")) != 0 {
		t.Fatalf("agent: %d %s", code, o)
	}
	if code, _, _ := p.dcloud(true, "", "--yes", "env", "delete", "nope"); code == 0 || len(f.called("DELETE ")) != 0 {
		t.Fatal("an unknown environment")
	}
	if code, _, e := p.dcloud(true, "production\n", "env", "delete", "production"); code != 0 || len(f.called("DELETE ")) != 1 {
		t.Fatalf("delete: %d %s", code, e)
	}
}

func TestRegions(t *testing.T) {
	f := newFakeAPI(t)
	const path = "/v1/cloud/services/svc_1/regions"
	in := map[string]any{"region": "india", "replicas": 2, "dep_state": "live", "live_dep": "dep_1"}
	f.on("GET "+path, map[string]any{"svc": "svc_1", "regions": []any{in}})
	f.on("POST "+path, map[string]any{"svc": "svc_1", "region": "us"})
	f.on("PATCH "+path+"/us", map[string]any{"replicas": 3})
	f.on("DELETE "+path+"/india", map[string]any{"status": "removed"})
	if code, o, e := f.dcloud(t, "regions", "api"); code != 0 || !strings.Contains(o, "india") || !strings.Contains(o, "dep_1") {
		t.Fatalf("list: %d %s %s", code, o, e)
	}
	if code, _, e := f.dcloud(t, "region", "add", "api", "us"); code != 0 || !reflect.DeepEqual(f.body(t, "POST "+path, 0), map[string]any{"region": "us"}) {
		t.Fatalf("add: %d %s", code, e)
	}
	if code, _, e := f.dcloud(t, "region", "set", "api", "us", "--replicas", "3"); code != 0 || f.body(t, "PATCH "+path+"/us", 0)["replicas"] != float64(3) {
		t.Fatalf("set: %d %s", code, e)
	}
	if code, _, e := f.dcloud(t, "--yes", "region", "remove", "api", "india"); code == 0 || !strings.Contains(e, "only in india") || len(f.called("DELETE")) != 0 {
		t.Fatalf("the last region: %d %s", code, e)
	}
	f.on("GET "+path, map[string]any{"svc": "svc_1", "regions": []any{in, map[string]any{"region": "us", "replicas": 1}}})
	if code, _, _ := f.dcloud(t, "--json", "region", "remove", "api", "india"); code != 2 || len(f.called("DELETE")) != 0 {
		t.Fatal("removed without a yes")
	}
	if code, _, e := f.dcloud(t, "--yes", "region", "remove", "api", "india"); code != 0 || len(f.called("DELETE")) != 1 {
		t.Fatalf("remove: %d %s", code, e)
	}
	for _, bad := range [][]string{{"add", "api", "mars"}, {"set", "api", "us"}, {"add", "api", "us", "--replicas", "101"}} {
		if code, _, _ := f.dcloud(t, append([]string{"region"}, bad...)...); code == 0 {
			t.Errorf("%v: exit 0", bad)
		}
	}
}

func TestVolumeManage(t *testing.T) {
	f := newFakeAPI(t)
	att := map[string]any{"svc": "svc_1", "name": "api", "mount_path": "/data"}
	vol := map[string]any{"vol": "vol_1", "name": "data", "size_bytes": 10 << 30, "state": "ready", "attachments": []any{att}, "backup_policy": map[string]any{"enabled": true, "interval_s": 86400, "retention": 7},
		"backup_count": 7, "backup_bytes": 3 << 20}
	f.on("GET /v1/cloud/environments/env_1/volumes", map[string]any{"volumes": []any{vol}})
	f.on("PATCH /v1/cloud/volumes/vol_1", vol)
	f.on("DELETE /v1/cloud/volumes/vol_1/attachments/svc_1", map[string]any{"needs_redeploy": true})
	f.on("DELETE /v1/cloud/volumes/vol_1", map[string]any{"vol": "vol_1", "status": "soft_deleted", "purge_after": "2026-12-31T10:00:00Z"})
	f.on("POST /v1/cloud/volumes/vol_1/undelete", vol)
	f.on("GET /v1/cloud/volumes/vol_1/backups", map[string]any{"backups": []any{map[string]any{"bkp": "bkp_1", "state": "complete", "kind": "scheduled", "size_bytes": 1 << 20, "taken_at": nil, "created_at": "2026-12-20T10:00:00Z"}}})
	f.on("POST /v1/cloud/services/svc_1/restore", map[string]any{"status": "restoring"})
	if code, o, e := f.dcloud(t, "volume", "show", "data"); code != 0 || !strings.Contains(o+e, "every day, the last 7 kept; 7 use ") {
		t.Fatalf("show: %d %s %s", code, o, e)
	}
	if code, _, e := f.dcloud(t, "volume", "update", "data", "--size", "5Gi", "--shrink", "--backup-every", "6h", "--keep", "14", "--backups", "on"); code != 0 {
		t.Fatalf("update: %d %s", code, e)
	}
	want := map[string]any{"size_bytes": float64(5 << 30), "confirm": true, "backup_policy": map[string]any{"enabled": true, "interval_s": float64(21600), "retention": float64(14)}}
	if b := f.body(t, "PATCH /v1/cloud/volumes/vol_1", 0); !reflect.DeepEqual(b, want) {
		t.Fatalf("body %v", b)
	}
	for _, bad := range [][]string{{}, {"--shrink"}, {"--size", "1500Mi"}, {"--size", "0Gi"}, {"--backups", "maybe"}, {"--backup-every", "1m"}, {"--keep", "400"}} {
		if code, _, _ := f.dcloud(t, append([]string{"volume", "update", "data"}, bad...)...); code == 0 {
			t.Errorf("%v: exit 0", bad)
		}
	}
	if len(f.called("PATCH")) != 1 {
		t.Fatal("a refused flag changed something")
	}
	if code, o, _ := f.dcloud(t, "volume", "backups", "data"); code != 0 || !strings.Contains(o, "bkp_1") {
		t.Fatalf("backups: %d %s", code, o)
	}
	for _, c := range [][]string{{"detach", "data", "api"}, {"delete", "data"}, {"restore", "data", "bkp_1", "--in-place"}} {
		before := len(f.called("DELETE")) + len(f.called("POST"))
		if code, _, _ := f.dcloud(t, append([]string{"--json", "volume"}, c...)...); code != 2 || len(f.called("DELETE"))+len(f.called("POST")) != before {
			t.Errorf("%v went ahead without a yes", c)
		}
		if code, _, e := f.dcloud(t, append([]string{"--yes", "volume"}, c...)...); code != 0 {
			t.Errorf("%v: %d %s", c, code, e)
		}
	}
	if b := f.body(t, "POST /v1/cloud/services/svc_1/restore", 0); b["bkp"] != "bkp_1" || b["confirm"] != true {
		t.Fatalf("restore body %v", b)
	}
	if code, _, e := f.dcloud(t, "volume", "undelete", "vol_1"); code != 0 {
		t.Fatalf("undelete: %d %s", code, e)
	}
	if code, _, _ := f.dcloud(t, "volume", "undelete", "data"); code == 0 {
		t.Fatal("undelete by name")
	}
	// for good: only by id, only once it is deleted, only with a yes
	f.on("GET /v1/cloud/volumes/vol_1", vol)
	f.on("POST /v1/cloud/volumes/vol_1/purge", map[string]any{"vol": "vol_1", "status": "purged"})
	for _, c := range [][]string{{"--yes", "volume", "purge", "data"}, {"--yes", "volume", "purge", "vol_1"}} {
		if code, _, _ := f.dcloud(t, c...); code == 0 {
			t.Fatalf("%v: exit 0", c)
		}
	}
	gone := map[string]any{"vol": "vol_1", "name": "data", "size_bytes": 10 << 30, "state": "soft_deleted", "attachments": []any{}}
	f.on("GET /v1/cloud/volumes/vol_1", gone)
	if code, _, _ := f.dcloud(t, "--json", "volume", "purge", "vol_1"); code != 2 || len(f.called("POST /v1/cloud/volumes/vol_1/purge")) != 0 {
		t.Fatal("purged without a yes")
	}
	if code, _, e := f.dcloud(t, "--yes", "volume", "purge", "vol_1"); code != 0 {
		t.Fatalf("purge: %d %s", code, e)
	}
	if b := f.body(t, "POST /v1/cloud/volumes/vol_1/purge", 0); b["confirm"] != true {
		t.Fatalf("purge body %v", b)
	}
}

func TestGroups(t *testing.T) {
	f := newFakeAPI(t)
	const path = "/v1/cloud/environments/env_1/groups"
	f.on("GET "+path, map[string]any{"groups": []any{map[string]any{"grp": "grp_1", "name": "Backend"}}})
	f.on("POST "+path, map[string]any{"grp": "grp_2"})
	f.on("PATCH "+path+"/grp_1", map[string]any{"grp": "grp_1"})
	f.on("DELETE "+path+"/grp_1", map[string]any{"grp": "grp_1"})
	f.on("PUT /v1/cloud/services/svc_1/group", map[string]any{"svc": "svc_1"})
	for _, c := range [][]string{{"groups"}, {"group", "create", "Web"}, {"group", "rename", "backend", "API"}, {"group", "move", "api", "Backend"}, {"group", "move", "api", "none"}, {"group", "delete", "Backend"}} {
		if code, _, e := f.dcloud(t, c...); code != 0 {
			t.Fatalf("%v: %d %s", c, code, e)
		}
	}
	if a, b := f.body(t, "PUT /v1/cloud/services/svc_1/group", 0), f.body(t, "PUT /v1/cloud/services/svc_1/group", 1); a["grp"] != "grp_1" || b["grp"] != nil {
		t.Fatalf("moves %v %v", a, b)
	}
}

func TestWebhooks(t *testing.T) {
	f := newFakeAPI(t)
	const path = "/v1/cloud/projects/prj_1/webhooks"
	f.on("GET /v1/cloud/projects/prj_1", map[string]any{"name": "Shop"})
	f.on("GET "+path, map[string]any{"webhooks": []any{map[string]any{"whk": "whk_1", "url": "https://a.com/h", "events": []any{"deployment.failed"}, "enabled": false, "healthy": true}}})
	f.on("PUT "+path+"/new", map[string]any{"whk": "whk_2", "status": "created"})
	f.on("PUT "+path+"/whk_1", map[string]any{"whk": "whk_1", "status": "updated"})
	f.on("DELETE "+path+"/whk_1", map[string]any{"status": "deleted"})
	f.on("POST "+path+"/whk_1/test", map[string]any{"status": "queued"})
	f.on("GET /v1/cloud/projects/prj_1/webhook-deliveries", map[string]any{"deliveries": []any{map[string]any{"at": "2026-12-20T10:00:00Z", "event": "deployment.failed", "whk": "whk_1", "status_code": 500, "state": "failed"}}, "next_cursor": "n2"})
	f.on("GET /v1/cloud/projects/prj_1/webhook-secret", map[string]any{"masked": "whsec_..abcd"})
	f.on("POST /v1/cloud/projects/prj_1/webhook-secret/reveal", map[string]any{"secret": "whsec_full"})
	f.on("POST /v1/cloud/projects/prj_1/webhook-secret/rotate", map[string]any{"secret": "whsec_new"})
	if code, o, e := f.dcloud(t, "webhooks"); code != 0 || !strings.Contains(o, "paused") {
		t.Fatalf("list: %d %s %s", code, o, e)
	}
	if code, _, e := f.dcloud(t, "webhook", "create", "https://b.com", "--events", "deployment.succeeded, deployment.failed"); code != 0 || !reflect.DeepEqual(f.body(t, "PUT "+path+"/new", 0)["events"], []any{"deployment.succeeded", "deployment.failed"}) {
		t.Fatalf("create: %d %s", code, e)
	}
	// an update keeps what it does not name
	if code, _, e := f.dcloud(t, "webhook", "update", "https://a.com/h", "--enabled", "on"); code != 0 {
		t.Fatalf("update: %d %s", code, e)
	}
	if b := f.body(t, "PUT "+path+"/whk_1", 0); !reflect.DeepEqual(b, map[string]any{"url": "https://a.com/h", "events": []any{"deployment.failed"}, "enabled": true}) {
		t.Fatalf("body %v", b)
	}
	if code, _, _ := f.dcloud(t, "webhook", "update", "whk_1", "--events", "all"); code != 0 || !reflect.DeepEqual(f.body(t, "PUT "+path+"/whk_1", 1), map[string]any{"url": "https://a.com/h", "events": []any{}}) {
		t.Fatal("every event")
	}
	if code, o, e := f.dcloud(t, "webhook", "deliveries", "--failed"); code != 0 || !strings.Contains(o, "500") || !strings.Contains(e, "--cursor n2") || !strings.Contains(f.called("GET /v1/cloud/projects/prj_1/webhook-deliveries")[0], "state=failed") {
		t.Fatalf("deliveries: %d %s %s", code, o, e)
	}
	if code, _, e := f.dcloud(t, "webhook", "deliveries", "https://a.com/h", "--failed", "--search", "503"); code != 0 {
		t.Fatalf("deliveries of one: %d %s", code, e)
	}
	for _, want := range []string{"whk=whk_1", "state=failed", "q=503"} {
		if got := f.called("GET /v1/cloud/projects/prj_1/webhook-deliveries")[1]; !strings.Contains(got, want) {
			t.Errorf("deliveries of one: %s lacks %s", got, want)
		}
	}
	if _, o, _ := f.dcloud(t, "webhook", "secret"); strings.Contains(o, "full") || !strings.Contains(o, "abcd") {
		t.Fatalf("secret: %s", o)
	}
	if _, o, _ := f.dcloud(t, "webhook", "secret", "--reveal"); strings.TrimSpace(o) != "whsec_full" {
		t.Fatalf("reveal: %s", o)
	}
	for _, c := range [][]string{{"secret", "--rotate"}, {"delete", "whk_1"}} {
		if code, _, _ := f.dcloud(t, append([]string{"--json", "webhook"}, c...)...); code != 2 {
			t.Errorf("%v went ahead without a yes", c)
		}
		if code, _, e := f.dcloud(t, append([]string{"--yes", "webhook"}, c...)...); code != 0 {
			t.Errorf("%v: %d %s", c, code, e)
		}
	}
	if code, _, e := f.dcloud(t, "webhook", "test", "whk_1"); code != 0 {
		t.Fatalf("test: %d %s", code, e)
	}
	for _, bad := range [][]string{{}, {"update", "whk_1"}, {"create"}, {"secret", "--reveal", "--rotate"}, {"nope"}} {
		if code, _, _ := f.dcloud(t, append([]string{"webhook"}, bad...)...); code == 0 {
			t.Errorf("%v: exit 0", bad)
		}
	}
}

func TestHistory(t *testing.T) {
	f := newFakeAPI(t)
	state := "building"
	f.on("GET /v1/cloud/services/svc_1/deployments", func(*http.Request) (int, any) {
		return 200, map[string]any{"deployments": []any{map[string]any{"dep": "dep_2", "state": state, "branch": "main", "sha": "0123456789abcdef", "created_at": 1796465702}}, "next_cursor": "n2"}
	})
	f.on("POST /v1/cloud/services/svc_1/deployments/dep_2/cancel", map[string]any{"dep": "dep_2", "state": "cancelled"})
	f.on("GET /v1/cloud/projects/prj_1/activity", map[string]any{"events": []any{map[string]any{"at": "2026-12-20T10:00:00Z", "summary": "Volume restored", "svc": nil, "vol": "vol_1", "name": nil, "actor": map[string]any{"user_id": "u"}}}})
	f.on("GET /v1/cloud/projects/prj_1/api-calls", map[string]any{"calls": []any{map[string]any{"at": "2026-12-20T10:00:00Z", "method": "GET", "endpoint": "/v1/cloud/me", "code": "OK", "duration_ms": 12, "key_name": "ci", "request_id": "req_9"}}})
	if code, o, e := f.dcloud(t, "deployments", "api"); code != 0 || !strings.Contains(o, "0123456") || strings.Contains(o, "01234567") || !strings.Contains(e, "n2") {
		t.Fatalf("deployments: %d %s %s", code, o, e)
	}
	if code, _, e := f.dcloud(t, "cancel", "api"); code != 0 || len(f.called("POST")) != 1 {
		t.Fatalf("cancel: %d %s", code, e)
	}
	state = "live"
	if code, _, _ := f.dcloud(t, "cancel", "api"); code == 0 || len(f.called("POST")) != 1 {
		t.Fatal("cancelled what had ended")
	}
	if code, o, e := f.dcloud(t, "activity"); code != 0 || !strings.Contains(o, "Volume restored") || !strings.Contains(o, "vol_1") {
		t.Fatalf("activity: %d %s %s", code, o, e)
	}
	if code, _, _ := f.dcloud(t, "activity", "--all"); code != 0 || strings.Contains(f.called("GET /v1/cloud/projects/prj_1/activity")[1], "env=") {
		t.Fatal("--all is every environment")
	}
	if code, o, _ := f.dcloud(t, "calls", "--filter", "slow", "--search", "req_9"); code != 0 || !strings.Contains(o, "req_9") {
		t.Fatalf("calls: %d %s", code, o)
	}
}
