package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAPI is a /v1/cloud developer API with one project (prj_1), one environment (production, env_1) and one service (api, svc_1).
type fakeAPI struct {
	*httptest.Server
	mu     sync.Mutex
	calls  []string         // "METHOD /path?query"
	bodies map[string][]any // by "METHOD /path": the JSON bodies sent
	routes map[string]any   // "METHOD /path" -> data, or func(*http.Request) (int, any)
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{bodies: map[string][]any{}, routes: map[string]any{
		"GET /v1/cloud/projects/prj_1/environments": map[string]any{"environments": []any{map[string]any{"env": "env_1", "name": "production"}}},
		"GET /v1/cloud/environments/env_1/services": map[string]any{"services": []any{map[string]any{"svc": "svc_1", "name": "api"}}},
	}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer dsp_test" {
			w.WriteHeader(401)
			return
		}
		key := r.Method + " " + r.URL.Path
		f.mu.Lock()
		f.calls = append(f.calls, key+"?"+r.URL.RawQuery)
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			var v any
			_ = json.Unmarshal(raw, &v)
			f.bodies[key] = append(f.bodies[key], v)
		}
		h, ok := f.routes[key]
		f.mu.Unlock()
		status, data := 200, h
		if fn, isFn := h.(func(*http.Request) (int, any)); isFn {
			status, data = fn(r)
		}
		if !ok {
			status, data = 404, nil
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		// the response envelope, as prethm-api writes it: a list page's next_cursor goes to metadata.pagination
		md := map[string]any{"request_id": "req_test"}
		if status >= 300 {
			code, msg := "RESOURCE_NOT_FOUND", "no route "+key
			if e, isErr := data.(apiErr); isErr { // a route that answers a business error
				code, msg, data = e.Code, e.Message, nil
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "code": code, "message": msg, "metadata": md})
			return
		}
		if m, isMap := data.(map[string]any); isMap {
			if pg, has := m["pagination"]; has { // a list that says its whole place
				d := map[string]any{}
				for k, v := range m {
					if k != "pagination" {
						d[k] = v
					}
				}
				data, md["pagination"] = d, pg
			} else if c, has := m["next_cursor"]; has {
				d := map[string]any{}
				for k, v := range m {
					if k != "next_cursor" {
						d[k] = v
					}
				}
				data, md["pagination"] = d, map[string]any{"next_cursor": c, "has_more": c != ""}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "code": "OK", "message": "Done.", "metadata": md})
	}))
	t.Cleanup(f.Close)
	return f
}

// apiErr is a fake route's business error (with a status >= 300 from a func route).
type apiErr struct{ Code, Message string }

func (f *fakeAPI) on(key string, data any) { f.mu.Lock(); f.routes[key] = data; f.mu.Unlock() }

func (f *fakeAPI) body(t *testing.T, key string, i int) map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodies[key]) <= i {
		t.Fatalf("no body %d for %s (calls: %v)", i, key, f.calls)
	}
	m, _ := f.bodies[key][i].(map[string]any)
	return m
}

