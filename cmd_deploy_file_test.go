package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const applyPath = "/v1/cloud/environments/env_1/config/apply"

func write(t *testing.T, file, text string) string {
	t.Helper()
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

// inFolder makes a folder with this dcloud.yaml the current one.
func inFolder(t *testing.T, text string) string {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "dcloud.yaml"), text)
	t.Chdir(dir)
	return dir
}

func change(action, kind, target string) map[string]any {
	return map[string]any{"action": action, "kind": kind, "target": target}
}

func plans(changes ...any) map[string]any {
	return map[string]any{"plan_hash": "pln_1", "changes": append([]any{}, changes...), "unmanaged": []any{"service old"}, "warnings": []any{}, "missing_repos": []any{}}
}

// deployAPI is an environment with api (svc_1) and web (svc_2), built from GitHub; web appears once the file is applied when webNew.
func deployAPI(t *testing.T, webNew bool, plan map[string]any, deployments ...any) *fakeAPI {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/environments/env_1/services", func(*http.Request) (int, any) {
		l := []any{map[string]any{"svc": "svc_1", "name": "api", "dep": "dep_0"}}
		f.mu.Lock()
		defer f.mu.Unlock()
		if !webNew || len(f.bodies["POST "+applyPath]) > 0 {
			l = append(l, map[string]any{"svc": "svc_2", "name": "web", "dep": map[bool]string{false: "dep_0"}[webNew]})
		}
		return 200, map[string]any{"services": l}
	})
	f.on("POST "+planPath, plan)
	f.on("POST "+applyPath, map[string]any{"plan_hash": "pln_1", "applied": plan["changes"], "deployments": append([]any{}, deployments...), "unmanaged": []any{}, "warnings": []any{}})
	for svc, dep := range map[string]string{"svc_1": "dep_1", "svc_2": "dep_2"} {
		f.on("GET /v1/cloud/services/"+svc+"/settings", map[string]any{"source_kind": "repo"})
		f.on("POST /v1/cloud/services/"+svc+"/deployments", map[string]any{"dep": dep})
		f.on("GET /v1/cloud/services/"+svc+"/deployments/"+dep, map[string]any{"dep": dep, "state": "live"})
	}
	return f
}

const twoServices = `variables: { A: "1" }
services:
  api:
    source: { repo: acme/api, branch: main }
    volumes: { data: /data }
    group: back
  web:
    source: { repo: acme/web, branch: main }
groups: [back, front]
volumes:
  data: { size: 1Gi }
  other: { size: 1Gi }
`

func (f *fakeAPI) deploys(svc string) int {
	return len(f.called("POST /v1/cloud/services/" + svc + "/deployments"))
}

// The first deploy: the file's service is created after one question, and what apply deployed isn't deployed again.
func TestDeployAppliesTheFileFirst(t *testing.T) {
	inFolder(t, twoServices)
	f := deployAPI(t, true, plans(change("create", "service", "web")), map[string]any{"service": "web", "svc": "svc_2", "dep": "dep_2"})
	p := newPerson(t, f)
	code, o, e := p.dcloud(true, "\n", "deploy", "--wait") // Enter is yes
	if code != 0 || !strings.Contains(o, "+ create service web") || !strings.Contains(e, "web is live (dep_2") || !strings.Contains(e, "left as is: service old") {
		t.Fatalf("exit %d\n%s\n%s", code, o, e)
	}
	if b := f.body(t, "POST "+applyPath, 0); b["plan_hash"] != "pln_1" || b["prune"] != false || b["deploy"] != true {
		t.Errorf("apply %v", b)
	}
	if f.deploys("svc_1") != 1 || f.deploys("svc_2") != 0 {
		t.Errorf("api deployed %d times, web %d more", f.deploys("svc_1"), f.deploys("svc_2"))
	}
}

func TestDeployAskedAndRefused(t *testing.T) {
	inFolder(t, twoServices)
	f := deployAPI(t, true, plans(change("create", "service", "web")))
	p := newPerson(t, f)
	for _, answer := range []string{"n\n", ""} { // no, and nobody there
		if code, _, e := p.dcloud(true, answer, "deploy"); code != 1 || !strings.Contains(e, "Nothing changed") {
			t.Errorf("%q: %d %s", answer, code, e)
		}
	}
	code, o, _ := p.dcloud(false, "", "--json", "deploy")
	if l := jsonLines(t, o); code != 2 || len(l) != 1 || l[0]["code"] != "CONFIRMATION_REQUIRED" || l[0]["plan"].(map[string]any)["plan_hash"] != "pln_1" {
		t.Errorf("--json: %d %s", code, o)
	}
	if code, o, e := p.dcloud(false, "", "deploy"); code != 2 || !strings.Contains(o, "create service web") || !strings.Contains(e, "--yes") {
		t.Errorf("agent: %d %s %s", code, o, e)
	}
	if len(f.called("POST "+applyPath)) != 0 || f.deploys("svc_1")+f.deploys("svc_2") != 0 {
		t.Fatal("something changed without a yes")
	}
	code, o, _ = p.dcloud(false, "", "--json", "--yes", "deploy")
	if l := jsonLines(t, o); code != 0 || len(l) != 1 || l[0]["status"] != "ok" || len(l[0]["applied"].([]any)) != 1 || len(l[0]["deployments"].([]any)) != 2 {
		t.Errorf("--yes: %d %s", code, o)
	}
}

