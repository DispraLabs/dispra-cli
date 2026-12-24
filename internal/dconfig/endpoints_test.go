package dconfig

import (
	"strings"
	"testing"
)

func TestEndpointsBlockIsRead(t *testing.T) {
	raw, err := Parse([]byte("services:\n  api:\n    endpoints:\n      public: { name: acme-api }\n      game: { type: public_udp, port: 27015, region: us, proxy_protocol: true }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(raw); !strings.Contains(s, `"game":{"port":27015,"proxy_protocol":true,"region":"us","type":"public_udp"}`) || !strings.Contains(s, `"public":{"name":"acme-api"}`) {
		t.Fatalf("json: %s", s)
	}
	if _, err := Parse([]byte("services:\n  api:\n    endpoints: { public: { regions: us } }\n")); err == nil {
		t.Fatal("a misspelt key was read")
	}
}