func (f *fakeAPI) called(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// dcloud runs the CLI against the fake with a developer key, aimed at prj_1 / production.
func (f *fakeAPI) dcloud(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	env := map[string]string{"DCLOUD_TOKEN": "dsp_test", "DCLOUD_DEVAPI_URL": f.URL}
	var o, e bytes.Buffer
	code := runWith(append([]string{"--project", "prj_1", "--env", "production"}, args...), &o, &e, strings.NewReader(""), func(k string) string { return env[k] }, false)
	return code, o.String(), e.String()
}

func TestLogsPage(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/projects/prj_1/logs", map[string]any{"items": []any{
		map[string]any{"ts": "2026-12-01T10:00:02Z", "level": "error", "message": "second", "tags": map[string]any{"replica": "r1"}},
		map[string]any{"ts": "2026-12-01T10:00:01Z", "level": "info", "message": "first"},
	}, "next_cursor": "c2"})
	code, out, errOut := f.dcloud(t, "logs", "api", "--page", "--limit", "2", "--search", "boom")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if i, j := strings.Index(out, "first"), strings.Index(out, "[r1] ERROR second"); i < 0 || j < i {
		t.Errorf("lines not oldest first: %q", out)
	}
	if !strings.Contains(errOut, "--cursor c2") {
		t.Errorf("no next_cursor: %q", errOut)
	}
	calls := f.called("GET /v1/cloud/projects/prj_1/logs")
	if len(calls) != 1 {
		t.Fatalf("calls %v", calls)
	}
	for _, want := range []string{"env=env_1", "svc=svc_1", "q=boom", "limit=2", "phase=run"} {
		if !strings.Contains(calls[0], want) {
			t.Errorf("%s lacks %s", calls[0], want)
		}
	}

	code, out, _ = f.dcloud(t, "--json", "logs", "--cursor", "c2")
	if code != 0 || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"next_cursor":"c2"`) {
		t.Errorf("json page: exit %d %q", code, out)
	}
	if c := f.called("GET /v1/cloud/projects/prj_1/logs")[1]; !strings.Contains(c, "cursor=c2") || strings.Contains(c, "svc=") || strings.Contains(c, "phase=") {
		t.Errorf("environment page call %s", c)
	}

	// the whole environment: build and live lines, each with its service
	f.on("GET /v1/cloud/projects/prj_1/logs", map[string]any{"items": []any{
		map[string]any{"ts": "2026-12-01T10:00:02Z", "level": "info", "message": "listening", "service": "api", "tags": map[string]any{"phase": "live"}},
		map[string]any{"ts": "2026-12-01T10:00:01Z", "level": "info", "message": "compiled", "service": "web", "tags": map[string]any{"phase": "build"}},
	}})
	if code, out, _ = f.dcloud(t, "logs"); code != 0 || !strings.Contains(out, "web (build) compiled") || !strings.Contains(out, "api listening") {
		t.Errorf("environment page: exit %d %q", code, out)
	}

	if code, _, _ := f.dcloud(t, "logs", "api", "-n", "751"); code != 1 {
		t.Errorf("-n 751: exit %d", code)
	}
}

func TestLogsBuildStream(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/services/svc_1/deployments", map[string]any{"deployments": []any{map[string]any{"dep": "dep_9", "state": "building"}}})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/cloud/deployments/dep_9/logs/stream", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("kind") != "build" {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: gap\ndata: {\"skipped\":3}\n\n: ping\n\nevent: line\nid: 1\ndata: {\"at\":\"2026-12-01T10:00:00Z\",\"level\":\"info\",\"message\":\"npm ci\"}\n\nevent: end\ndata: {\"state\":\"failed\"}\n\n")
	})
	inner := f.Config.Handler
	f.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/logs/stream") {
			mux.ServeHTTP(w, r)
			return
		}
		inner.ServeHTTP(w, r)
	})
	code, out, errOut := f.dcloud(t, "logs", "api", "--build")
	if code != 1 {
		t.Errorf("a failed build exits 1, got %d", code)
	}
	if !strings.Contains(out, "npm ci") || !strings.Contains(errOut, "3 lines skipped") || !strings.Contains(errOut, "dep_9: failed") {
		t.Errorf("out %q err %q", out, errOut)
	}
	if c := f.called("GET /v1/cloud/services/svc_1/deployments"); len(c) != 1 || !strings.Contains(c[0], "limit=1") {
		t.Errorf("latest deployment call %v", c)
	}
}

// A stream the server fails (500) before it ever opens ends at once with the error, instead of retrying silently for half a minute.
func TestLogsStreamServerError(t *testing.T) {
	f := newFakeAPI(t)
	var mu sync.Mutex
	hits := 0
	inner := f.Config.Handler
	f.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/logs/stream") {
			inner.ServeHTTP(w, r)
			return
		}
		mu.Lock()
		hits++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(500)
		fmt.Fprint(w, `{"code":"internal","message":"Something went wrong on our side. Please try again in a moment.","metadata":{"request_id":"req_500"}}`)
	})
	start := time.Now()
	code, _, errOut := f.dcloud(t, "logs", "api")
	if code == 0 || !strings.Contains(errOut, "Something went wrong") || time.Since(start) > 3*time.Second || hits != 1 {
		t.Fatalf("500: exit %d after %v, %d calls, err %q", code, time.Since(start), hits, errOut)
	}
}

func TestVarsSetUnset(t *testing.T) {
	f := newFakeAPI(t)
	for _, k := range []string{"PUT /v1/cloud/environments/env_1/variables/A", "PUT /v1/cloud/environments/env_1/variables/B",
		"PUT /v1/cloud/services/svc_1/variables/TOKEN", "DELETE /v1/cloud/services/svc_1/variables/TOKEN"} {
		f.on(k, map[string]any{"status": "ok"})
	}
	code, out, errOut := f.dcloud(t, "--json", "vars", "set", "A=1", "B=x=y")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	if v := f.body(t, "PUT /v1/cloud/environments/env_1/variables/B", 0)["value"]; v != "x=y" {
		t.Errorf("B value %v", v)
	}
	if strings.Contains(out, "x=y") {
		t.Errorf("a value was printed: %q", out)
	}
	if code, out, _ := f.dcloud(t, "vars", "set", "1BAD=x"); code != 1 {
		t.Errorf("bad name: exit %d %q", code, out)
	}

	if code, _, _ := f.dcloud(t, "vars", "set", "TOKEN=s3cret", "--service", "api"); code != 0 {
		t.Fatalf("service set exit %d", code)
	}
	if v := f.body(t, "PUT /v1/cloud/services/svc_1/variables/TOKEN", 0)["value"]; v != "s3cret" {
		t.Errorf("TOKEN value %v", v)
	}

	// unset asks first: without --yes (agent mode) it refuses and deletes nothing
	if code, _, _ := f.dcloud(t, "vars", "unset", "TOKEN", "--service", "api"); code != 2 || len(f.called("DELETE")) != 0 {
		t.Errorf("unset without --yes: exit %d, calls %v", code, f.called("DELETE"))
	}
	if code, _, _ := f.dcloud(t, "--yes", "vars", "unset", "TOKEN", "--service", "api"); code != 0 || len(f.called("DELETE /v1/cloud/services/svc_1/variables/TOKEN")) != 1 {
		t.Errorf("unset: exit %d", code)
	}
}

func TestVarsImportAndPull(t *testing.T) {
	f := newFakeAPI(t)
	f.on("POST /v1/cloud/environments/env_1/variables/batch", map[string]any{"status": "ok"})
	f.on("POST /v1/cloud/services/svc_1/variables/reveal", map[string]any{"variables": []any{
		map[string]any{"name": "PLAIN", "value": "abc"}, map[string]any{"name": "MULTI", "value": "a \"b\"\nc"}}})
	dir := t.TempDir()
	envFile := filepath.Join(dir, "in.env")
	_ = os.WriteFile(envFile, []byte("# comment\nexport A=1 # note\nB='lit $x'\nC=\"q\\n\"\n"), 0o600)
	if code, _, e := f.dcloud(t, "vars", "import", envFile, "--service", "api"); code != 0 {
		t.Fatalf("import exit %d: %s", code, e)
	}
	changes, _ := f.body(t, "POST /v1/cloud/environments/env_1/variables/batch", 0)["changes"].([]any)
	got := map[string]string{}
	for _, c := range changes {
		m := c.(map[string]any)
		if m["svc"] != "svc_1" {
			t.Errorf("change without svc: %v", m)
		}
		got[m["name"].(string)] = m["value"].(string)
	}
	if got["A"] != "1" || got["B"] != "lit $x" || got["C"] != "q\n" || len(got) != 3 {
		t.Errorf("parsed %q", got)
	}

	out := filepath.Join(dir, ".env")
	_ = os.WriteFile(out, []byte("old"), 0o644)
	if code, _, _ := f.dcloud(t, "vars", "pull", out, "--service", "api"); code != 1 {
		t.Errorf("pull over a file without --yes: exit %d", code)
	}
	code, stdout, _ := f.dcloud(t, "--yes", "--json", "vars", "pull", out, "--service", "api")
	if code != 0 || strings.Contains(stdout, "abc") {
		t.Fatalf("pull exit %d %q", code, stdout)
	}
	st, _ := os.Stat(out)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	fh, _ := os.Open(out)
	back, err := parseDotenv(fh)
	fh.Close()
	if err != nil || back["PLAIN"] != "abc" || back["MULTI"] != "a \"b\"\nc" {
		t.Errorf("round trip %q %v", back, err)
	}
}

func TestVolumeCreate(t *testing.T) {
	f := newFakeAPI(t)
	f.on("POST /v1/cloud/environments/env_1/volumes", func(r *http.Request) (int, any) {
		return 201, map[string]any{"vol": "vol_1", "name": "data", "size_bytes": 10 << 30, "state": "creating"}
	})
	code, out, e := f.dcloud(t, "--json", "volume", "create", "data", "--size", "10Gi")
	if code != 0 || !strings.Contains(out, `"vol":"vol_1"`) {
		t.Fatalf("exit %d %q %q", code, out, e)
	}
	b := f.body(t, "POST /v1/cloud/environments/env_1/volumes", 0)
	if b["name"] != "data" || b["size_bytes"] != float64(10<<30) {
		t.Errorf("body %v", b)
	}
	if code, _, _ := f.dcloud(t, "volume", "create", "data"); code != 1 {
		t.Errorf("no size: exit %d", code)
	}
	if code, _, _ := f.dcloud(t, "volume", "create", "data", "--size", "512Mi"); code != 1 {
		t.Errorf("not whole Gi: exit %d", code)
	}

	f.on("GET /v1/cloud/environments/env_1/volumes", map[string]any{"volumes": []any{map[string]any{"vol": "vol_1", "name": "data", "state": "ready"}}})
	f.on("POST /v1/cloud/volumes/vol_1/attachments", map[string]any{"vol": "vol_1", "svc": "svc_1", "needs_redeploy": true})
	if code, _, e := f.dcloud(t, "volume", "attach", "data", "api", "/data"); code != 0 {
		t.Fatalf("attach exit %d %s", code, e)
	}
	if b := f.body(t, "POST /v1/cloud/volumes/vol_1/attachments", 0); b["svc"] != "svc_1" || b["mount_path"] != "/data" {
		t.Errorf("attach body %v", b)
	}
}

func TestDomainVerifyFindsID(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/services/svc_1/endpoints", map[string]any{"endpoints": []any{
		map[string]any{"id": "ep_1", "type": "public_http", "address": "api-x.dispracloud.app"},
		map[string]any{"id": "dom_7", "type": "public_http", "address": "api.acme.com", "custom": true}}})
	f.on("POST /v1/cloud/domains/dom_7/verify", map[string]any{"dom": "dom_7", "domain": "api.acme.com", "status": "pending_dns",
		"records": []any{map[string]any{"type": "CNAME", "name": "api.acme.com", "value": "x.global.dispracloud.app", "ok": false}}})
	code, out, e := f.dcloud(t, "domain", "verify", "https://API.acme.com/")
	if code != 0 || !strings.Contains(out, "CNAME") || !strings.Contains(out, "missing") {
		t.Fatalf("exit %d out %q err %q", code, out, e)
	}
	if code, _, _ := f.dcloud(t, "domain", "verify", "nope.example.com"); code != 1 {
		t.Errorf("unknown domain exit %d", code)
	}
}

// Reference names: the list shows $URL.<label>, domain add sends --label, and rename finds the endpoint by its name (case ignored).
func TestEndpointReferenceNames(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/services/svc_1/endpoints", map[string]any{"endpoints": []any{
		map[string]any{"id": "pn_1", "type": "private", "address": "api-k.internal.dispracloud.app", "port": 5432, "label": "private"}}})
	code, out, e := f.dcloud(t, "domains", "api")
	if code != 0 || !strings.Contains(out, "$URL.private") || !strings.Contains(out, "REFERENCE") {
		t.Fatalf("domains exit %d out %q err %q", code, out, e)
	}
	f.on("POST /v1/cloud/services/svc_1/domains", map[string]any{"dom": "dom_8", "domain": "shop.acme.com", "status": "pending_dns"})
	if code, _, e := f.dcloud(t, "domain", "add", "api", "shop.acme.com", "--label", "site"); code != 0 {
		t.Fatalf("add exit %d %s", code, e)
	}
	if b := f.body(t, "POST /v1/cloud/services/svc_1/domains", 0); b["label"] != "site" {
		t.Errorf("add body %v", b)
	}
	f.on("PATCH /v1/cloud/services/svc_1/endpoints/pn_1", map[string]any{"id": "pn_1", "label": "db"})
	code, out, e = f.dcloud(t, "domain", "rename", "api", "PRIVATE", "db")
	if code != 0 || !strings.Contains(out+e, "{{ api.$URL.db }}") {
		t.Fatalf("rename exit %d out %q err %q", code, out, e)
	}
	if b := f.body(t, "PATCH /v1/cloud/services/svc_1/endpoints/pn_1", 0); b["label"] != "db" {
		t.Errorf("rename body %v", b)
	}
	if code, _, _ := f.dcloud(t, "domain", "rename", "api", "nope", "db"); code != 1 {
		t.Errorf("unknown name exit %d", code)
	}
	if code, _, _ := f.dcloud(t, "domain", "rename", "api", "private", "a.b"); code == 0 {
		t.Errorf("bad name accepted")
	}
	// domain remove is refused while variables use it, naming them; --force removes it anyway
	f.on("GET /v1/cloud/services/svc_1/endpoints", map[string]any{"endpoints": []any{
		map[string]any{"id": "dom_8", "type": "public_http", "address": "shop.acme.com", "custom": true, "label": "site"}}})
	f.on("DELETE /v1/cloud/domains/dom_8", func(r *http.Request) (int, any) {
		if r.URL.Query().Get("force") == "true" {
			return 200, map[string]any{"status": "removed"}
		}
		return 409, apiErr{"ENDPOINT_IN_USE", "Variables still use this endpoint."}
	})
	f.on("GET /v1/cloud/services/svc_1/endpoints/dom_8/users", map[string]any{"label": "site", "variables": []any{"web.SHOP_URL"}, "services": []any{"web"}})
	code, out, e = f.dcloud(t, "--yes", "domain", "remove", "shop.acme.com")
	if code != 1 || !strings.Contains(out+e, "web.SHOP_URL") || !strings.Contains(out+e, "{{ api.$URL.site }}") || !strings.Contains(out+e, "--force") {
		t.Fatalf("in use: exit %d out %q err %q", code, out, e)
	}
	if code, out, e := f.dcloud(t, "--yes", "domain", "remove", "shop.acme.com", "--force"); code != 0 {
		t.Fatalf("force: exit %d out %q err %q", code, out, e)
	}
}

// A folder that still has the file under its old name (dispra.yaml) is read, and the person is told to rename it.
func TestPlanReadsTheOldFileNameAndSaysToRenameIt(t *testing.T) {
	f := newFakeAPI(t)
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "dispra.yaml"), []byte("services:\n  api:\n    replicas: 2\n"), 0o644)
	f.on("POST /v1/cloud/environments/env_1/config/plan", map[string]any{"plan_hash": "pln_1", "changes": []any{}, "unmanaged": []any{}, "warnings": []any{}})
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	code, out, e := f.dcloud(t, "plan")
	if code != 0 || !strings.Contains(e, "the file is now called dcloud.yaml") || !strings.Contains(e, "mv ") {
		t.Fatalf("exit %d out %q err %q", code, out, e)
	}
}

func TestPlanApply(t *testing.T) {
	f := newFakeAPI(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "dcloud.yaml")
	_ = os.WriteFile(file, []byte("services:\n  api:\n    replicas: 2\n"), 0o644)
	plan := map[string]any{"plan_hash": "pln_1", "changes": []any{map[string]any{"action": "update", "kind": "service", "target": "api",
		"fields": []any{map[string]any{"field": "replicas", "from": 1, "to": 2}}}}, "unmanaged": []any{"worker"}, "warnings": []any{}}
	f.on("POST /v1/cloud/environments/env_1/config/plan", plan)
	f.on("POST /v1/cloud/environments/env_1/config/apply", map[string]any{"plan_hash": "pln_1",
		"applied": plan["changes"], "deployments": []any{map[string]any{"service": "api", "svc": "svc_1", "dep": "dep_2"}}})

	code, out, e := f.dcloud(t, "plan", "-f", file, "--prune")
	if code != 0 || !strings.Contains(out, "~ update service api") || !strings.Contains(out, "replicas: 1 -> 2") || !strings.Contains(out, "worker") {
		t.Fatalf("plan exit %d out %q err %q", code, out, e)
	}
	b := f.body(t, "POST /v1/cloud/environments/env_1/config/plan", 0)
	if b["prune"] != true || b["config"].(map[string]any)["services"] == nil {
		t.Errorf("plan body %v", b)
	}

	// --json without --yes: one refusal that carries the plan; nothing applied
	code, out, _ = f.dcloud(t, "--json", "apply", "-f", file)
	if code != 2 || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"CONFIRMATION_REQUIRED"`) || !strings.Contains(out, `"pln_1"`) || len(f.called("POST /v1/cloud/environments/env_1/config/apply")) != 0 {
		t.Fatalf("apply without --yes: exit %d %q", code, out)
	}

	code, out, e = f.dcloud(t, "--json", "--yes", "apply", "-f", file, "--no-deploy")
	if code != 0 || !strings.Contains(out, `"dep_2"`) {
		t.Fatalf("apply exit %d %q %q", code, out, e)
	}
	a := f.body(t, "POST /v1/cloud/environments/env_1/config/apply", 0)
	if a["plan_hash"] != "pln_1" || a["deploy"] != false || a["prune"] != false {
		t.Errorf("apply body %v", a)
	}

	// a stale plan is the server's refusal, shown as it is
	f.on("POST /v1/cloud/environments/env_1/config/apply", func(*http.Request) (int, any) { return 409, map[string]any{"plan": plan} })
	if code, _, _ := f.dcloud(t, "--yes", "apply", "-f", file); code != 1 {
		t.Errorf("stale apply exit %d", code)
	}
}

