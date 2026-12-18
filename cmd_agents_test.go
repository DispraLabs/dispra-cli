package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DispraLabs/dispra-cli/internal/link"
)

// agentsRun runs dcloud with no sign-in in dir (a repository root: it has .git).
func agentsRun(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	t.Chdir(dir)
	var o, e bytes.Buffer
	code := runWith(args, &o, &e, strings.NewReader(""), func(string) string { return "" }, false)
	return code, o.String(), e.String()
}

func repoDir(t *testing.T) string {
	d := t.TempDir()
	if err := os.Mkdir(filepath.Join(d, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAgentsWritesAndReplacesTheBlock(t *testing.T) {
	d := repoDir(t)
	mine := "# My project\n\nRun `make test` before committing.\n"
	if err := os.WriteFile(filepath.Join(d, "AGENTS.md"), []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(d, "web", "src")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := agentsRun(t, sub, "agents", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	var res struct {
		Status string              `json:"status"`
		Files  []map[string]string `json:"files"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Status != "ok" || len(res.Files) != 1 || res.Files[0]["action"] != "updated" {
		t.Fatalf("result %q (%v)", out, err)
	}
	got := read(t, filepath.Join(d, "AGENTS.md")) // at the repository root, not the working folder
	if !strings.HasPrefix(got, mine+"\n"+agentsStart+"\n") || !strings.HasSuffix(got, agentsEnd+"\n") {
		t.Fatalf("AGENTS.md:\n%s", got)
	}
	for _, want := range []string{"--json", "action_url", "dcloud deploy <service> --wait --json", "--build <dep_...>", "dcloud plan --json", "production", "https://docs.dispralabs.com/llms.txt", "https://docs.dispralabs.com", "Not linked yet"} {
		if !strings.Contains(got, want) {
			t.Errorf("block lacks %q", want)
		}
	}
	if _, err := os.Stat(filepath.Join(d, "CLAUDE.md")); err == nil {
		t.Error("CLAUDE.md written without --claude or an existing one")
	}

	// a second run: unchanged; then edits around the block survive a run that changes it
	if code, out, _ := agentsRun(t, d, "agents", "--json"); code != 0 || !strings.Contains(out, `"action":"unchanged"`) {
		t.Fatalf("second run %d %q", code, out)
	}
	edited := strings.Replace(read(t, filepath.Join(d, "AGENTS.md")), "Use `dcloud`", "Use an old dcloud", 1) + "\n## After\n\nkept\n"
	if err := os.WriteFile(filepath.Join(d, "AGENTS.md"), []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := agentsRun(t, d, "agents", "--json"); code != 0 || !strings.Contains(out, `"action":"updated"`) {
		t.Fatalf("third run %d %q", code, out)
	}
	got = read(t, filepath.Join(d, "AGENTS.md"))
	if strings.Count(got, agentsStart) != 1 || strings.Contains(got, "old dcloud") || !strings.HasPrefix(got, mine) || !strings.HasSuffix(got, "\n## After\n\nkept\n") {
		t.Fatalf("after replace:\n%s", got)
	}
}

func TestAgentsClaudeMD(t *testing.T) {
	// an existing CLAUDE.md gets an @AGENTS.md import, once
	d := repoDir(t)
	if err := os.WriteFile(filepath.Join(d, "CLAUDE.md"), []byte("Be brief."), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if code, _, errOut := agentsRun(t, d, "agents"); code != 0 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
	}
	if got := read(t, filepath.Join(d, "CLAUDE.md")); got != "Be brief.\n\n"+agentsStart+"\n@AGENTS.md\n"+agentsEnd+"\n" {
		t.Fatalf("CLAUDE.md %q", got)
	}

	// one that imports AGENTS.md already is left alone
	d = repoDir(t)
	if err := os.WriteFile(filepath.Join(d, "CLAUDE.md"), []byte("@AGENTS.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := agentsRun(t, d, "agents", "--json"); code != 0 || strings.Count(out, `"action":"unchanged"`) != 1 {
		t.Fatalf("%d %q", code, out)
	}
	if got := read(t, filepath.Join(d, "CLAUDE.md")); got != "@AGENTS.md\n" {
		t.Fatalf("CLAUDE.md changed: %q", got)
	}

	// --claude makes one
	d = repoDir(t)
	if code, _, _ := agentsRun(t, d, "agents", "--claude"); code != 0 {
		t.Fatal("exit")
	}
	if got := read(t, filepath.Join(d, "CLAUDE.md")); !strings.Contains(got, "@AGENTS.md") {
		t.Fatalf("CLAUDE.md %q", got)
	}
}

func TestAgentsPrintNamesTheLink(t *testing.T) {
	d := repoDir(t)
	if err := link.Save(d, link.Link{Project: "prj_1", ProjectName: "Shop", Environment: "env_2", EnvironmentName: "staging"}); err != nil {
		t.Fatal(err)
	}
	code, out, _ := agentsRun(t, d, "agents", "--print")
	if code != 0 || !strings.HasPrefix(out, agentsStart) || !strings.Contains(out, "project Shop (prj_1), environment staging (env_2)") {
		t.Fatalf("%d %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(d, "AGENTS.md")); err == nil {
		t.Error("--print wrote AGENTS.md")
	}
	code, out, _ = agentsRun(t, d, "agents", "--print", "--json")
	var res map[string]string
	if err := json.Unmarshal([]byte(out), &res); code != 0 || err != nil || !strings.Contains(res["block"], "prj_1") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestAgentsRefusesABrokenBlock(t *testing.T) {
	d := repoDir(t)
	broken := "x\n" + agentsStart + "\nhalf\n"
	if err := os.WriteFile(filepath.Join(d, "AGENTS.md"), []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ := agentsRun(t, d, "agents", "--json")
	if code != 1 || !strings.Contains(out, `"code":"WRITE_FAILED"`) {
		t.Fatalf("%d %q", code, out)
	}
	if read(t, filepath.Join(d, "AGENTS.md")) != broken {
		t.Error("broken file changed")
	}
}
