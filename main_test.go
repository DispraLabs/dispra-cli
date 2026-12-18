package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestFlagsAfterSubcommand(t *testing.T) {
	for _, args := range [][]string{{"version", "--json"}, {"--json", "version"}} {
		var o, e bytes.Buffer
		if code := run(args, &o, &e); code != 0 {
			t.Fatalf("%v: exit %d", args, code)
		}
		if strings.TrimSpace(o.String()) != `{"version":"dev"}` {
			t.Errorf("%v: stdout %q", args, o.String())
		}
	}
}

func TestDevNullIsNotTTY(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if isTTY(f) {
		t.Error("/dev/null reported as terminal")
	}
}

func TestUsageErrors(t *testing.T) {
	var o, e bytes.Buffer
	if code := run([]string{"--json", "--bogus", "version"}, &o, &e); code != 1 || !strings.Contains(o.String(), `"code":"USAGE"`) {
		t.Errorf("code=%d out=%q", code, o.String())
	}
	if code := run([]string{"version", "-h"}, &bytes.Buffer{}, &bytes.Buffer{}); code != 0 {
		t.Errorf("-h exit %d", code)
	}
}

func TestVersion(t *testing.T) {
	version = "1.2.3"
	defer func() { version = "dev" }()
	for _, args := range [][]string{{"--version"}, {"version"}} {
		var o, e bytes.Buffer
		if code := runWith(args, &o, &e, strings.NewReader(""), func(string) string { return "" }, false); code != 0 || o.String() != "dcloud 1.2.3\n" {
			t.Fatalf("%v: code %d out %q err %q", args, code, o.String(), e.String())
		}
	}
	var o, e bytes.Buffer
	if runWith([]string{"--json", "--version"}, &o, &e, strings.NewReader(""), func(string) string { return "" }, false); !strings.Contains(o.String(), `"version":"1.2.3"`) {
		t.Fatalf("json: %q", o.String())
	}
}
