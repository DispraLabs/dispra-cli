package out

import (
	"bytes"
	"strings"
	"testing"
)

var tty = Look{Fancy: true, Color: true, Width: 80}

func TestPlainHasNoEscapes(t *testing.T) {
	var o, e bytes.Buffer
	p := Printer{Out: &o, Err: &e}
	p.Done("Created %s.\n> Attach it: dcloud volume attach data api /data", "data")
	p.Card("Shop", []Field{{Name: "ID", Value: "prj_1"}, {Name: "Description"}, {Name: "Status", Value: "active"}})
	p.Table([]string{"SERVICE", "STATE"}, [][]string{{"api", "rolled_back"}})
	if want := "Created data.\n  Attach it: dcloud volume attach data api /data\n"; e.String() != want {
		t.Errorf("err %q", e.String())
	}
	if want := "Shop\n  ID      prj_1\n  Status  active\nSERVICE  STATE\napi      rolled back\n"; o.String() != want {
		t.Errorf("out %q", o.String())
	}
}

func TestStateAndNoColor(t *testing.T) {
	for s, want := range map[string]string{"live": "\x1b[32m● live\x1b[0m", "failed": "\x1b[31m● failed\x1b[0m", "building": "\x1b[33m● building\x1b[0m", "-": "-"} {
		if got := tty.State(s); got != want {
			t.Errorf("%s: %q", s, got)
		}
	}
	if got := (Look{Fancy: true}).State("live"); got != "● live" {
		t.Errorf("NO_COLOR keeps the symbol and drops the colour: %q", got)
	}
}

// A wide table on a narrow terminal is a card per row; the same table fits a wide one.
func TestTableFolds(t *testing.T) {
	head, rows := []string{"SERVICE", "LAST USED", "ID"}, [][]string{{"api", strings.Repeat("x", 40), "svc_1"}, {"web", "-", "svc_2"}}
	if got := (Look{Fancy: true, Width: 40}).Table(head, rows); got != "api\n  Last used  "+strings.Repeat("x", 40)+"\n  ID         svc_1\n\nweb\n  ID  svc_2\n" {
		t.Errorf("narrow %q", got)
	}
	if got := (Look{Fancy: true, Width: 80}).Table(head, rows); strings.Count(got, "\n") != 3 {
		t.Errorf("wide %q", got)
	}
}

// What a server or another member wrote can't drive the terminal.
func TestControlCharactersAreDropped(t *testing.T) {
	bad := "x\x1b]0;t\x07\x1b[2J"
	var o, e bytes.Buffer
	p := Printer{Out: &o, Err: &e, OutLook: Look{Fancy: true}, ErrLook: Look{Fancy: true}}
	p.Done("Created %s", bad)
	p.Card(bad, []Field{{Name: "Name", Value: bad}, {Name: "State", Value: bad}})
	p.Table([]string{"NAME"}, [][]string{{bad}})
	p.Refuse(Refusal{Status: "refused", Message: bad})
	p.Warn(bad)
	p.Ask("Delete "+bad+"? It goes.", "[y/N]")
	if s := o.String() + e.String(); strings.ContainsAny(s, "\x1b\x07") {
		t.Errorf("%q", s)
	}
}

func TestRefusalForPeople(t *testing.T) {
	var e bytes.Buffer
	Printer{Err: &e}.Refuse(Refusal{Status: "login_required", Code: "x", Message: "Not signed in. Run `dcloud login`.", Action: "login"})
	if e.String() != "Not signed in. Run `dcloud login`.\n" {
		t.Errorf("the action word is for programs: %q", e.String())
	}
	e.Reset()
	Printer{Err: &e}.Refuse(Refusal{Status: "refused", Code: "usage", Message: "usage: dcloud ip reserve <name> --region india|us [--service s | x] | show <name>"})
	if e.String() != "Usage\n  dcloud ip reserve <name> --region india|us [--service s | x]\n  dcloud ip show <name>\n" {
		t.Errorf("usage %q", e.String())
	}
}
