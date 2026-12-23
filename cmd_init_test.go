package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func initIn(t *testing.T, dir string, tty bool, stdin string, args ...string) (int, string, string, string) {
	t.Helper()
	keyring.MockInit() // signed out, whoever runs the tests
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("HOME", home)
	t.Chdir(dir)
	var o, e bytes.Buffer
	code := runWith(append([]string{"init"}, args...), &o, &e, strings.NewReader(stdin), func(string) string { return "" }, tty)
	b, _ := os.ReadFile(filepath.Join(dir, "dcloud.yaml"))
	return code, o.String(), e.String(), string(b)
}

func gitRepo(t *testing.T, origin, branch string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range [][]string{{"init", "-q"}, {"checkout", "-q", "-b", branch}, {"remote", "add", "origin", origin}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, a...)...).CombinedOutput(); err != nil {
			t.Skipf("git %v: %s", a, out)
		}
	}
	return dir
}

func TestInitFromGitHub(t *testing.T) {
	dir := gitRepo(t, "git@github.com:acme/Shop.API.git", "release")
	_ = os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM node\nEXPOSE 3000/tcp\n"), 0o644)
	code, _, e, file := initIn(t, dir, true, "n\n\n\n")
	if code != 0 || !strings.Contains(file, "  shop-api:\n    source: { repo: acme/Shop.API, branch: release }\n    start: { port: 3000 }\n") {
		t.Fatalf("exit %d\n%s\n%s", code, file, e)
	}
	if !strings.Contains(e, "dcloud login\n  dcloud init\n") || strings.Contains(file, "project:") || !strings.Contains(e, "dcloud deploy") {
		t.Errorf("next steps: %s", e)
	}
	if code, o, _, again := initIn(t, dir, false, "", "--json"); code != 2 || jsonLines(t, o)[0]["code"] != "LOGIN_REQUIRED" || again != file {
		t.Fatalf("adding the project signed out: %d %s", code, o)
	}
	file = "project: prj_1\n" + file
	write(t, filepath.Join(dir, "dcloud.yaml"), file)
	// never over a file that is there, nor beside one of the same repository
	code, o, _, again := initIn(t, dir, false, "", "--json")
	if code != 1 || jsonLines(t, o)[0]["code"] != "FILE_EXISTS" || again != file {
		t.Fatalf("again: %d %s", code, o)
	}
	sub := filepath.Join(dir, "apps", "api")
	_ = os.MkdirAll(sub, 0o755)
	if code, _, _, _ = initIn(t, sub, false, "", "--json"); code != 1 {
		t.Fatal("a second file in the same repository")
	}
	_ = os.Remove(filepath.Join(dir, "dcloud.yaml"))
	if code, _, _, file = initIn(t, sub, false, "", "--json"); code != 0 || !strings.Contains(file, "  api:\n    source: { repo: acme/Shop.API, branch: release, root_dir: apps/api }") {
		t.Fatalf("a folder of a monorepo: %d %s", code, file)
	}
}

func TestInitAnswersAndFlags(t *testing.T) {
	dir := gitRepo(t, "https://github.com/acme/web", "1.0")
	if code, _, _, file := initIn(t, dir, true, "n\nfront\n4000\n"); code != 0 || !strings.Contains(file, "  front:\n    source: { repo: acme/web, branch: \"1.0\" }\n    start: { port: 4000 }") {
		t.Fatalf("%d %s", code, file)
	}
	for _, args := range [][]string{{"--port", "70000"}, {"--name", "a b"}, {"--branch", "a b"}} {
		dir := gitRepo(t, "https://github.com/acme/web", "main")
		if code, _, _, file := initIn(t, dir, false, "", append(args, "--json")...); code != 1 || file != "" {
			t.Errorf("%v: %d %s", args, code, file)
		}
	}
}

func TestInitWithoutGitHub(t *testing.T) {
	for _, dir := range []string{t.TempDir(), gitRepo(t, "https://gitlab.com/acme/web", "main")} {
		code, o, _, file := initIn(t, dir, false, "", "--json", "--name", "web")
		if l := jsonLines(t, o); code != 0 || l[0]["source"] != "upload" || !strings.Contains(file, "source: { path: . }") {
			t.Fatalf("%d %s", code, file)
		}
	}
	if code, _, _, file := initIn(t, gitRepo(t, "https://github.com/acme/web", "main"), false, "", "--json", "--upload"); code != 0 || strings.Contains(file, "repo") {
		t.Fatalf("--upload: %d %s", code, file)
	}
}
