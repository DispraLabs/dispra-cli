package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestBuckets(t *testing.T) {
	f := newFakeAPI(t)
	files := "https://files.us.dispracloud.app/dsp-us-1"
	bkt := map[string]any{"bkt": "bkt_1", "name": "uploads", "region": "us", "city": "New Jersey", "s3_name": "dsp-us-1", "endpoint": "https://s3.us.dispracloud.app",
		"aws_region": "us", "files_url": files, "public": true, "state": "ready", "stored_bytes": 3 << 30, "object_count": 12,
		"links": []any{map[string]any{"svc": "svc_1", "name": "api"}}}
	f.on("GET /v1/cloud/environments/env_1/buckets", map[string]any{"buckets": []any{bkt}})
	code, out, e := f.dcloud(t, "buckets")
	if code != 0 || !strings.Contains(out, "uploads") || !strings.Contains(out, "3 GiB") || !strings.Contains(out, "public") || !strings.Contains(out, "api") {
		t.Fatalf("list: %d %q %q", code, out, e)
	}

	f.on("POST /v1/cloud/environments/env_1/buckets", bkt)
	if code, _, e := f.dcloud(t, "bucket", "create", "uploads", "--region", "us", "--public"); code != 0 {
		t.Fatalf("create: %d %s", code, e)
	}
	if b := f.body(t, "POST /v1/cloud/environments/env_1/buckets", 0); b["name"] != "uploads" || b["region"] != "us" || b["public"] != true {
		t.Fatalf("create body %v", b)
	}
	if code, _, _ := f.dcloud(t, "bucket", "create", "x"); code == 0 {
		t.Fatal("create without a region must be refused")
	}
	if code, _, _ := f.dcloud(t, "bucket", "create", "x", "--region", "mumbai"); code == 0 {
		t.Fatal("an unknown region must be refused")
	}

	f.on("PATCH /v1/cloud/buckets/bkt_1", bkt)
	if code, _, e := f.dcloud(t, "bucket", "quota", "uploads", "50Gi"); code != 0 {
		t.Fatalf("quota: %d %s", code, e)
	}
	if b := f.body(t, "PATCH /v1/cloud/buckets/bkt_1", 0); b["quota_bytes"] != float64(50<<30) {
		t.Fatalf("quota body %v", b)
	}
	if code, _, e := f.dcloud(t, "bucket", "quota", "uploads", "none"); code != 0 {
		t.Fatalf("no quota: %d %s", code, e)
	}
	if b := f.body(t, "PATCH /v1/cloud/buckets/bkt_1", 1); b["quota_bytes"] != float64(0) { // null would mean "nothing to change"
		t.Fatalf("no quota body %v", b)
	}

	f.on("POST /v1/cloud/buckets/bkt_1/keys", map[string]any{"key": "bky_1", "name": "ci", "permission": "read", "access_key_id": "DSPK0123456789ABCDEF", "secret_access_key": "s3cr3t"})
	code, out, e = f.dcloud(t, "bucket", "key", "create", "uploads", "ci", "--permission", "read", "--prefix", "builds/")
	if code != 0 || !strings.Contains(out, "s3cr3t") || !strings.Contains(out, "https://s3.us.dispracloud.app") {
		t.Fatalf("key create: %d %q %q", code, out, e)
	}
	if b := f.body(t, "POST /v1/cloud/buckets/bkt_1/keys", 0); b["permission"] != "read" || b["prefix"] != "builds/" {
		t.Fatalf("key body %v", b)
	}

	f.on("POST /v1/cloud/buckets/bkt_1/links", map[string]any{"bkt": "bkt_1", "svc": "svc_1", "variables": []any{"AWS_ENDPOINT_URL_S3", "BUCKET_NAME"}})
	code, out, e = f.dcloud(t, "bucket", "link", "uploads", "api", "--var-prefix", "UPLOADS_")
	if code != 0 || !strings.Contains(out+e, "AWS_ENDPOINT_URL_S3") {
		t.Fatalf("link: %d %q %q", code, out, e)
	}
	if b := f.body(t, "POST /v1/cloud/buckets/bkt_1/links", 0); b["svc"] != "svc_1" || b["var_prefix"] != "UPLOADS_" {
		t.Fatalf("link body %v", b)
	}

	f.on("PATCH /v1/cloud/buckets/bkt_1/links/svc_1", map[string]any{"svc": "svc_1", "needs_redeploy": true})
	if code, out, e = f.dcloud(t, "bucket", "edit-link", "uploads", "api", "--var-prefix", "none", "--permission", "read"); code != 0 || !strings.Contains(out+e, "dcloud redeploy api") {
		t.Fatalf("edit link: %d %q %q", code, out, e)
	}
	if b := f.body(t, "PATCH /v1/cloud/buckets/bkt_1/links/svc_1", 0); b["var_prefix"] != "" || b["permission"] != "read" {
		t.Fatalf("edit link body %v", b)
	}
	if code, _, _ := f.dcloud(t, "bucket", "edit-link", "uploads", "api"); code == 0 {
		t.Fatal("an edit with nothing to change must be refused")
	}
	f.on("GET /v1/cloud/buckets/bkt_1/activity", map[string]any{"events": []any{map[string]any{"at": "2026-12-20T10:00:00Z", "action": "bucket.link", "service_name": "api", "actor_name": "Asha"}}})
	if code, out, e = f.dcloud(t, "bucket", "activity", "uploads"); code != 0 || !strings.Contains(out, "Linked") || !strings.Contains(out, "Asha") {
		t.Fatalf("activity: %d %q %q", code, out, e)
	}

	// deleting asks first: refused without --yes when no one can answer
	f.on("DELETE /v1/cloud/buckets/bkt_1", map[string]any{"bkt": "bkt_1", "status": "emptying"})
	if code, _, _ := f.dcloud(t, "--json", "bucket", "delete", "uploads"); code == 0 {
		t.Fatal("delete without --yes must ask")
	}
	if code, _, e := f.dcloud(t, "--yes", "bucket", "delete", "uploads"); code != 0 {
		t.Fatalf("delete: %d %s", code, e)
	}
	if c := f.called("DELETE /v1/cloud/buckets/bkt_1"); len(c) != 1 || !strings.HasSuffix(c[0], "?confirm_name=uploads") { // the API reads it from the query
		t.Fatalf("delete calls %v", c)
	}

	// a login capped below admin is told how to delete instead of a bare refusal
	f.on("DELETE /v1/cloud/buckets/bkt_1", func(*http.Request) (int, any) {
		return 403, apiErr{"CLI_ROLE_CAP", "This sign-in can't do that."}
	})
	if code, _, e := f.dcloud(t, "--yes", "bucket", "delete", "uploads"); code == 0 || !strings.Contains(e, "dcloud login") {
		t.Fatalf("capped delete: %d %q", code, e)
	}

	if code, _, _ := f.dcloud(t, "bucket", "show", "nope"); code == 0 {
		t.Fatal("an unknown bucket must be refused")
	}
	if code, _, _ := f.dcloud(t, "bucket", "frobnicate", "uploads"); code == 0 {
		t.Fatal("an unknown subcommand must be refused")
	}
}