// A file that matches the environment asks nothing: every service of it builds.
func TestDeployWithNothingToApply(t *testing.T) {
	inFolder(t, twoServices)
	f := deployAPI(t, false, plans())
	p := newPerson(t, f)
	if code, _, e := p.dcloud(true, "", "deploy"); code != 0 || f.deploys("svc_1") != 1 || f.deploys("svc_2") != 1 || len(f.called("POST "+applyPath)) != 0 {
		t.Fatalf("%d %s", code, e)
	}
}

// One service: only its part of the file is planned, and the answer keeps the fields it has without a file.
func TestDeployOneServiceOfTheFile(t *testing.T) {
	inFolder(t, twoServices)
	for _, name := range []string{"api", "API", "svc_1"} {
		f := deployAPI(t, false, plans())
		code, o, _ := f.dcloud(t, "--json", "deploy", name, "--wait")
		if l := jsonLines(t, o); code != 0 || l[0]["dep"] != "dep_1" || l[0]["service"] != "api" || l[0]["state"] != "live" || l[0]["status"] != "ok" || f.deploys("svc_2") != 0 {
			t.Fatalf("%s: %d %s", name, code, o)
		}
		cfg := f.body(t, "POST "+planPath, 0)["config"].(map[string]any)
		svcs, vols, groups := cfg["services"].(map[string]any), cfg["volumes"].(map[string]any), cfg["groups"].([]any)
		if len(svcs) != 1 || svcs["api"] == nil || len(vols) != 1 || vols["data"] == nil || len(groups) != 1 || groups[0] != "back" || cfg["variables"] != nil {
			t.Errorf("%s: planned %v", name, cfg)
		}
	}
	// a deployment that fails is exit 1
	f := deployAPI(t, false, plans())
	f.on("GET /v1/cloud/services/svc_1/deployments/dep_1", map[string]any{"dep": "dep_1", "state": "failed", "error_code": "BUILD_FAILED"})
	code, o, _ := f.dcloud(t, "--json", "deploy", "--wait")
	if l := jsonLines(t, o); code != 1 || l[0]["status"] != "failed" || l[0]["deployments"].([]any)[0].(map[string]any)["error_code"] != "BUILD_FAILED" {
		t.Errorf("failed: %d %s", code, o)
	}
}

// Where the file has no say, deploy builds as it does without one.
func TestDeployWithoutTheFile(t *testing.T) {
	for what, c := range map[string]struct {
		file string
		args []string
		plan any
		want int // plans asked for
	}{
		"--no-apply":            {twoServices, []string{"deploy", "api", "--no-apply"}, plans(change("set", "variable", "A")), 0},
		"another environment's": {"environment: staging\n" + twoServices, []string{"deploy", "api"}, plans(change("set", "variable", "A")), 0},
		"not in the file":       {"services:\n  web:\n    replicas: 1\n", []string{"deploy", "api"}, plans(change("set", "variable", "A")), 0},
		"a deploy key": {twoServices, []string{"deploy", "api"}, func(*http.Request) (int, any) {
			return 403, apiErr{"KEY_ACCESS_DENIED", "This key's access (deploy) doesn't allow that."}
		}, 1},
	} {
		inFolder(t, c.file)
		f := deployAPI(t, false, plans())
		f.on("POST "+planPath, c.plan)
		code, o, _ := f.dcloud(t, append([]string{"--json"}, c.args...)...)
		if l := jsonLines(t, o); code != 0 || l[0]["dep"] != "dep_1" || len(f.called("POST "+planPath)) != c.want || len(f.called("POST "+applyPath)) != 0 || f.deploys("svc_1") != 1 {
			t.Errorf("%s: %d %s %v", what, code, o, f.calls)
		}
	}
}

func TestDeployInAnEmptyEnvironment(t *testing.T) {
	t.Chdir(t.TempDir())
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/environments/env_1/services", map[string]any{"services": []any{}})
	if code, _, e := f.dcloud(t, "deploy"); code != 1 || !strings.Contains(e, "production has no services yet") || !strings.Contains(e, "dcloud init") {
		t.Fatalf("%d %s", code, e)
	}
}

