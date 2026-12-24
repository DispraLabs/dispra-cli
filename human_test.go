package main

import (
	"strings"
	"testing"
)

// No command but dcloud api shows a person JSON: each has words of its own.
func TestPeopleSeeNoJSON(t *testing.T) {
	f, p := twoEnvs(t)
	any1 := func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	ip := any1("pip", "pip_1", "name", "db-ip", "address", "203.0.113.10", "region", "india")
	bkt := any1("bkt", "bkt_1", "name", "uploads", "region", "india", "state", "active", "endpoint", "https://s3.example.com", "s3_name", "uploads-x1")
	vol := any1("vol", "vol_1", "name", "data", "size_bytes", 1<<30, "state", "ready")
	f.on("GET /v1/cloud/environments/env_1/services", map[string]any{"services": []any{any1("svc", "svc_1", "name", "api", "dep", "dep_1", "dep_state", "live", "cpu_millis", 500, "memory_mb", 512)}})
	f.on("GET /v1/cloud/orgs/ws_1/members", map[string]any{"members": []any{}})
	f.on("POST /v1/cloud/projects", any1("prj", "prj_9"))
	f.on("PATCH /v1/cloud/projects/prj_1", any1("prj", "prj_1"))
	f.on("POST /v1/cloud/projects/prj_1/environments", any1("env", "env_3"))
	f.on("POST /v1/cloud/services/svc_1/restart", any1("ok", true))
	f.on("POST /v1/cloud/services/svc_1/stop", any1("ok", true))
	f.on("DELETE /v1/cloud/services/svc_1", any1("purge_at", "2026-12-30T00:00:00Z"))
	f.on("POST /v1/cloud/services/svc_1/deployments", any1("dep", "dep_2"))
	f.on("GET /v1/cloud/projects/prj_1/ips", map[string]any{"ips": []any{ip}})
	f.on("POST /v1/cloud/projects/prj_1/ips", ip)
	f.on("GET /v1/cloud/environments/env_1/buckets", map[string]any{"buckets": []any{bkt}})
	f.on("POST /v1/cloud/environments/env_1/buckets", bkt)
	f.on("GET /v1/cloud/buckets/bkt_1/objects", map[string]any{"objects": []any{any1("key", "photos/", "folder", true), any1("key", "a.txt", "size", 2048, "modified_at", "2026-12-20T10:00:00Z")}})
	f.on("GET /v1/cloud/buckets/bkt_1/objects/info", any1("key", "a.txt", "size", 2048, "content_type", "text/plain", "modified_at", "2026-12-20T10:00:00Z"))
	f.on("POST /v1/cloud/buckets/bkt_1/objects/folder", any1("key", "photos/"))
	f.on("DELETE /v1/cloud/buckets/bkt_1/objects", any1("key", "a.txt", "files", 1, "done", true))
	f.on("GET /v1/cloud/environments/env_1/volumes", map[string]any{"volumes": []any{vol}})
	f.on("POST /v1/cloud/environments/env_1/volumes", vol)
	f.on("GET /v1/cloud/services/svc_1/endpoints", map[string]any{"endpoints": []any{any1("id", "ep_1", "type", "public_http", "url", "https://api.example.com", "port", 8080, "label", "public")}})
	f.on("POST /v1/cloud/services/svc_1/endpoints", any1("id", "ep_1", "type", "public_http", "url", "https://api.example.com", "port", 8080, "label", "public"))
	f.on("GET /v1/cloud/services/svc_1/networking", any1("vpc", any1("name", "default"), "outbound", "shared"))
	for _, c := range []struct {
		args string
		want string // on either stream
	}{
		{"status", "0.5 vCPU"}, {"projects", "Shop"}, {"project show prj_1", "prj_1"}, {"project create Lab2", "https://cloud.dispralabs.com/w/ws_1/prj_9"},
		{"project update prj_1 --name Shop2", "Updated"}, {"environments", "staging"}, {"env create qa", "Created the environment qa"}, {"restart api", "restarting"},
		{"--yes stop api", "dcloud start api"}, {"--yes delete api", "with its variables and addresses"}, {"redeploy api", "dep_2"}, {"ips", "203.0.113.10"}, {"ip show db-ip", "Bangalore|india"},
		{"--yes ip reserve db-ip --region india", "dcloud ip attach db-ip"}, {"buckets", "uploads"}, {"bucket show uploads", "BUCKET_NAME"},
		{"bucket create uploads --region india", "dcloud bucket link uploads"}, {"bucket files uploads", "photos/"}, {"bucket file uploads a.txt", "text/plain"},
		{"bucket mkdir uploads photos", "Created photos/"}, {"--yes bucket rm uploads a.txt", "Deleted a.txt"}, {"volumes", "1 GiB"}, {"volume create data --size 1Gi", "dcloud volume attach data"},
		{"domains api", "https://api.example.com"}, {"endpoint add api public_http", "{{ api.$URL.public }}"}, {"network api", "Leaves from"},
	} {
		code, o, e := p.dcloud(true, "", strings.Fields(c.args)...)
		all := o + e
		found := false
		for _, w := range strings.Split(c.want, "|") {
			found = found || strings.Contains(all, w)
		}
		if code != 0 || !found {
			t.Errorf("dcloud %s: exit %d, no %q in\n%s", c.args, code, c.want, all)
		}
		if strings.Contains(all, `": `) || strings.Contains(all, "\x1b") {
			t.Errorf("dcloud %s shows JSON or escapes:\n%s", c.args, all)
		}
	}
}

func TestEveryCommandIsInAHelpGroup(t *testing.T) {
	in := map[string]bool{}
	for _, g := range helpGroups {
		for _, n := range g.commands {
			if _, ok := commands[n]; !ok || in[n] {
				t.Errorf("%s: no such command, or twice", n)
			}
			in[n] = true
		}
	}
	for n := range commands {
		if !in[n] {
			t.Errorf("%s is in no group", n)
		}
	}
}
