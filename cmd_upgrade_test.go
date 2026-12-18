package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/api"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

func TestNewerThan(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0.2.9", "0.2.8", true}, {"0.2.8", "0.2.8", false}, {"0.10.0", "0.9.9", true}, {"0.2.8", "0.2.9", false},
		{"0.3.0", "0.3.0-rc1", true}, {"0.2.9", "dev", false}, {"junk", "0.1.0", false}} {
		if got := newerThan(c.a, c.b); got != c.want {
			t.Errorf("newerThan(%q,%q)=%v", c.a, c.b, got)
		}
	}
}

func TestIsHomebrew(t *testing.T) {
	if !isHomebrew("/opt/homebrew/Cellar/dcloud/0.2.8/bin/dcloud") || !isHomebrew("/usr/local/Cellar/dcloud/0.2.8/bin/dcloud") ||
		!isHomebrew("/home/linuxbrew/.linuxbrew/bin/dcloud") || isHomebrew("/usr/local/bin/dcloud") {
		t.Error("homebrew detection")
	}
}

func tarGz(t *testing.T, name string, body []byte) []byte {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, f := range []struct {
		n string
		b []byte
	}{{"README.md", []byte("hi")}, {name, body}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.n, Mode: 0o755, Size: int64(len(f.b)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write(f.b)
	}
	tw.Close()
	gz.Close()
	return b.Bytes()
}

// a fake release site: /latest redirects to tag v9.9.9; /download/v9.9.9/ serves checksums.txt and the archive.
func fakeReleases(t *testing.T, arc []byte, sum string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			http.Redirect(w, r, "/tag/v9.9.9", http.StatusFound)
		case "/download/v9.9.9/checksums.txt":
			fmt.Fprintf(w, "%s  %s\nabc  other.tar.gz\n", sum, archiveName())
		case "/download/v9.9.9/" + archiveName():
			w.Write(arc)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchReleaseChecksAndExtracts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("tar.gz path")
	}
	arc := tarGz(t, "dcloud", []byte("NEWBINARY"))
	s := sha256.Sum256(arc)
	srv := fakeReleases(t, arc, hex.EncodeToString(s[:]))
	old := releaseBase
	releaseBase = srv.URL
	defer func() { releaseBase = old }()
	if v, err := latestRelease(context.Background()); err != nil || v != "9.9.9" {
		t.Fatalf("latest %q %v", v, err)
	}
	bin, err := fetchRelease(context.Background(), "9.9.9")
	if err != nil || string(bin) != "NEWBINARY" {
		t.Fatalf("fetch %q %v", bin, err)
	}
	if _, err := fetchRelease(context.Background(), "1.0.0"); err == nil {
		t.Error("a missing version must fail")
	}
	bad := fakeReleases(t, arc, strings.Repeat("0", 64))
	releaseBase = bad.URL
	if _, err := fetchRelease(context.Background(), "9.9.9"); err == nil || !strings.Contains(err.Error(), "checksums") {
		t.Errorf("a checksum mismatch must fail: %v", err)
	}
}

func TestReplaceExecutable(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "dcloud")
	os.WriteFile(exe, []byte("OLD"), 0o755)
	if err := replaceExecutable(exe, []byte("NEW")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(exe)
	st, _ := os.Stat(exe)
	ents, _ := os.ReadDir(dir)
	if string(b) != "NEW" || st.Mode().Perm()&0o100 == 0 || len(ents) != 1 {
		t.Errorf("got %q mode %v, %d files", b, st.Mode(), len(ents))
	}
}