func TestConfigValidateAndExport(t *testing.T) {
	dir := t.TempDir()
	good, bad := filepath.Join(dir, "good.yaml"), filepath.Join(dir, "bad.yaml")
	_ = os.WriteFile(good, []byte("services:\n  api: {}\n"), 0o644)
	_ = os.WriteFile(bad, []byte("services:\n  api:\n    replicaz: 2\n"), 0o644)
	f := newFakeAPI(t)
	if code, _, _ := f.dcloud(t, "config", "validate", "-f", good); code != 0 {
		t.Errorf("good file exit %d", code)
	}
	if code, _, e := f.dcloud(t, "config", "validate", "-f", bad); code != 1 || !strings.Contains(e, "replicaz") {
		t.Errorf("bad file exit %d %q", code, e)
	}
	if len(f.called("")) != 0 {
		t.Errorf("validate called the API: %v", f.called(""))
	}
	f.on("GET /v1/cloud/environments/env_1/config", map[string]any{"config": map[string]any{"project": "prj_1", "environment": "production",
		"services": map[string]any{"api": map[string]any{"replicas": 2}}}})
	code, out, _ := f.dcloud(t, "config", "export")
	if code != 0 || !strings.Contains(out, "environment: production") || !strings.Contains(out, "replicas: 2") {
		t.Errorf("export exit %d %q", code, out)
	}
}

