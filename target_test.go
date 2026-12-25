package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bare runs the CLI without --project and --env: the folder's dcloud.yaml has to say.
func (p *person) bare(tty bool, stdin string, args ...string) (int, string, string) {
	var o, e bytes.Buffer
	code := runWith(args, &o, &e, strings.NewReader(stdin), func(k string) string { return p.env[k] }, tty)
	return code, o.String(), e.String()
}

func twoEnvs(t *testing.T) (*fakeAPI, *person) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/orgs/ws_1/projects", map[string]any{"projects": []any{map[string]any{"prj": "prj_1", "name": "Shop"}, map[string]any{"prj": "prj_2", "name": "Lab"},
		map[string]any{"prj": "prj_3", "name": "Gone", "deletion": map[string]any{"state": "deleting"}}}})
	f.on("GET /v1/cloud/projects/prj_1", map[string]any{"name": "Shop"})
	f.on("GET /v1/cloud/projects/prj_1/environments", map[string]any{"environments": []any{map[string]any{"env": "env_1", "name": "production"}, map[string]any{"env": "env_2", "name": "staging"}}})
	f.on("GET /v1/cloud/environments/env_2/services", map[string]any{"services": []any{map[string]any{"svc": "svc_9", "name": "web"}}})
	return f, newPerson(t, f)
}

func TestTargetIsTheFiles(t *testing.T) {
	f, p := twoEnvs(t)
	const staging, production = "GET /v1/cloud/environments/env_2/services", "GET /v1/cloud/environments/env_1/services"
	// a mistake elsewhere in the file is not status's business, and a folder below uses the same file
	dir := inFolder(t, "project: prj_1 # Shop\nenvironment: staging\nservices:\n  web: { replicaz: 2 }\n")
	sub := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if code, o, e := p.bare(true, "", "status"); code != 0 || !strings.Contains(o, "web") || !strings.Contains(e, "Shop / staging") {
		t.Fatalf("%d %s %s", code, o, e)
	}
	// flags win; another project's flag doesn't take the file's environment along
	if code, _, e := p.bare(true, "", "status", "--env", "production"); code != 0 || len(f.called(production)) != 1 {
		t.Fatalf("--env: %d %s", code, e)
	}
	if code, _, e := p.bare(true, "", "status", "--project", "prj_1"); code != 0 || len(f.called(production)) != 2 || len(f.called(staging)) != 1 {
		t.Fatalf("--project: %d %s", code, e)
	}
}

func TestTargetNotNamed(t *testing.T) {
	_, p := twoEnvs(t)
	for what, c := range map[string]struct {
		file, code string
		exit       int
	}{
		"no file":             {"", "NO_PROJECT", 2},
		"no project":          {"services: {}\n", "NO_PROJECT", 2},
		"a name, not an id":   {"project: Shop\n", "INVALID_CONFIG", 1},
		"which environment":   {"project: prj_1\n", "ENVIRONMENT_REQUIRED", 1},
		"unknown environment": {"project: prj_1\nenvironment: qa\n", "ENVIRONMENT_NOT_FOUND", 1},
		"a newer version":     {"version: 2\nproject: prj_1\nenvironment: production\n", "INVALID_CONFIG", 1},
		"not a version":       {"version: \"3.8\"\nproject: prj_1\nenvironment: production\n", "INVALID_CONFIG", 1},
		"not yaml":            {"project: [\n", "INVALID_CONFIG", 1},
	} {
		if c.file == "" {
			t.Chdir(t.TempDir())
		} else {
			inFolder(t, c.file)
		}
		if code, o, _ := p.bare(false, "", "--json", "status"); code != c.exit || jsonLines(t, o)[0]["code"] != c.code {
			t.Errorf("%s: %d %s", what, code, o)
		}
	}
	// a file without an environment serves any of them with --env
	inFolder(t, "project: prj_1\n")
	if code, _, e := p.bare(true, "", "status", "--env", "staging"); code != 0 {
		t.Errorf("--env: %d %s", code, e)
	}
	// -f says where it goes; the dcloud.yaml here doesn't answer for it
	inFolder(t, "project: prj_1\nenvironment: production\n")
	other := filepath.Join(t.TempDir(), "other.yaml")
	write(t, other, "services: {}\n")
	for _, cmd := range []string{"plan", "apply", "deploy"} {
		if code, o, _ := p.bare(false, "", "--json", cmd, "-f", other); code != 2 || jsonLines(t, o)[0]["code"] != "NO_PROJECT" {
			t.Errorf("%s -f: %d %s", cmd, code, o)
		}
	}
	for _, cmd := range []string{"link", "unlink"} {
		if code, _, e := p.bare(true, "", cmd); code != 1 || !strings.Contains(e, "dcloud init") {
			t.Errorf("%s: %d %s", cmd, code, e)
		}
	}
}

