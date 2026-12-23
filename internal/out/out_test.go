package out

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestRefuseExitCodes(t *testing.T) {
	for status, want := range map[string]int{"action_required": 2, "login_required": 2, "refused": 1} {
		p := Printer{JSON: true, Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
		if got := p.Refuse(Refusal{Status: status, Code: "c", Message: "m"}); got != want {
			t.Errorf("%s: got %d want %d", status, got, want)
		}
	}
}

func TestRefuseJSONShape(t *testing.T) {
	var o, e bytes.Buffer
	p := Printer{JSON: true, Out: &o, Err: &e}
	p.Refuse(Refusal{Status: "login_required", Code: "not_logged_in", Message: "m", Action: "a", ActionURL: "https://x/y",
		Extra: map[string]any{"user_code": "ABCD", "expires_in": 600}})
	if e.Len() != 0 {
		t.Errorf("stderr not empty: %q", e.String())
	}
	if strings.Count(o.String(), "\n") != 1 {
		t.Fatalf("want one line, got %q", o.String())
	}
	var m map[string]any
	if err := json.Unmarshal(o.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"status", "code", "message", "action", "action_url", "user_code", "expires_in"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing key %s", k)
		}
	}
	if len(m) != 7 {
		t.Errorf("unexpected keys: %v", m)
	}
}

func TestInfoGoesToStderr(t *testing.T) {
	var o, e bytes.Buffer
	p := Printer{JSON: true, Out: &o, Err: &e}
	p.Info("hi %d", 1)
	if o.Len() != 0 || e.String() != "hi 1\n" {
		t.Errorf("out=%q err=%q", o.String(), e.String())
	}
}

func TestRefuseAlwaysEmitsAllKeys(t *testing.T) {
	var o bytes.Buffer
	Printer{JSON: true, Out: &o}.Refuse(Refusal{Status: "refused", Code: "c", Message: "m", Extra: map[string]any{"status": "x"}})
	var m map[string]any
	if err := json.Unmarshal(o.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if v, ok := m["action_url"]; !ok || v != "" {
		t.Errorf("action_url: %v", m)
	}
	if v, ok := m["action"]; !ok || v != "" || len(m) != 5 || m["status"] != "refused" {
		t.Errorf("shape: %v", m)
	}
}

func TestRefuseShowsTheAPICode(t *testing.T) {
	var e bytes.Buffer
	p := Printer{Err: &e}
	p.Refuse(Refusal{Status: "refused", Code: "SERVICE_NOT_FOUND", Message: "We couldn't find that.", ShowCode: true})
	if e.String() != "We couldn't find that. (SERVICE_NOT_FOUND)\n" {
		t.Errorf("%q", e.String())
	}
	e.Reset()
	p.Refuse(Refusal{Status: "refused", Code: "cancelled", Message: "Nothing changed."})
	if e.String() != "Nothing changed.\n" {
		t.Errorf("our own refusals say no code: %q", e.String())
	}
}