func TestConsoleURL(t *testing.T) {
	u, err := consoleURL("wss://core.example/v1/console/connect?token=t%2B1", 120, 40, 2)
	if err != nil || u != "wss://core.example/v1/console/connect?cols=120&rows=40&slot=2&token=t%2B1" {
		t.Errorf("%q %v", u, err)
	}
	if _, err := consoleURL("https://core.example/x", 0, 0, -1); err == nil {
		t.Error("an https address was taken")
	}
}

func TestScaleAutoscale(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/services/svc_1/settings", map[string]any{"generation": "7", "cpu_millis": "500", "memory_mb": "1024", "disk_mb": "1024", "replicas": 2,
		"autoscale_enabled": true, "autoscale_up_pct": 85, "autoscale_down_pct": 50, "autoscale_min_mb": 256, "autoscale_max_mb": 1024})
	f.on("PATCH /v1/cloud/services/svc_1/settings", map[string]any{"generation": 8, "apply": "applied_now"})
	// no flag: what is in force
	code, out, errOut := f.dcloud(t, "scale", "api")
	if code != 0 || !strings.Contains(out+errOut, "on, 256 MiB to 1 GiB of memory") || !strings.Contains(out+errOut, "at 85%, when the busiest") || !strings.Contains(out+errOut, "at 50%, when every") {
		t.Fatalf("show: %d %q %q", code, out, errOut)
	}
	if len(f.called("PATCH")) != 0 {
		t.Fatal("showing changed something")
	}
	// refused before any request: empty, below 0, 100 and above, not whole, down not below up, a bad switch, too little memory, more than one server takes
	for _, bad := range [][]string{{"--scale-up-at", ""}, {"--scale-up-at=-1"}, {"--scale-up-at", "100"}, {"--scale-down-at", "50.5"}, {"--scale-down-at", "90"},
		{"--scale-up-at", "40", "--scale-down-at", "40"}, {"--autoscale", "maybe"}, {"--min-memory", "128Mi"}, {"--memory", "64Mi"},
		{"--cpu", "12001m"}, {"--cpu", "13"}, {"--memory", "97Gi"}, {"--min-memory", "97Gi"}} {
		if code, out, errOut := f.dcloud(t, append([]string{"scale", "api"}, bad...)...); code == 0 {
			t.Errorf("%v: exit 0 %q %q", bad, out, errOut)
		}
	}
	if len(f.called("PATCH")) != 0 {
		t.Fatal("a refused flag was sent")
	}
	code, _, errOut = f.dcloud(t, "scale", "api", "--scale-up-at", "99%", "--scale-down-at", "0", "--min-memory", "512Mi", "--autoscale", "off")
	if code != 0 {
		t.Fatalf("set: %d %s", code, errOut)
	}
	b := f.body(t, "PATCH /v1/cloud/services/svc_1/settings", 0)
	if b["autoscale_up_pct"] != 99.0 || b["autoscale_down_pct"] != 0.0 || b["autoscale_min_mb"] != 512.0 || b["autoscale_enabled"] != false || b["base_generation"] != 7.0 {
		t.Fatalf("body: %v", b)
	}
	// one threshold alone is checked against the other one in force
	if code, _, _ := f.dcloud(t, "scale", "api", "--scale-up-at", "50"); code == 0 {
		t.Error("--scale-up-at 50 with Scale down at 50 in force was sent")
	}
}

