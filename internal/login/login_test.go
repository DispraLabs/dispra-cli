package login

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/api"
	"github.com/DispraLabs/dispra-cli/internal/creds"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

type memStore struct {
	mu sync.Mutex
	m  map[string]creds.Credential
}

func newMem() *memStore { return &memStore{m: map[string]creds.Credential{}} }
func (s *memStore) Save(o string, c creds.Credential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[o] = c
	return nil
}
func (s *memStore) Load(o string) (creds.Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.m[o]
	if !ok {
		return c, creds.ErrNotFound
	}
	return c, nil
}
func (s *memStore) Delete(o string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, o)
	return nil
}

func jwt(sub, rcap string) string {
	p, _ := json.Marshal(map[string]string{"sub": sub, "rcap": rcap})
	return "h." + base64.RawURLEncoding.EncodeToString(p) + ".s"
}

func tokens(refresh string) map[string]any {
	return map[string]any{
		"access_token": jwt("usr1", "developer"), "refresh_token": refresh,
		"expires_at": time.Now().Add(time.Hour).Format(time.RFC3339),
		"user":       map[string]any{"id": "usr1", "email": "a@b.c", "name": "Ann", "contact": "private"},
		"workspace":  map[string]any{"id": "org1", "name": "Acme", "address": "private"},
	}
}

// fake is a prethm-api stand-in; tokenFn answers each device poll.
type fake struct {
	srv       *httptest.Server
	mu        sync.Mutex
	starts    int
	polls     []string // device codes polled
	pollTimes []time.Time
	tokenFn   func(n int, w http.ResponseWriter)
	refresh   func(w http.ResponseWriter)
	me        func(w http.ResponseWriter, r *http.Request)
	auth      []string // Authorization headers seen on /me
	signout   int
}

func jsonOut(w http.ResponseWriter, code int, v any) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func pendingResp(w http.ResponseWriter) {
	jsonOut(w, 400, map[string]any{"data": nil, "code": "AUTHORIZATION_PENDING", "message": "Waiting.", "metadata": map[string]any{}})
}

// meAs is what /me answers for someone with the role in the sign-in's workspace.
func meAs(role, name string) map[string]any {
	return map[string]any{"user_id": "usr1", "name": "Ann", "email": "a@b.c",
		"access": map[string]any{"role": role, "role_name": name, "permissions": []string{"projects.view"}, "projects": map[string]any{}}}
}

