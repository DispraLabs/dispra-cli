package dconfig

import (
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	for _, ok := range []string{"services: {}\n", "version: 1\nservices: {}\n", "version: \"1\"\nservices: {}\n", "version: 1.0\nservices: {}\n", "version: \"1.0\"\nservices: {}\n", "version:\nservices: {}\n"} {
		if _, err := Parse([]byte(ok)); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for text, want := range map[string]string{
		"version: 2\napps: {}\n":     "Upgrade dcloud: dcloud upgrade", // not that apps is unknown
		"version: 0\nservices: {}\n": "no version 0 of the file: write version: 1",
		"version: \"3.8\"\n":         "no version 3.8 of the file: write version: 1",
		"version: 1\napps: {}\n":     "apps",
	} {
		if _, err := Parse([]byte(text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestVersionIsWritten(t *testing.T) {
	cfg := map[string]any{"project": "prj_1", "services": map[string]any{}}
	y, err := ToYAML(cfg)
	if err != nil || !strings.Contains(string(y), "\nversion: 1\nproject: prj_1\n") {
		t.Errorf("export: %v\n%s", err, y)
	}
	if _, err := Parse(y); err != nil {
		t.Errorf("the export doesn't read: %v", err)
	}
	if cfg["version"] != nil {
		t.Error("ToYAML changed its argument")
	}
	for in, want := range map[string]string{
		"# ours\nservices: {}\n":             "# ours\nversion: 1\nproject: prj_1\nenvironment: staging\nservices: {}\n",
		"# ours\nversion: 1\nservices: {}\n": "# ours\nversion: 1\nproject: prj_1\nenvironment: staging\nservices: {}\n",
	} {
		if got, err := AddTarget([]byte(in), "prj_1", "", "staging"); err != nil || string(got) != want {
			t.Errorf("%q: %v\n%s", in, err, got)
		}
	}
}
