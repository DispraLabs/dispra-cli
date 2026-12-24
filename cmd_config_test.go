package main

import "testing"

// A new service arrives as a create and the updates that finish it: a person sees one new thing. A change to one that exists stays a change.
func TestShownChangesNameANewThingOnce(t *testing.T) {
	in := []planChange{
		{Action: "create", Kind: "volume", Target: "data", Fields: []fieldChange{{"size", nil, "2Gi"}}},
		{Action: "update", Kind: "volume", Target: "data", Fields: []fieldChange{{"backups", nil, "24h"}}},
		{Action: "create", Kind: "service", Target: "db", Fields: []fieldChange{{"source", "", "image"}}},
		{Action: "create", Kind: "variable", Target: "db/A"},
		{Action: "update", Kind: "service", Target: "db", Fields: []fieldChange{{"port", nil, 5432}}},
		{Action: "update", Kind: "service", Target: "web", Fields: []fieldChange{{"port", 80, 8080}}},
	}
	out := shownChanges(in)
	if len(out) != 4 || out[0].Target != "data" || len(out[0].Fields) != 2 || len(out[1].Fields) != 2 || out[1].Fields[1].Field != "port" || out[3].Action != "update" {
		t.Fatalf("%+v", out)
	}
	if len(in[0].Fields) != 1 || planValue("") != "(none)" {
		t.Fatal("the plan itself stays as the API sent it")
	}
}