func TestScaleOnDemand(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/services/svc_1/settings", map[string]any{"generation": "7", "cpu_millis": "500", "memory_mb": "1024", "disk_mb": "1024", "replicas": 1,
		"scale_mode": "on_demand", "scale_min": 0, "scale_max": 5, "scale_concurrency": 80, "scale_sleep_after_s": 60, "request_timeout_s": 300})
	f.on("PATCH /v1/cloud/services/svc_1/settings", map[string]any{"generation": 8, "apply": "applied_now"})
	code, out, errOut := f.dcloud(t, "scale", "api")
	if code != 0 || !strings.Contains(out+errOut, "on demand") || !strings.Contains(out+errOut, "0 to 5 replicas") || !strings.Contains(out+errOut, "after 60s with no requests") {
		t.Fatalf("show: %d %q %q", code, out, errOut)
	}
	for _, bad := range [][]string{{"--mode", "sometimes"}, {"--min", "-1"}, {"--max", "0"}, {"--max", "101"}, {"--concurrency", "0"}, {"--sleep-after", "10s"},
		{"--sleep-after", "2h"}, {"--request-timeout", "0"}, {"--min", "6"}, {"--min", "3", "--max", "2"}} {
		if code, out, errOut := f.dcloud(t, append([]string{"scale", "api"}, bad...)...); code == 0 {
			t.Errorf("%v: exit 0 %q %q", bad, out, errOut)
		}
	}
	if len(f.called("PATCH")) != 0 {
		t.Fatal("a refused flag was sent")
	}
	code, _, errOut = f.dcloud(t, "scale", "api", "--mode", "on-demand", "--max", "20", "--sleep-after", "5m", "--request-timeout", "90")
	if code != 0 {
		t.Fatalf("set: %d %s", code, errOut)
	}
	b := f.body(t, "PATCH /v1/cloud/services/svc_1/settings", 0)
	if b["scale_mode"] != "on_demand" || b["scale_max"] != 20.0 || b["scale_sleep_after_s"] != 300.0 || b["request_timeout_s"] != 90.0 {
		t.Fatalf("body: %v", b)
	}
}

