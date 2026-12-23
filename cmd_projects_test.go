package main

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestServiceDeleteAndRestore(t *testing.T) {
	f := newFakeAPI(t)
	p := newPerson(t, f)
	t.Chdir(t.TempDir())
	const del = "DELETE /v1/cloud/services/svc_1"
	f.on(del, map[string]any{"status": "deleting", "purge_at": "2026-12-30T10:00:00Z"})

	// it asks, and anything but yes changes nothing; an agent is told to ask the person
	if code, _, _ := p.dcloud(true, "\n", "delete", "api"); code == 0 || len(f.called(del)) != 0 {
		t.Fatalf("Enter must not delete: %d %v", code, f.called(del))
	}
	if code, o, _ := p.dcloud(false, "", "--json", "delete", "api"); code != 2 || !strings.Contains(o, "CONFIRMATION_REQUIRED") || !strings.Contains(o, "production") || len(f.called(del)) != 0 {
		t.Fatalf("agent: %d %s", code, o)
	}
	// never "the only service" by default, and never another name
	for _, args := range [][]string{{"--yes", "delete"}, {"--yes", "delete", "ap"}, {"--yes", "service", "delete"}, {"--yes", "service", "drop", "api"}} {
		if code, _, _ := p.dcloud(true, "", args...); code == 0 || len(f.called(del)) != 0 {
			t.Fatalf("%v: %d", args, code)
		}
	}
	code, _, e := p.dcloud(true, "y\n", "delete", "api")
	if code != 0 || !strings.Contains(e, "dcloud service restore svc_1") || strings.Contains(e, "dcloud.yaml") {
		t.Fatalf("delete: %d %s", code, e)
	}
	if b := f.body(t, del, 0); b["confirm"] != true {
		t.Fatalf("body %v", b)
	}
	// a dcloud.yaml here would bring it back
	if err := os.WriteFile("dcloud.yaml", []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, e := p.dcloud(true, "", "--yes", "service", "delete", "api"); code != 0 || !strings.Contains(e, "creates it again") {
		t.Fatalf("service delete: %d %s", code, e)
	}

	f.on("POST /v1/cloud/services/svc_1/undelete", map[string]any{"status": "restored"})
	if code, _, _ := p.dcloud(true, "", "service", "restore", "api"); code == 0 {
		t.Fatal("a restore needs the id")
	}
	if code, _, e := p.dcloud(true, "", "service", "restore", "svc_1"); code != 0 || !strings.Contains(e, "Restored") {
		t.Fatalf("restore: %d %s", code, e)
	}
}

func TestProjects(t *testing.T) {
	f := newFakeAPI(t)
	p := newPerson(t, f)
	t.Chdir(t.TempDir())
	const list, one = "GET /v1/cloud/orgs/ws_1/projects", "/v1/cloud/projects/prj_2"
	f.on(list, map[string]any{"projects": []any{map[string]any{"prj": "prj_1", "name": "Shop", "service_count": 2, "status": "ok"},
		map[string]any{"prj": "prj_2", "name": "Lab"}, map[string]any{"prj": "prj_3", "name": "Twin"}, map[string]any{"prj": "prj_4", "name": "twin"}}})
	if code, o, _ := p.dcloud(true, "", "projects"); code != 0 || !strings.Contains(o, "Shop") || !strings.Contains(o, "prj_2") {
		t.Fatalf("projects: %d %s", code, o)
	}

	f.on("POST /v1/cloud/projects", map[string]any{"prj": "prj_2", "env": "env_2", "status": "created"})
	if code, _, e := p.dcloud(true, "", "project", "create", "Lab", "--region", "us"); code != 0 || !strings.Contains(e, "dcloud init --project prj_2") {
		t.Fatalf("create: %d %s", code, e)
	}
	if b := f.body(t, "POST /v1/cloud/projects", 0); b["org"] != "ws_1" || b["name"] != "Lab" || b["region"] != "us" {
		t.Fatalf("create body %v", b)
	}

	f.on("PATCH "+one, map[string]any{"status": "updated"})
	if code, _, _ := p.dcloud(true, "", "project", "update", "Lab"); code == 0 {
		t.Fatal("an update without a change")
	}
	if code, _, e := p.dcloud(true, "", "project", "update", "lab", "--name", "Lab 2", "--description", ""); code != 0 {
		t.Fatalf("update: %d %s", code, e)
	}
	if b := f.body(t, "PATCH "+one, 0); b["name"] != "Lab 2" || b["description"] != "" {
		t.Fatalf("update body %v", b)
	}

	// deleting: says what goes, wants the name typed, never guesses between two projects of one name
	f.on("GET "+one+"/delete-preview", map[string]any{"services": []any{map[string]any{"name": "web"}}, "volumes": []any{map[string]any{"name": "data"}}})
	f.on("DELETE "+one, map[string]any{"prj": "prj_2", "status": "deleting"})
	for _, answer := range []string{"\n", "y\n", "Shop\n"} {
		if code, _, _ := p.dcloud(true, answer, "project", "delete", "Lab"); code == 0 || len(f.called("DELETE ")) != 0 {
			t.Fatalf("answer %q deleted it", answer)
		}
	}
	if code, o, _ := p.dcloud(false, "", "--json", "project", "delete", "Lab"); code != 2 || !strings.Contains(o, "web") || !strings.Contains(o, "data") || len(f.called("DELETE ")) != 0 {
		t.Fatalf("agent: %d %s", code, o)
	}
	if code, _, e := p.dcloud(true, "", "--yes", "project", "delete", "Twin"); code == 0 || !strings.Contains(e, "prj_3") || len(f.called("DELETE ")) != 0 {
		t.Fatalf("ambiguous: %d %s", code, e)
	}
	inFolder(t, "project: prj_2\n")
	if code, _, e := p.dcloud(true, "Lab\n", "project", "delete", "Lab"); code != 0 || !strings.Contains(e, "still names it") {
		t.Fatalf("delete: %d %s", code, e)
	}
	if b := f.body(t, "DELETE "+one, 0); b["confirm"] != true {
		t.Fatalf("body %v", b)
	}

	// a refusal of the preview deletes nothing
	f.on("GET "+one+"/delete-preview", func(*http.Request) (int, any) { return 403, apiErr{"FORBIDDEN", "Only some environments."} })
	if code, _, _ := p.dcloud(true, "", "--yes", "project", "delete", "prj_2"); code == 0 || len(f.called("DELETE ")) != 1 {
		t.Fatalf("refused preview: %d", code)
	}
}

// A key of the whole workspace works with projects as a sign-in does; one limited to a project sees that one and creates none.
func TestProjectsWithAKey(t *testing.T) {
	f := newFakeAPI(t)
	me := map[string]any{"tok": "tok_1", "org": "w9", "prj": "", "env": ""}
	f.on("GET /v1/cloud/me", func(*http.Request) (int, any) { return 200, me })
	f.on("GET /v1/cloud/orgs/w9/projects", map[string]any{"projects": []any{map[string]any{"prj": "prj_1", "name": "Shop"}, map[string]any{"prj": "prj_2", "name": "Lab"}}})
	f.on("GET /v1/cloud/projects/prj_1", map[string]any{"prj": "prj_1", "name": "Shop"})
	f.on("GET /v1/cloud/projects/prj_2", map[string]any{"prj": "prj_2", "name": "Lab"})
	f.on("POST /v1/cloud/projects", map[string]any{"prj": "prj_7", "status": "created"})

	if code, o, e := f.dcloud(t, "projects"); code != 0 || !strings.Contains(o, "Lab") || !strings.Contains(o, "Shop") {
		t.Fatalf("projects: %d %s %s", code, o, e)
	}
	if code, o, e := f.dcloud(t, "project", "create", "X"); code != 0 || !strings.Contains(o+e, "prj_7") {
		t.Fatalf("create: %d %s %s", code, o, e)
	}
	if b := f.body(t, "POST /v1/cloud/projects", 0); b["org"] != "w9" || b["name"] != "X" {
		t.Fatalf("body %v", b)
	}
	if code, _, e := f.dcloud(t, "project", "show", "lab"); code != 0 {
		t.Fatalf("show by name: %d %s", code, e)
	}
	if code, o, e := f.dcloud(t, "--json", "open"); code != 0 || !strings.Contains(o, "/w/w9/prj_1/") {
		t.Fatalf("open: %d %s %s", code, o, e)
	}

	me["prj"] = "prj_1"
	if code, o, e := f.dcloud(t, "projects"); code != 0 || strings.Contains(o, "Lab") || !strings.Contains(o, "Shop") {
		t.Fatalf("one project: %d %s %s", code, o, e)
	}
	if code, o, _ := f.dcloud(t, "--json", "project", "create", "Y"); code == 0 || !strings.Contains(strings.ToLower(o), "key_limited_to_project") || len(f.called("POST /v1/cloud/projects")) != 1 {
		t.Fatalf("create with one project's key: %d %s", code, o)
	}
}