func newFake(t *testing.T) *fake {
	f := &fake{}
	f.tokenFn = func(n int, w http.ResponseWriter) { jsonOut(w, 200, map[string]any{"data": tokens("r1")}) }
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/auth/device/code", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.starts++
		n := f.starts
		f.mu.Unlock()
		jsonOut(w, 200, map[string]any{"data": map[string]any{
			"device_code": "dev" + string(rune('0'+n)), "user_code": "ABCD-" + string(rune('0'+n)),
			"verification_uri": "http://x/device", "verification_uri_complete": "http://x/device?c=" + string(rune('0'+n)),
			"interval": 1, "expires_in": 600}})
	})
	mux.HandleFunc("/v1/auth/device/token", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			DeviceCode string `json:"device_code"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		f.polls = append(f.polls, b.DeviceCode)
		f.pollTimes = append(f.pollTimes, time.Now())
		n, fn := len(f.polls), f.tokenFn
		f.mu.Unlock()
		fn(n, w)
	})
	mux.HandleFunc("/v1/auth/refresh", func(w http.ResponseWriter, r *http.Request) {
		if f.refresh != nil {
			f.refresh(w)
			return
		}
		jsonOut(w, 200, map[string]any{"data": tokens("r2")})
	})
	mux.HandleFunc("/v1/auth/signout", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.signout++
		f.mu.Unlock()
		jsonOut(w, 200, map[string]any{"data": map[string]any{}})
	})
	mux.HandleFunc("/v1/cloud/me", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		f.mu.Unlock()
		if f.me != nil {
			f.me(w, r)
			return
		}
		jsonOut(w, 200, map[string]any{"data": meAs("admin", "Admin")})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) client() api.Client { c, _ := api.New(f.srv.URL); return c }

func run(t *testing.T, f *fake, s creds.Store, o Options) (int, []map[string]any) {
	t.Helper()
	var so, se bytes.Buffer
	if o.Dir == "" {
		o.Dir = t.TempDir()
	}
	if o.Poll == 0 {
		o.Poll = 10 * time.Millisecond
	}
	o.NoBrowser = true
	code := Run(context.Background(), out.Printer{JSON: true, Out: &so, Err: &se}, f.client(), s, o)
	return code, lines(so.String())
}

func lines(s string) []map[string]any {
	var r []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		m := map[string]any{}
		if json.Unmarshal([]byte(l), &m) == nil && len(m) > 0 {
			r = append(r, m)
		}
	}
	return r
}

func TestLoginJSONPrintsLinkFirst(t *testing.T) {
	f := newFake(t)
	f.tokenFn = func(n int, w http.ResponseWriter) { jsonOut(w, 200, map[string]any{"data": tokens("r1")}) }
	_, ls := run(t, f, newMem(), Options{})
	first := ls[0]
	if first["status"] != "login_required" || first["code"] != "LOGIN_REQUIRED" ||
		first["message"] != "Open the link and allow this device." || first["action"] != "open_link" ||
		first["action_url"] != "http://x/device?c=1" || first["user_code"] != "ABCD-1" || first["expires_in"] != float64(600) {
		t.Fatalf("first line: %v", first)
	}
}

func TestLoginAgentReturnsAtOnce(t *testing.T) {
	f := newFake(t)
	dir := t.TempDir()
	code, ls := run(t, f, newMem(), Options{Agent: true, Dir: dir})
	if code != 2 || len(f.polls) != 0 || len(ls) != 1 || ls[0]["status"] != "login_required" {
		t.Fatalf("code=%d polls=%d out=%v", code, len(f.polls), ls)
	}
	fi, err := os.Stat(filepath.Join(dir, "pending.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("pending: %v %v", fi, err)
	}
}

func TestLoginResumesPending(t *testing.T) {
	f := newFake(t)
	dir, st := t.TempDir(), newMem()
	run(t, f, st, Options{Agent: true, Dir: dir})
	f.tokenFn = func(n int, w http.ResponseWriter) { pendingResp(w) }
	code, ls := run(t, f, st, Options{Agent: true, Dir: dir, Wait: 300 * time.Millisecond})
	if len(ls) != 1 {
		t.Fatalf("want one line: %v", ls)
	}
	if code != 2 || ls[len(ls)-1]["action_url"] != "http://x/device?c=1" || ls[len(ls)-1]["status"] != "login_required" {
		t.Fatalf("still pending: %d %v", code, ls)
	}
	f.tokenFn = func(n int, w http.ResponseWriter) { jsonOut(w, 200, map[string]any{"data": tokens("r1")}) }
	code, ls = run(t, f, st, Options{Agent: true, Dir: dir, Wait: time.Second})
	if len(ls) != 1 {
		t.Fatalf("want one line: %v", ls)
	}
	if code != 0 || ls[len(ls)-1]["status"] != "ok" {
		t.Fatalf("approved: %d %v", code, ls)
	}
	if f.starts != 1 {
		t.Fatalf("starts = %d", f.starts)
	}
	for _, p := range f.polls {
		if p != "dev1" {
			t.Fatalf("polled %q", p)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.json")); err == nil {
		t.Fatal("pending.json kept")
	}

	if c, _ := st.Load(api.Origin(f.srv.URL)); c.RefreshToken != "r1" {
		t.Fatalf("stored %+v", c)
	}
}

func TestLoginPoll429(t *testing.T) {
	f := newFake(t)
	f.tokenFn = func(n int, w http.ResponseWriter) {
		switch n {
		case 1:
			w.Header().Set("Retry-After", "2")
			jsonOut(w, 429, map[string]any{"data": nil, "code": "RATE_LIMITED", "message": "Slow down.", "metadata": map[string]any{}})
		default:
			jsonOut(w, 200, map[string]any{"data": tokens("r1")})
		}
	}
	code, _ := run(t, f, newMem(), Options{})
	if code != 0 || len(f.pollTimes) != 2 {
		t.Fatalf("code=%d polls=%d", code, len(f.pollTimes))
	}
	if d := f.pollTimes[1].Sub(f.pollTimes[0]); d < 2*time.Second {
		t.Fatalf("gap %v", d)
	}
}

func TestLoginSavesCredential(t *testing.T) {
	f := newFake(t)
	f.tokenFn = func(n int, w http.ResponseWriter) {
		if n == 1 {
			pendingResp(w)
			return
		}
		jsonOut(w, 200, map[string]any{"data": tokens("r1")})
	}
	st := newMem()
	code, ls := run(t, f, st, Options{})
	last := ls[len(ls)-1]
	if code != 0 || last["status"] != "ok" || last["role_cap"] != "developer" || last["user"] == nil || last["org"] == nil {
		t.Fatalf("%d %v", code, ls)
	}
	if !reflect.DeepEqual(last, map[string]any{"status": "ok", "role_cap": "developer", "user": map[string]any{"id": "usr1", "email": "a@b.c", "name": "Ann"}, "org": map[string]any{"id": "org1", "name": "Acme"}}) {
		t.Fatalf("unexpected output: %v", last)
	}
	if c, _ := st.Load(api.Origin(f.srv.URL)); c.RefreshToken != "r1" || c.OrgID != "org1" || c.AccessToken == "" {
		t.Fatalf("stored %+v", c)
	}
}

func TestLoginDenied(t *testing.T) {
	f := newFake(t)
	f.tokenFn = func(n int, w http.ResponseWriter) {
		jsonOut(w, 400, map[string]any{"data": nil, "code": "SIGN_IN_DENIED", "message": "Denied.", "metadata": map[string]any{}})
	}
	code, ls := run(t, f, newMem(), Options{})
	if code != 1 || ls[len(ls)-1]["code"] != "ACCESS_DENIED" {
		t.Fatalf("%d %v", code, ls)
	}
}

func TestLoginExpired(t *testing.T) {
	f := newFake(t)
	f.tokenFn = func(n int, w http.ResponseWriter) {
		jsonOut(w, 400, map[string]any{"data": nil, "code": "DEVICE_CODE_EXPIRED", "message": "Expired.", "metadata": map[string]any{}})
	}
	code, ls := run(t, f, newMem(), Options{})
	last := ls[len(ls)-1]
	if code != 2 || last["status"] != "login_required" {
		t.Fatalf("%d %v", code, ls)
	}
}

func TestLoginDeniedClearsPending(t *testing.T) {
	f := newFake(t)
	dir, st := t.TempDir(), newMem()
	run(t, f, st, Options{Agent: true, Dir: dir})
	f.tokenFn = func(n int, w http.ResponseWriter) {
		jsonOut(w, 400, map[string]any{"data": nil, "code": "SIGN_IN_DENIED", "message": "Denied.", "metadata": map[string]any{}})
	}
	code, _ := run(t, f, st, Options{Agent: true, Dir: dir, Wait: time.Second})
	if code != 1 {
		t.Fatal(code)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.json")); err == nil {
		t.Fatal("pending.json kept")
	}
}

// TestHelperLogin is the child process of TestLoginConcurrentStart.
func TestHelperLogin(t *testing.T) {
	if os.Getenv("DISPRA_HELPER") != "login" {
		t.Skip("helper")
	}
	c, _ := api.New(os.Getenv("HELPER_URL"))
	s, _ := creds.Open(os.Getenv("HELPER_DIR"), nil)
	Run(context.Background(), out.Printer{JSON: true}, c, s, Options{Agent: true, NoBrowser: true, Dir: os.Getenv("HELPER_DIR"), Wait: 200 * time.Millisecond, Poll: 20 * time.Millisecond})
}

func TestLoginConcurrentStart(t *testing.T) {
	f := newFake(t)
	f.mu.Lock()
	f.tokenFn = func(n int, w http.ResponseWriter) { pendingResp(w) }
	f.mu.Unlock()
	dir := t.TempDir()
	outs := make([][]byte, 2)
	var wg sync.WaitGroup
	for i := range outs {
		cmd := exec.Command(os.Args[0], "-test.run=TestHelperLogin")
		cmd.Env = append(os.Environ(), "DISPRA_HELPER=login", "HELPER_URL="+f.srv.URL, "HELPER_DIR="+dir)
		wg.Add(1)
		go func() {
			defer wg.Done()
			outs[i], _ = cmd.Output()
		}()
	}
	wg.Wait()
	if f.starts != 1 {
		t.Fatalf("starts = %d", f.starts)
	}
	for _, o := range outs {
		ls := lines(string(o))
		if len(ls) == 0 || ls[0]["user_code"] != "ABCD-1" {
			t.Fatalf("out: %s", o)
		}
	}
}

func whoami(t *testing.T, f *fake, s creds.Store) (int, []map[string]any) {
	var so, se bytes.Buffer
	code := Whoami(context.Background(), out.Printer{JSON: true, Out: &so, Err: &se}, f.client(), s)
	return code, lines(so.String())
}

func seed(f *fake, s creds.Store, exp time.Duration) {
	_ = s.Save(api.Origin(f.srv.URL), creds.Credential{RefreshToken: "r1", AccessToken: jwt("usr1", "viewer"), AccessExpiresAt: time.Now().Add(exp), OrgID: "org1"})
}

func TestWhoamiNoCredential(t *testing.T) {
	code, ls := whoami(t, newFake(t), newMem())
	if code != 2 || ls[0]["status"] != "login_required" {
		t.Fatalf("%d %v", code, ls)
	}
}

func TestWhoamiRefreshFails(t *testing.T) {
	f := newFake(t)
	f.refresh = func(w http.ResponseWriter) {
		jsonOut(w, 401, map[string]any{"data": nil, "code": "AUTH_REQUIRED", "message": "Sign in.", "metadata": map[string]any{}})
	}
	st := newMem()
	seed(f, st, -time.Hour)
	code, ls := whoami(t, f, st)
	if code != 2 || ls[0]["status"] != "login_required" {
		t.Fatalf("%d %v", code, ls)
	}
	if _, err := st.Load(api.Origin(f.srv.URL)); err == nil {
		t.Fatal("credential kept")
	}
}

func TestWhoamiAsksServer(t *testing.T) {
	f := newFake(t)
	st := newMem()
	seed(f, st, time.Hour) // fresh cache, still calls the server
	rejected := true
	f.me = func(w http.ResponseWriter, r *http.Request) {
		if rejected {
			rejected = false
			jsonOut(w, 401, map[string]any{"data": nil, "code": "AUTH_REQUIRED", "message": "Sign in.", "metadata": map[string]any{}})
			return
		}
		jsonOut(w, 200, map[string]any{"data": meAs("rol_1", "Release manager")})
	}
	code, ls := whoami(t, f, st)
	if code != 0 || len(f.auth) != 2 {
		t.Fatalf("%d %v auth=%v", code, ls, f.auth)
	}
	r := ls[0]
	// refreshed token carries rcap developer; a custom role is a member's
	if a := r["access"].(map[string]any); a["role_name"] != "Release manager" || a["permissions"].([]any)[0] != "projects.view" {
		t.Fatalf("%v", r)
	}
	if r["org_role"] != "member" || r["role_cap"] != "developer" || r["effective_role"] != "developer" {
		t.Fatalf("%v", r)
	}

	// 401 then refresh 401 -> login_required
	f2 := newFake(t)
	st2 := newMem()
	seed(f2, st2, time.Hour)
	f2.me = func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 401, map[string]any{"data": nil, "code": "AUTH_REQUIRED", "message": "Sign in.", "metadata": map[string]any{}})
	}
	f2.refresh = func(w http.ResponseWriter) {
		jsonOut(w, 401, map[string]any{"data": nil, "code": "AUTH_REQUIRED", "message": "Sign in.", "metadata": map[string]any{}})
	}
	code, ls = whoami(t, f2, st2)
	if code != 2 || ls[0]["status"] != "login_required" {
		t.Fatalf("%d %v", code, ls)
	}
}

func TestCredentialBoundToOrigin(t *testing.T) {
	a, b := newFake(t), newFake(t)
	st := newMem()
	seed(a, st, time.Hour)
	code, ls := whoami(t, b, st)
	if code != 2 || ls[0]["status"] != "login_required" || len(b.auth) != 0 {
		t.Fatalf("%d %v auth=%v", code, ls, b.auth)
	}
}

func TestLogoutOffline(t *testing.T) {
	f := newFake(t)
	st := newMem()
	seed(f, st, time.Hour)
	f.srv.Close()
	var so, se bytes.Buffer
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "pending.json"), []byte("{}"), 0o600)
	code := Logout(context.Background(), out.Printer{JSON: true, Out: &so, Err: &se}, f.client(), st, dir)
	ls := lines(so.String())
	if code != 0 || ls[0]["status"] != "ok" || ls[0]["revoked"] != false || !strings.Contains(ls[0]["message"].(string), "dashboard") {
		t.Fatalf("%d %v", code, ls)
	}
	if _, err := st.Load(api.Origin(f.srv.URL)); err == nil {
		t.Fatal("credential kept")
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.json")); err == nil {
		t.Fatal("pending kept")
	}
}

func TestLogoutOnline(t *testing.T) {
	f := newFake(t)
	st := newMem()
	seed(f, st, time.Hour)
	var so bytes.Buffer
	code := Logout(context.Background(), out.Printer{JSON: true, Out: &so}, f.client(), st, t.TempDir())
	if ls := lines(so.String()); code != 0 || ls[0]["revoked"] != true || f.signout != 1 {
		t.Fatalf("%d %v", code, ls)
	}
}

func TestLoginBrowserOpenedInJSONTerminalRun(t *testing.T) {
	var opened []string
	old := openBrowser
	openBrowser = func(u string) error { opened = append(opened, u); return nil }
	defer func() { openBrowser = old }()
	f := newFake(t)
	var so bytes.Buffer
	Run(context.Background(), out.Printer{JSON: true, Out: &so}, f.client(), newMem(), Options{Dir: t.TempDir(), Poll: 10 * time.Millisecond})
	if len(opened) != 1 || opened[0] != "http://x/device?c=1" {
		t.Fatalf("opened %v", opened)
	}
	opened = nil
	Run(context.Background(), out.Printer{JSON: true, Out: &so}, f.client(), newMem(), Options{Dir: t.TempDir(), Poll: 10 * time.Millisecond, NoBrowser: true})
	if len(opened) != 0 {
		t.Fatalf("opened despite --no-browser: %v", opened)
	}
}

type failSave struct{ *memStore }

func (failSave) Save(string, creds.Credential) error { return creds.ErrKeychainUnavailable }

func TestLoginSaveFailureClearsPending(t *testing.T) {
	f := newFake(t)
	dir := t.TempDir()
	code, ls := run(t, f, failSave{newMem()}, Options{Agent: true, Dir: dir})
	if code != 2 {
		t.Fatal(code, ls)
	}
	code, ls = run(t, f, failSave{newMem()}, Options{Agent: true, Dir: dir, Wait: time.Second})
	if code != 1 || ls[len(ls)-1]["code"] != "KEYCHAIN_UNAVAILABLE" {
		t.Fatalf("%d %v", code, ls)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.json")); err == nil {
		t.Fatal("pending.json kept")
	}
	run(t, f, newMem(), Options{Agent: true, Dir: dir})
	if f.starts != 2 {
		t.Fatalf("starts = %d, want a fresh grant", f.starts)
	}
}

func TestLoginWaitOutlastsGrant(t *testing.T) {
	f := newFake(t)
	f.tokenFn = func(n int, w http.ResponseWriter) { pendingResp(w) }
	dir, st := t.TempDir(), newMem()
	b, _ := json.Marshal(pending{Origin: api.Origin(f.srv.URL), DeviceCode: "dev9", UserCode: "X", Link: "http://x/dead",
		ExpiresAt: time.Now().Add(300 * time.Millisecond), Interval: 1})
	_ = os.WriteFile(filepath.Join(dir, "pending.json"), b, 0o600)
	code, ls := run(t, f, st, Options{Agent: true, Dir: dir, Wait: 5 * time.Second})
	if code != 2 || len(ls) != 1 || ls[0]["status"] != "login_required" || ls[0]["action_url"] == "http://x/dead" {
		t.Fatalf("%d %v", code, ls)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.json")); err == nil {
		t.Fatal("pending.json kept")
	}
}

func TestWhoamiOrgRolesAndCaps(t *testing.T) {
	for _, role := range []string{"owner", "member"} {
		for _, cap := range []string{"viewer", "developer", "admin", "unknown", ""} {
			t.Run(role+"/"+cap, func(t *testing.T) {
				f := newFake(t)
				st := newMem()
				seed(f, st, time.Hour)
				cr, _ := st.Load(api.Origin(f.srv.URL))
				cr.AccessToken = jwt("usr1", cap)
				_ = st.Save(api.Origin(f.srv.URL), cr)
				f.me = func(w http.ResponseWriter, r *http.Request) {
					jsonOut(w, 200, map[string]any{"data": meAs(role, "")})
				}
				code, result := whoami(t, f, st)
				want := cap
				if want == "unknown" || want == "" {
					want = "viewer"
				}
				if code != 0 || result[0]["effective_role"] != want {
					t.Fatalf("%d %v", code, result)
				}
			})
		}
	}
}

func TestWhoamiPrintsTheRole(t *testing.T) {
	f, st := newFake(t), newMem()
	seed(f, st, time.Hour)
	f.me = func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"data": meAs("rol_1", "Release manager")})
	}
	var so, se bytes.Buffer
	if code := Whoami(context.Background(), out.Printer{Out: &so, Err: &se}, f.client(), st); code != 0 || !strings.Contains(so.String(), "Release manager") {
		t.Fatalf("%d %s%s", code, so.String(), se.String())
	}
	// the workspace is told by its identifier, in the card and in --json, which keeps the id too
	f.me = func(w http.ResponseWriter, r *http.Request) {
		m := meAs("rol_1", "Release manager")
		m["org_identifier"] = "acme"
		jsonOut(w, 200, map[string]any{"data": m})
	}
	cr, _ := st.Load(api.Origin(f.srv.URL))
	so.Reset()
	if code := Whoami(context.Background(), out.Printer{Out: &so, Err: &se}, f.client(), st); code != 0 || !strings.Contains(so.String(), "Workspace ID    acme\n") || cr.OrgID == "" || strings.Contains(so.String(), cr.OrgID) {
		t.Fatalf("%d %s%s", code, so.String(), se.String())
	}
	if _, ls := whoami(t, f, st); ls[0]["org"].(map[string]any)["identifier"] != "acme" || ls[0]["org"].(map[string]any)["id"] != cr.OrgID {
		t.Fatalf("%v", ls)
	}
	// someone who left the workspace: /me has no access
	f.me = func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"data": map[string]any{"user_id": "usr1", "name": "Ann"}})
	}
	if code, ls := whoami(t, f, st); code == 0 || ls[0]["code"] != "MEMBER_NOT_FOUND" && ls[0]["code"] != "member_not_found" {
		t.Fatalf("%d %v", code, ls)
	}
}

func TestLogoutWaitsForRefreshLock(t *testing.T) {
	f := newFake(t)
	st := newMem()
	seed(f, st, time.Hour)
	dir := t.TempDir()
	unlock, err := creds.LockDir(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	var output bytes.Buffer
	if code := Logout(ctx, out.Printer{JSON: true, Out: &output}, f.client(), st, dir); code == 0 {
		t.Fatalf("logout succeeded while locked: %s", output.String())
	}
	if _, err := st.Load(api.Origin(f.srv.URL)); err != nil {
		t.Fatalf("credential removed while locked: %v", err)
	}
}

func TestPerson(t *testing.T) {
	for want, u := range map[string]map[string]any{
		"Ann (ann)": {"name": "Ann", "username": "ann", "email": "a@b.c"},
		"Ann":       {"name": "Ann", "email": "a@b.c"},
		"ann":       {"username": "ann", "email": "a@b.c"},
		"a@b.c":     {"email": "a@b.c"},
	} {
		if got := person(u); got != want {
			t.Errorf("person(%v) = %q, want %q", u, got, want)
		}
	}
}