func TestScaleOnDemandRefusedWithVolume(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/services/svc_1/settings", map[string]any{"generation": "7", "cpu_millis": "500", "memory_mb": "1024", "replicas": 1, "has_volume": true})
	if code, _, errOut := f.dcloud(t, "scale", "api", "--mode", "on-demand"); code == 0 || !strings.Contains(errOut, "volume") {
		t.Fatalf("on demand with a volume: %d %q", code, errOut)
	}
}

func TestScaleCPUTypeAndGPU(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/services/svc_1/settings", map[string]any{"generation": "7", "cpu_millis": "4000", "memory_mb": "16384", "disk_mb": "1024", "replicas": 1,
		"cpu_type": "dedicated", "gpu_type": "l4", "gpu_count": 1})
	f.on("PATCH /v1/cloud/services/svc_1/settings", map[string]any{"generation": 8, "apply": "needs_redeploy"})
	code, out, errOut := f.dcloud(t, "scale", "api")
	if code != 0 || !strings.Contains(out+errOut, "dedicated (billed on the CPU limit)") || !strings.Contains(out+errOut, "L4 (one whole GPU") {
		t.Fatalf("show: %d %q %q", code, out, errOut)
	}
	for _, bad := range [][]string{{"--cpu-type", "fast"}, {"--gpu", "h100"}, {"--gpu", "a16", "--mode", "on-demand"}, {"--mode", "on-demand"}} {
		if code, out, errOut := f.dcloud(t, append([]string{"scale", "api"}, bad...)...); code == 0 {
			t.Errorf("%v: exit 0 %q %q", bad, out, errOut)
		}
	}
	if len(f.called("PATCH")) != 0 {
		t.Fatal("a refused flag was sent")
	}
	if code, _, errOut := f.dcloud(t, "scale", "api", "--cpu-type", "auto", "--gpu", "A100"); code != 0 {
		t.Fatalf("set: %d %s", code, errOut)
	}
	b := f.body(t, "PATCH /v1/cloud/services/svc_1/settings", 0)
	if b["cpu_type"] != "auto" || b["gpu_type"] != "a100" || b["gpu_count"] != 1.0 {
		t.Fatalf("body: %v", b)
	}
	if code, _, errOut := f.dcloud(t, "scale", "api", "--gpu", "none", "--mode", "on-demand"); code == 0 || !strings.Contains(errOut, "Dedicated CPU") {
		t.Fatalf("dedicated CPU stays always on: %d %s", code, errOut)
	}
	if code, _, errOut := f.dcloud(t, "scale", "api", "--gpu", "none", "--cpu-type", "auto", "--mode", "on-demand"); code != 0 {
		t.Fatalf("dropping the GPU and dedicated CPU allows on demand: %d %s", code, errOut)
	}
}