func TestInitNamesTheProject(t *testing.T) {
	f, p := twoEnvs(t)
	in := func(file string) string {
		if file == "" {
			dir := t.TempDir()
			t.Chdir(dir)
			return dir
		}
		return inFolder(t, file)
	}
	yaml := func(dir string) string { return read(t, filepath.Join(dir, "dcloud.yaml")) }

	// a person picks both, then the questions of before
	dir := in("")
	if code, _, e := p.bare(true, "1\n2\nweb\n3000\n", "init"); code != 0 || !strings.Contains(yaml(dir), "version: 1\nproject: prj_1 # Shop\nenvironment: staging\n\n# The services") || !strings.Contains(yaml(dir), "\n  web:\n") || strings.Contains(e, "dcloud login") {
		t.Fatalf("%d %s\n%s", code, e, yaml(dir))
	}
	if code, _, e := p.bare(true, "", "status"); code != 0 {
		t.Fatalf("status after init: %d %s", code, e)
	}
	// or makes a new project there: from the list, or straight away in a workspace without one
	f.on("POST /v1/cloud/projects", map[string]any{"prj": "prj_4", "env": "env_4", "status": "created"})
	f.on("GET /v1/cloud/projects/prj_4/environments", map[string]any{"environments": []any{map[string]any{"env": "env_4", "name": "development"}}})
	const list = "GET /v1/cloud/orgs/ws_1/projects"
	before := f.routes[list]
	for i, answers := range []string{"3\nNew shop\n2\nweb\n3000\n", "New shop\n2\nweb\n3000\n"} {
		if i == 1 {
			f.on(list, map[string]any{"projects": []any{}})
		}
		dir = in("")
		if code, _, e := p.bare(true, answers, "init"); code != 0 || !strings.HasPrefix(yaml(dir), "version: 1\nproject: prj_4 # New shop\nenvironment: development\n") {
			t.Fatalf("%d %s\n%s", code, e, yaml(dir))
		}
		if b := f.body(t, "POST /v1/cloud/projects", i); b["name"] != "New shop" || b["region"] != "us" || b["org"] != "ws_1" {
			t.Fatalf("create body %v", b)
		}
	}
	// a name nobody has is offered as a new project
	f.on(list, before)
	dir = in("")
	if code, _, e := p.bare(true, "y\n1\nweb\n3000\n", "init", "--project", "Fresh"); code != 0 || !strings.HasPrefix(yaml(dir), "version: 1\nproject: prj_4 # Fresh\n") || f.body(t, "POST /v1/cloud/projects", 2)["region"] != "india" {
		t.Fatalf("%d %s\n%s", code, e, yaml(dir))
	}
	if code, _, e := p.bare(true, "n\n", "init", "--project", "Other"); code == 0 {
		t.Fatalf("not created, yet %d %s", code, e)
	}
	f.on(list, map[string]any{"projects": []any{}})
	in("")
	if code, o, _ := p.bare(false, "", "--json", "init"); code != 1 || jsonLines(t, o)[0]["code"] != "NO_PROJECTS" || len(f.called("POST /v1/cloud/projects")) != 3 {
		t.Fatalf("an agent in an empty workspace: %d %s", code, o)
	}
	if code, _, _ := p.bare(true, "New shop\n", "init"); code == 0 || len(f.called("POST /v1/cloud/projects")) != 3 {
		t.Fatal("made a project without all the answers")
	}
	f.on(list, before)

	// an agent names them; without, it is told the choices and nothing is written
	dir = in("")
	if code, o, _ := p.bare(false, "", "--json", "init"); code != 1 || jsonLines(t, o)[0]["code"] != "PROJECT_REQUIRED" || !strings.Contains(o, "prj_2") || strings.Contains(o, "prj_3") {
		t.Fatalf("agent: %d %s", code, o)
	}
	if _, err := os.Stat(filepath.Join(dir, "dcloud.yaml")); err == nil {
		t.Fatal("written without a project")
	}
	if code, o, _ := p.bare(false, "", "--json", "init", "--project", "shop", "--env", "production"); code != 0 || jsonLines(t, o)[0]["project"] != "prj_1" || !strings.Contains(yaml(dir), "environment: production\n") {
		t.Fatalf("agent: %d %s", code, o)
	}

	// a file that names no project gets it, below its first comments, and keeps the rest and its own environment
	dir = in("# ours\n\nservices:\n  web: { replicas: 2 } # two\n")
	if code, _, e := p.bare(true, "", "init", "--project", "prj_1", "--env", "staging"); code != 0 || yaml(dir) != "# ours\n\nversion: 1\nproject: prj_1 # Shop\nenvironment: staging\nservices:\n  web: { replicas: 2 } # two\n" {
		t.Fatalf("%d %s\n%s", code, e, yaml(dir))
	}
	dir = in("environment: staging\nservices: {}\n")
	if code, _, _ := p.bare(true, "", "init", "--project", "prj_1", "--env", "production"); code != 1 || strings.Contains(yaml(dir), "project") {
		t.Fatalf("another environment: %d %s", code, yaml(dir))
	}
	if code, _, e := p.bare(true, "", "init", "--project", "prj_1"); code != 0 || yaml(dir) != "version: 1\nproject: prj_1 # Shop\nenvironment: staging\nservices: {}\n" {
		t.Fatalf("%d %s\n%s", code, e, yaml(dir))
	}
	// what dcloud link saved is carried over without a question
	dir = in("services: {}\n")
	if err := os.Mkdir(".dcloud", 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, ".dcloud", "config.json"), `{"org":"ws_1","project":"prj_1","project_name":"Shop","environment":"env_2","environment_name":"staging"}`)
	if code, _, e := p.bare(false, "", "init"); code != 0 || !strings.HasPrefix(yaml(dir), "version: 1\nproject: prj_1 # Shop\nenvironment: staging\n") {
		t.Fatalf("%d %s\n%s", code, e, yaml(dir))
	}
	// a file in another style is left as it is, with the lines to add
	dir = in("{ services: {} }\n")
	if code, _, e := p.bare(true, "", "init", "--project", "prj_1", "--env", "staging"); code != 1 || yaml(dir) != "{ services: {} }\n" || !strings.Contains(e, "project: prj_1") {
		t.Fatalf("%d %s\n%s", code, e, yaml(dir))
	}
}
