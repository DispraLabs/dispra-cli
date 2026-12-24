package main

import (
	"strings"
	"testing"
)

func TestEndpoints(t *testing.T) {
	f := newFakeAPI(t)
	udp := map[string]any{"id": "udp_7", "type": "public_udp", "scope": "service", "address": "api-x1.global.dispracloud.app", "url": "api-x1.global.dispracloud.app:24003",
		"port": 27015, "public_port": 24003, "transport": "udp", "proxy_protocol": true, "label": "udp", "region": "us", "state": "active"}
	f.on("POST /v1/cloud/services/svc_1/endpoints", udp)
	if code, out, e := f.dcloud(t, "endpoint", "add", "api", "public_udp", "--port", "27015", "--proxy-protocol", "on", "--region", "us"); code != 0 || !strings.Contains(out+e, "api-x1.global.dispracloud.app:24003") || !strings.Contains(out+e, "PROXY") || !strings.Contains(out+e, "Region") {
		t.Fatalf("add: %d %q %s", code, out, e)
	}
	if b := f.body(t, "POST /v1/cloud/services/svc_1/endpoints", 0); b["type"] != "public_udp" || b["port"] != float64(27015) || b["proxy_protocol"] != true || b["region"] != "us" {
		t.Fatalf("add body %v", b)
	}
	if code, _, _ := f.dcloud(t, "endpoint", "add", "api", "public_sctp"); code == 0 {
		t.Fatal("a bad type must be refused")
	}
	f.on("GET /v1/cloud/services/svc_1/endpoints", map[string]any{"endpoints": []any{udp}})
	f.on("PATCH /v1/cloud/services/svc_1/endpoints/udp_7", udp)
	if code, _, e := f.dcloud(t, "endpoint", "set", "api", "udp", "--proxy-protocol", "off"); code != 0 {
		t.Fatalf("set: %d %s", code, e)
	}
	if b := f.body(t, "PATCH /v1/cloud/services/svc_1/endpoints/udp_7", 0); b["proxy_protocol"] != false || b["port"] != nil {
		t.Fatalf("set body %v", b)
	}
	if code, _, e := f.dcloud(t, "endpoint", "set", "api", "udp", "--region", "all"); code != 0 {
		t.Fatalf("set region: %d %s", code, e)
	}
	if b := f.body(t, "PATCH /v1/cloud/services/svc_1/endpoints/udp_7", 1); b["region"] != "" || len(b) != 1 {
		t.Fatalf("set region body %v", b)
	}
	if code, out, _ := f.dcloud(t, "domains", "api"); code != 0 || !strings.Contains(out, "udp+proxy to us") || !strings.Contains(out, "TRANSPORT") {
		t.Fatalf("domains: %q", out)
	}
	f.on("DELETE /v1/cloud/services/svc_1/endpoints/udp_7", map[string]any{"id": "udp_7", "status": "removed"})
	if code, _, e := f.dcloud(t, "--yes", "endpoint", "remove", "api", "udp"); code != 0 || len(f.called("DELETE /v1/cloud/services/svc_1/endpoints/udp_7")) != 1 {
		t.Fatalf("remove: %d %s", code, e)
	}
}