func TestScaleDedicatedRefusedOnDemand(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/services/svc_1/settings", map[string]any{"generation": "7", "cpu_millis": "500", "memory_mb": "1024", "replicas": 1, "scale_mode": "on_demand"})
	f.on("PATCH /v1/cloud/services/svc_1/settings", map[string]any{"generation": 8, "apply": "needs_redeploy"})
	if code, _, errOut := f.dcloud(t, "scale", "api", "--cpu-type", "dedicated"); code == 0 || !strings.Contains(errOut, "Dedicated CPU") {
		t.Fatalf("dedicated on an on-demand service: %d %q", code, errOut)
	}
	if len(f.called("PATCH")) != 0 {
		t.Fatal("a refused flag was sent")
	}
	if code, _, errOut := f.dcloud(t, "scale", "api", "--cpu-type", "dedicated", "--mode", "always-on"); code != 0 {
		t.Fatalf("dedicated with always on: %d %s", code, errOut)
	}
}

func TestScaleGPURefusedWithVolume(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/services/svc_1/settings", map[string]any{"generation": "7", "cpu_millis": "500", "memory_mb": "1024", "replicas": 1, "has_volume": true})
	if code, _, errOut := f.dcloud(t, "scale", "api", "--gpu", "l4"); code == 0 || !strings.Contains(errOut, "volume") {
		t.Fatalf("GPU with a volume: %d %q", code, errOut)
	}
}

func TestGPUs(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/regions/india/gpus", map[string]any{"region": "india", "gpus": []any{map[string]any{"gpu_type": "l4", "name": "NVIDIA L4", "vram_mb": 24576,
		"limit_cpu_millis": 3000, "limit_memory_mb": 12288, "in_stock": true}}})
	code, out, errOut := f.dcloud(t, "gpus", "india")
	if code != 0 || !strings.Contains(out, "NVIDIA L4") || !strings.Contains(out, "24 GB") || !strings.Contains(out, "₹95/started hour") {
		t.Fatalf("gpus: %d %q %q", code, out, errOut)
	}
}