func TestUpdateNotice(t *testing.T) {
	dir := t.TempDir()
	oldPath, oldVer := updateCheckPath, version
	updateCheckPath = func() string { return filepath.Join(dir, "update-check.json") }
	version = "0.2.8"
	defer func() { updateCheckPath, version = oldPath, oldVer }()
	os.WriteFile(updateCheckPath(), []byte(fmt.Sprintf(`{"checked_at":%q,"latest":"0.2.9"}`, time.Now().UTC().Format(time.RFC3339))), 0o600)
	env := Env{Getenv: func(string) string { return "" }}
	var w bytes.Buffer
	updateNotice(env, "status", &w)()
	if !strings.Contains(w.String(), "dcloud 0.2.9 is available (you have 0.2.8): run dcloud upgrade") {
		t.Errorf("notice %q", w.String())
	}
	for _, e := range []Env{{Common: Common{JSON: true}, Getenv: env.Getenv}, {AgentMode: true, Getenv: env.Getenv},
		{Getenv: func(k string) string {
			if k == "DCLOUD_NO_UPDATE_CHECK" {
				return "1"
			}
			return ""
		}}} {
		w.Reset()
		updateNotice(e, "status", &w)()
		if w.Len() != 0 {
			t.Errorf("no notice expected: %q", w.String())
		}
	}
	w.Reset()
	updateNotice(env, "upgrade", &w)()
	if w.Len() != 0 {
		t.Error("upgrade itself shows no notice")
	}
}

func TestUpgradeCheckJSON(t *testing.T) {
	srv := fakeReleases(t, nil, "")
	old, oldVer, oldPath := releaseBase, version, updateCheckPath
	releaseBase, version = srv.URL, "0.2.8"
	dir := t.TempDir()
	updateCheckPath = func() string { return filepath.Join(dir, "u.json") }
	defer func() { releaseBase, version, updateCheckPath = old, oldVer, oldPath }()
	var o, e bytes.Buffer
	env := Env{Common: Common{JSON: true}, Getenv: func(string) string { return "" }}
	env.P = out.Printer{JSON: true, Out: &o, Err: &e}
	if code := cmdUpgrade(env, nil, true); code != 0 {
		t.Fatalf("exit %d %s", code, e.String())
	}
	if strings.TrimSpace(o.String()) != `{"current":"0.2.8","latest":"9.9.9","update_available":true}` {
		t.Errorf("got %s", o.String())
	}
	if u := loadUpdateCheck(); u.Latest != "9.9.9" {
		t.Errorf("check not remembered: %+v", u)
	}
	o.Reset()
	if code := cmdUpgrade(env, []string{"nope"}, false); code != 1 || !strings.Contains(o.String(), "INVALID_VERSION") {
		t.Errorf("bad version: %d %s", code, o.String())
	}
}

func TestRunHeadersAndDebugLine(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("X-Request-Id", "req123")
		w.WriteHeader(500)
		w.Write([]byte(`{"data":null,"code":"INTERNAL_ERROR","message":"boom","metadata":{}}`))
	}))
	defer srv.Close()
	var dbg bytes.Buffer
	env := Env{RunHeader: newRunHeader("status"), Debug: &dbg, AgentName: "none"}
	c, _ := apiNew(srv.URL)
	c = env.withRun(c)
	err := c.Do(context.Background(), "GET", "/v1/cloud/projects?search=secret", nil, nil, "tok")
	if got.Get("X-Trace-Id") == "" || len(got.Get("X-Trace-Id")) != 32 || !strings.HasPrefix(got.Get("X-Flow"), "cli.status:") {
		t.Errorf("run headers: trace %q flow %q", got.Get("X-Trace-Id"), got.Get("X-Flow"))
	}
	if ae, ok := err.(interface{ Error() string }); !ok || !strings.Contains(ae.Error(), "boom") {
		t.Fatalf("err %v", err)
	}
	line := dbg.String()
	if !strings.Contains(line, "GET /v1/cloud/projects -> 500") || !strings.Contains(line, "request_id=req123") || strings.Contains(line, "secret") || strings.Contains(line, "tok") {
		t.Errorf("debug line %q", line)
	}
}

func apiNew(u string) (apiClient, error) { return api.New(u) }

type apiClient = api.Client
