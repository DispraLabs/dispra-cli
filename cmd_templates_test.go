package main

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestTemplatesSearch(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/marketplace/templates", map[string]any{"templates": []any{
		map[string]any{"slug": "uptime-kit", "title": "Uptime kit", "summary": "Status page and checker", "tags": []any{"monitoring"}, "imports": 12},
	}, "next_cursor": "c2"})

	code, out, e := f.dcloud(t, "templates", "status", "page", "--tag", "monitoring")
	if code != 0 || !strings.Contains(out, "uptime-kit") || !strings.Contains(out, "Status page and checker") || !strings.Contains(e, "--cursor c2") {
		t.Fatalf("exit %d out %q err %q", code, out, e)
	}
	c := f.called("GET /v1/cloud/marketplace/templates")[0]
	if !strings.Contains(c, "q=status+page") || !strings.Contains(c, "tag=monitoring") {
		t.Errorf("call %s", c)
	}
	// no project or environment needed: the environments route is never called
	if len(f.called("GET /v1/cloud/projects/")) != 0 {
		t.Errorf("templates resolved a target: %v", f.calls)
	}

	code, out, _ = f.dcloud(t, "--json", "templates")
	if code != 0 || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"slug":"uptime-kit"`) || !strings.Contains(out, `"next_cursor":"c2"`) {
		t.Errorf("json: exit %d %q", code, out)
	}
}

func TestTemplateListingAndDocs(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/marketplace/templates/uptime-kit", map[string]any{"slug": "uptime-kit", "title": "Uptime kit", "summary": "Status page",
		"version": 3, "imports": 12, "creator": map[string]any{"name": "Ada"}, "description_md": "# Uptime kit\nWatches your sites.",
		"docs": []any{map[string]any{"path": "README.md", "title": "Read me"}},
		"creates": map[string]any{"services": []any{map[string]any{"name": "web", "group": "Uptime", "image": "x", "ports": []any{8080}}},
			"volumes": []any{map[string]any{"name": "data", "size": 1 << 30}}, "groups": []any{"Uptime"},
			"variables_to_set": []any{map[string]any{"owner": "web", "name": "SMTP_PASSWORD"}}}})
	f.on("GET /v1/cloud/marketplace/templates/uptime-kit/docs", map[string]any{"docs": []any{map[string]any{"path": "guides/setup.md", "title": "Setup"}}})
	f.on("GET /v1/cloud/marketplace/templates/uptime-kit/docs/guides/setup.md", map[string]any{"path": "guides/setup.md", "title": "Setup", "content_md": "# Setup\nSet SMTP_PASSWORD."})

	code, out, e := f.dcloud(t, "template", "uptime-kit")
	for _, want := range []string{"Uptime kit\n", "uptime-kit", "web (resource group Uptime; port 8080)", "data (1 GiB, created empty)", "web.SMTP_PASSWORD", "Watches your sites."} {
		if !strings.Contains(out, want) {
			t.Errorf("listing lacks %q: %q", want, out)
		}
	}
	if strings.Contains(out, "Ada") {
		t.Errorf("the listing names its publisher: %q", out)
	}
	if code != 0 || !strings.Contains(e, "dcloud import uptime-kit") {
		t.Fatalf("exit %d err %q", code, e)
	}

	if code, out, _ := f.dcloud(t, "template", "uptime-kit", "--docs"); code != 0 || !strings.Contains(out, "guides/setup.md") {
		t.Errorf("docs list: exit %d %q", code, out)
	}
	for _, args := range [][]string{{"template", "uptime-kit", "--docs", "guides/setup.md"}, {"template", "--docs=guides/setup.md", "uptime-kit"}} {
		if code, out, _ := f.dcloud(t, args...); code != 0 || out != "# Setup\nSet SMTP_PASSWORD.\n" {
			t.Errorf("%v: exit %d %q", args, code, out)
		}
	}
	if code, out, _ := f.dcloud(t, "--json", "template", "uptime-kit"); code != 0 || !strings.Contains(out, `"variables_to_set"`) {
		t.Errorf("json listing: exit %d %q", code, out)
	}
	if code, _, _ := f.dcloud(t, "template"); code != 1 {
		t.Errorf("no slug: exit %d", code)
	}
	if code, _, _ := f.dcloud(t, "template", "nope"); code != 1 {
		t.Errorf("unknown slug: exit %d", code)
	}
}

func importPlanFixture() map[string]any {
	return map[string]any{"template": map[string]any{"slug": "uptime-kit", "tpl": "tpl_1", "version": 3, "title": "Uptime kit"},
		"services":         []any{map[string]any{"from": "api", "name": "api-2", "renamed": true}, map[string]any{"from": "web", "name": "web", "renamed": false}},
		"volumes":          []any{map[string]any{"from": "data", "name": "data", "renamed": false}},
		"groups":           []any{map[string]any{"name": "Uptime", "merged": true}},
		"shared_variables": []any{map[string]any{"name": "REGION", "kept_existing": true}},
		"needs_values":     []any{map[string]any{"key": "web/SMTP_PASSWORD", "owner": "web", "name": "SMTP_PASSWORD"}},
		"warnings":         []any{map[string]any{"code": "region", "message": "web runs in your project's region"}},
		"refusals":         []any{}}
}

func TestImportAsksThenImports(t *testing.T) {
	f := newFakeAPI(t)
	f.on("POST /v1/cloud/environments/env_1/template-imports/preview", importPlanFixture())
	var idem []string
	f.on("POST /v1/cloud/environments/env_1/template-imports", func(r *http.Request) (int, any) {
		idem = append(idem, r.Header.Get("Idempotency-Key"))
		res := importPlanFixture()
		res["import"] = "imp_1"
		res["created"] = map[string]any{"services": []any{map[string]any{"name": "api-2", "svc": "svc_8"}, map[string]any{"name": "web", "svc": "svc_9"}}}
		res["deployments"] = []any{map[string]any{"svc": "svc_8", "dep": "dep_8"}, map[string]any{"svc": "svc_9", "dep": "dep_9"}}
		return 200, res
	})
	f.on("GET /v1/cloud/services/svc_8/deployments/dep_8", map[string]any{"dep": "dep_8", "state": "live"})
	f.on("GET /v1/cloud/services/svc_9/deployments/dep_9", map[string]any{"dep": "dep_9", "state": "live"})
	const run = "POST /v1/cloud/environments/env_1/template-imports"

	// --json without --yes: one refusal carrying the plan, exit 2, nothing imported
	code, out, _ := f.dcloud(t, "--json", "import", "uptime-kit")
	if code != 2 || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"CONFIRMATION_REQUIRED"`) || !strings.Contains(out, `"api-2"`) || len(f.called(run+"?")) != 0 {
		t.Fatalf("without --yes: exit %d %q", code, out)
	}
	var ref map[string]any
	_ = json.Unmarshal([]byte(out), &ref)
	if plan, _ := ref["plan"].(map[string]any); plan["needs_values"] == nil {
		t.Errorf("refusal plan %v", ref)
	}
	if b := f.body(t, run+"/preview", 0); b["template"] != "uptime-kit" || b["draft"] != nil {
		t.Errorf("preview body %v", b)
	}

	// agent mode without --json: the plan for people, then the same refusal
	code, out, e := f.dcloud(t, "import", "uptime-kit")
	if code != 2 || !strings.Contains(out, "+ service api-2 (renamed from api") || !strings.Contains(out, "~ resource group Uptime (merged") ||
		!strings.Contains(out, "= shared variable REGION (kept") || !strings.Contains(out, "web.SMTP_PASSWORD") || !strings.Contains(e, "--yes") {
		t.Fatalf("agent mode: exit %d out %q err %q", code, out, e)
	}

	code, out, e = f.dcloud(t, "--json", "--yes", "import", "uptime-kit", "--wait")
	if code != 0 || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"status":"ok"`) || !strings.Contains(out, `"imp_1"`) || !strings.Contains(out, `"state":"live"`) {
		t.Fatalf("import: exit %d out %q err %q", code, out, e)
	}
	if len(idem) != 1 || !strings.HasPrefix(idem[0], "dcl_") {
		t.Errorf("Idempotency-Key %v", idem)
	}
	if len(f.called("GET /v1/cloud/services/svc_9/deployments/dep_9")) == 0 {
		t.Errorf("deployment not followed: %v", f.calls)
	}

	// a deployment that fails: exit 1, the failed state in the answer
	f.on("GET /v1/cloud/services/svc_9/deployments/dep_9", map[string]any{"dep": "dep_9", "state": "failed", "error_code": "BUILD_FAILED"})
	code, out, _ = f.dcloud(t, "--json", "--yes", "import", "uptime-kit", "--wait")
	if code != 1 || !strings.Contains(out, `"status":"failed"`) || !strings.Contains(out, `"BUILD_FAILED"`) {
		t.Errorf("failed deploy: exit %d %q", code, out)
	}
}

// importFake answers an import as cloud-core does: a service whose value is missing is created and not deployed.
func importFake(f *fakeAPI) {
	f.on("POST /v1/cloud/environments/env_1/template-imports/preview", importPlanFixture())
	f.on("POST /v1/cloud/environments/env_1/template-imports", func(*http.Request) (int, any) {
		f.mu.Lock()
		all := f.bodies["POST /v1/cloud/environments/env_1/template-imports"]
		f.mu.Unlock()
		in, _ := all[len(all)-1].(map[string]any)
		values, _ := in["values"].(map[string]any)
		res := importPlanFixture()
		res["import"] = "imp_1"
		res["created"] = map[string]any{"services": []any{map[string]any{"name": "api-2", "svc": "svc_8"}, map[string]any{"name": "web", "svc": "svc_9"}}}
		deps := []any{map[string]any{"svc": "svc_8", "dep": "dep_8"}}
		if values["web/SMTP_PASSWORD"] != nil {
			deps, res["needs_values"] = append(deps, map[string]any{"svc": "svc_9", "dep": "dep_9"}), []any{}
		}
		res["deployments"] = deps
		return 200, res
	})
}

func TestImportValues(t *testing.T) {
	const run = "POST /v1/cloud/environments/env_1/template-imports"
	sent := func(f *fakeAPI) any {
		t.Helper()
		b := f.body(t, run, 0)
		return b["values"]
	}
	want := map[string]any{"web/SMTP_PASSWORD": "a=b c"}

	f := newFakeAPI(t)
	importFake(f)
	code, out, e := f.dcloud(t, "--json", "--yes", "import", "uptime-kit", "--set", "web.SMTP_PASSWORD=a=b c")
	if code != 0 || !reflect.DeepEqual(sent(f), want) || strings.Contains(out+e, "a=b c") {
		t.Fatalf("--set: exit %d values %v out %q err %q", code, sent(f), out, e)
	}

	// a name the template doesn't ask for: nothing is imported
	f = newFakeAPI(t)
	importFake(f)
	code, _, e = f.dcloud(t, "--yes", "import", "uptime-kit", "--set", "web.OTHER=x")
	if code != 1 || !strings.Contains(e, "web.OTHER") || !strings.Contains(e, "web.SMTP_PASSWORD") || len(f.called(run+"?")) != 0 {
		t.Fatalf("unknown --set: exit %d err %q", code, e)
	}

	// a person is asked for it before the import
	p := newPerson(t, newFakeAPI(t))
	importFake(p.f)
	code, out, e = p.dcloud(true, "a=b c\ny\n", "import", "uptime-kit")
	if code != 0 || !strings.Contains(e, "Value of web.SMTP_PASSWORD") || !reflect.DeepEqual(sent(p.f), want) || strings.Contains(out+e, "vars set") {
		t.Fatalf("asked: exit %d values %v out %q err %q", code, sent(p.f), out, e)
	}

	// Enter leaves it for later: the service is created, not deployed, and the next steps say how to
	p = newPerson(t, newFakeAPI(t))
	importFake(p.f)
	code, out, e = p.dcloud(true, "\ny\n", "import", "uptime-kit")
	if code != 0 || sent(p.f) != nil || !strings.Contains(e, "wait for a value (web.SMTP_PASSWORD)") || !strings.Contains(e, "dcloud vars set SMTP_PASSWORD=... --service web") ||
		!strings.Contains(e, "dcloud deploy web") || strings.Contains(e, "dcloud deploy api-2") {
		t.Fatalf("left for later: exit %d out %q err %q", code, out, e)
	}
}

// --subnet names one of the plan's subnets, by name, vpc/name or id; one it doesn't have changes nothing.
func TestImportSubnet(t *testing.T) {
	const run = "POST /v1/cloud/environments/env_1/template-imports"
	fake := func() *fakeAPI {
		f := newFakeAPI(t)
		importFake(f)
		plan := importPlanFixture()
		plan["subnets"] = []any{map[string]any{"sbn": "sbn_1", "name": "apps", "vpc": "vpc_1", "vpc_name": "main"}, map[string]any{"sbn": "sbn_2", "name": "apps", "vpc": "vpc_2", "vpc_name": "other"},
			map[string]any{"sbn": "sbn_3", "name": "data", "vpc": "vpc_1", "vpc_name": "main"}}
		f.on(run+"/preview", plan)
		return f
	}
	for name, want := range map[string]string{"data": "sbn_3", "main/apps": "sbn_1", "sbn_2": "sbn_2"} {
		f := fake()
		if code, _, e := f.dcloud(t, "--yes", "import", "uptime-kit", "--subnet", name); code != 0 || f.body(t, run, 0)["subnet"] != want {
			t.Fatalf("--subnet %s: exit %d %q body %v", name, code, e, f.body(t, run, 0))
		}
	}
	for name, says := range map[string]string{"apps": "main/apps", "nope": "no subnet nope"} {
		f := fake()
		if code, _, e := f.dcloud(t, "--yes", "import", "uptime-kit", "--subnet", name); code != 1 || !strings.Contains(e, says) || len(f.called(run+"?")) != 0 {
			t.Fatalf("--subnet %s: exit %d %q", name, code, e)
		}
	}
}

// --address names a public address of the plan: the subdomain goes to a second preview (which says whether it is free) and the import.
func TestImportAddresses(t *testing.T) {
	const run = "POST /v1/cloud/environments/env_1/template-imports"
	fake := func() *fakeAPI {
		f := newFakeAPI(t)
		importFake(f)
		plan := importPlanFixture()
		addr := func(key, service, typ, label string, port int) map[string]any {
			return map[string]any{"key": key, "service": service, "type": typ, "label": label, "port": port, "name": "x-1", "address": "x-1.global.dispracloud.app", "public_port": nil, "problem": nil}
		}
		plan["addresses"] = []any{addr("api/public", "api-2", "public_http", "public", 3000), addr("web/public", "web", "public_http", "public", 8080), addr("web/game", "web", "public_udp", "game", 27015), addr("web/private", "web", "private", "private", 8080)}
		f.on(run+"/preview", plan)
		return f
	}
	for of, key := range map[string]string{"api-2": "api/public", "api": "api/public", "web.game": "web/game", "api-2.public": "api/public"} {
		f := fake()
		code, out, e := f.dcloud(t, "--yes", "import", "uptime-kit", "--address", of+"=my-app")
		want := map[string]any{key: "my-app"}
		if code != 0 || !reflect.DeepEqual(f.body(t, run+"/preview", 1)["addresses"], want) || !reflect.DeepEqual(f.body(t, run, 0)["addresses"], want) {
			t.Fatalf("--address %s: exit %d %q %q", of, code, out, e)
		}
		if !strings.Contains(out, "+ address web.public: a new one to port 8080") {
			t.Fatalf("the plan's addresses: %q", out)
		}
	}
	for of, says := range map[string]string{"web": "more than one address", "nope": "no public address nope", "web.private": "no public address"} {
		f := fake()
		if code, _, e := f.dcloud(t, "--yes", "import", "uptime-kit", "--address", of+"=my-app"); code != 1 || !strings.Contains(e, says) || len(f.called(run+"?")) != 0 {
			t.Fatalf("--address %s: exit %d %q", of, code, e)
		}
	}
}

func TestImportRefusedPlan(t *testing.T) {
	f := newFakeAPI(t)
	plan := importPlanFixture()
	plan["refusals"] = []any{map[string]any{"code": "unpublished", "message": "this template was unpublished: it can no longer be imported"}}
	f.on("POST /v1/cloud/environments/env_1/template-imports/preview", plan)
	code, out, _ := f.dcloud(t, "--json", "--yes", "import", "uptime-kit")
	if code != 1 || !strings.Contains(out, `"IMPORT_REFUSED"`) || !strings.Contains(out, "can no longer be imported") || !strings.Contains(out, `"plan"`) {
		t.Fatalf("exit %d %q", code, out)
	}
	if len(f.called("POST /v1/cloud/environments/env_1/template-imports?")) != 0 {
		t.Errorf("imported despite a refusal: %v", f.calls)
	}
	// an unknown template is the server's 404, as a refusal
	f.on("POST /v1/cloud/environments/env_1/template-imports/preview", func(*http.Request) (int, any) { return 404, nil })
	if code, out, _ := f.dcloud(t, "--json", "import", "nope"); code != 1 || !strings.Contains(out, `"refused"`) {
		t.Errorf("unknown: exit %d %q", code, out)
	}
}

func TestImportsList(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/environments/env_1/template-imports", map[string]any{"imports": []any{map[string]any{"import": "imp_1",
		"template": map[string]any{"tpl": "tpl_1", "slug": "uptime-kit", "title": "Uptime kit"}, "version": 3, "created_by": "usr_1",
		"created_at": "2026-12-06T10:00:00Z", "services": []any{map[string]any{"name": "api-2", "svc": "svc_8"}}}}})
	code, out, _ := f.dcloud(t, "imports")
	if code != 0 || !strings.Contains(out, "uptime-kit") || !strings.Contains(out, "api-2") || !strings.Contains(out, "imp_1") {
		t.Fatalf("exit %d %q", code, out)
	}
	if code, out, _ := f.dcloud(t, "--json", "imports"); code != 0 || !strings.Contains(out, `"environment":"env_1"`) {
		t.Errorf("json: exit %d %q", code, out)
	}
}