func TestDeployConnectsGitHub(t *testing.T) {
	f := newFakeAPI(t)
	p := newPerson(t, f)
	file := planFile(t, f, func() bool { return len(f.called("GET "+connBase)) > 0 })
	f.on("GET /v1/cloud/environments/env_1/services", map[string]any{"services": []any{map[string]any{"svc": "svc_2", "name": "web"}}})
	f.on("POST "+applyPath, map[string]any{"plan_hash": "pln_2", "applied": []any{change("create", "service", "web")}, "deployments": []any{map[string]any{"service": "web", "svc": "svc_2", "dep": "dep_2"}}})
	f.on("POST "+connBase, conn("waiting", "", true))
	f.steps("connected")
	if code, o, e := p.dcloud(true, "\n\n", "deploy", "-f", file); code != 0 || len(p.opened) != 1 || f.appliedHash(t) != "pln_2" || !strings.Contains(e, "dep_2") {
		t.Fatalf("exit %d\n%s\n%s", code, o, e)
	}
	// --yes doesn't wait for a browser: the rest is applied, and the service that can't be built is a failure
	f = newFakeAPI(t)
	p = newPerson(t, f)
	file = planFile(t, f, func() bool { return false })
	code, o, _ := p.dcloud(false, "", "--json", "--yes", "deploy", "-f", file)
	if l := jsonLines(t, o); code != 1 || l[0]["status"] != "failed" || !strings.Contains(o, "dcloud github connect acme/web") || len(f.called("POST "+connBase)) != 0 {
		t.Fatalf("--yes: %d %s", code, o)
	}
}

// A folder service: apply creates it, and the same command uploads its folder, found from the file's place.
func TestDeployCreatesAndUploadsAFolder(t *testing.T) {
	bucket := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer bucket.Close()
	dir := inFolder(t, "services:\n  web:\n    source: { path: site }\n")
	_ = os.Mkdir(filepath.Join(dir, "site"), 0o755)
	write(t, filepath.Join(dir, "site", "index.html"), "hi")
	t.Chdir(t.TempDir())
	f := deployAPI(t, true, plans(change("create", "service", "web")), map[string]any{"service": "web", "svc": "svc_2", "error": "Deployed from a folder: run dcloud deploy web to upload and deploy it."})
	f.on("GET /v1/cloud/services/svc_2/settings", map[string]any{"source_kind": "upload"})
	f.on("POST /v1/cloud/services/svc_2/uploads", map[string]any{"upload_ref": "up_1", "upload_url": bucket.URL, "method": "PUT"})
	code, _, e := f.dcloud(t, "--yes", "deploy", "-f", filepath.Join(dir, "dcloud.yaml"))
	if code != 0 || !strings.Contains(e, "packed 1 files from "+filepath.Join(dir, "site")) || strings.Contains(e, "not deployed") {
		t.Fatalf("%d %s", code, e)
	}
	if b := f.body(t, "POST /v1/cloud/services/svc_2/deployments", 0); b["upload_ref"] != "up_1" {
		t.Errorf("deployed %v", b)
	}
}

func TestDeployWarnsAboutWhatGitHubDoesNotHave(t *testing.T) {
	dir := gitRepo(t, "https://github.com/acme/web", "main")
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	write(t, filepath.Join(dir, "dcloud.yaml"), "services:\n  web:\n    source: { repo: acme/web, branch: main, root_dir: app }\n    build: { builder: dockerfile }\n")
	run("add", ".")
	run("commit", "-qm", "one")
	notes := func() string {
		t.Helper()
		f, code := readDeployFile(Env{}, filepath.Join(dir, "dcloud.yaml"))
		if code != 0 {
			t.Fatal("unreadable")
		}
		return strings.Join(f.gitNotes([]string{"web"}), "\n")
	}
	if n := notes(); n != "the branch main isn't pushed: Dispra Cloud builds what is on GitHub." {
		t.Errorf("never pushed: %s", n)
	}
	run("update-ref", "refs/remotes/origin/main", "HEAD") // as a push leaves it
	_ = os.Mkdir(filepath.Join(dir, "app"), 0o755)
	write(t, filepath.Join(dir, "app", "Dockerfile"), "FROM scratch\n")
	if n := notes(); !strings.Contains(n, "aren't committed") || !strings.Contains(n, "web: app/Dockerfile isn't on the branch main") || strings.Contains(n, "pushed:") {
		t.Errorf("not committed: %s", n)
	}
	run("add", ".")
	run("commit", "-qm", "two")
	if n := notes(); !strings.Contains(n, "main has 1 commit that isn't pushed") || strings.Contains(n, "committed") {
		t.Errorf("not pushed: %s", n)
	}
	run("update-ref", "refs/remotes/origin/main", "HEAD")
	if n := notes(); n != "" {
		t.Errorf("pushed: %s", n)
	}
}
