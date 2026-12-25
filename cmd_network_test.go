package main

import (
	"strings"
	"testing"
)

func TestNetworking(t *testing.T) {
	f := newFakeAPI(t)
	ip := map[string]any{"pip": "pip_1", "name": "api-ip", "address": "203.0.113.10", "region": "india", "city": "Bangalore", "attached_to": nil, "nat_gateway": nil}
	f.on("GET /v1/cloud/projects/prj_1/ips", map[string]any{"ips": []any{ip}})
	code, out, e := f.dcloud(t, "ips")
	if code != 0 || !strings.Contains(out, "api-ip") || !strings.Contains(out, "203.0.113.10") || !strings.Contains(out, "Bangalore") {
		t.Fatalf("list: %d %q %q", code, out, e)
	}

	// reserving costs money: it asks, needs a region, and sends the service's id
	f.on("POST /v1/cloud/projects/prj_1/ips", ip)
	if code, _, _ := f.dcloud(t, "--yes", "ip", "reserve", "egress"); code == 0 {
		t.Fatal("reserve without a region must be refused")
	}
	if code, _, _ := f.dcloud(t, "--json", "ip", "reserve", "egress", "--region", "india"); code == 0 {
		t.Fatal("reserve without --yes must ask")
	}
	if code, _, e := f.dcloud(t, "--yes", "ip", "reserve", "egress", "--region", "us", "--service", "api"); code != 0 {
		t.Fatalf("reserve: %d %s", code, e)
	}
	if b := f.body(t, "POST /v1/cloud/projects/prj_1/ips", 0); b["name"] != "egress" || b["region"] != "us" || b["svc"] != "svc_1" {
		t.Fatalf("reserve body %v", b)
	}

	f.on("POST /v1/cloud/ips/pip_1/attach", ip)
	if code, out, e := f.dcloud(t, "ip", "attach", "api-ip", "api"); code != 0 || !strings.Contains(out+e, "203.0.113.10") {
		t.Fatalf("attach: %d %q %s", code, out, e)
	}
	if b := f.body(t, "POST /v1/cloud/ips/pip_1/attach", 0); b["svc"] != "svc_1" {
		t.Fatalf("attach body %v", b)
	}
	f.on("DELETE /v1/cloud/ips/pip_1", map[string]any{"pip": "pip_1", "status": "released"})
	if code, _, e := f.dcloud(t, "--yes", "ip", "release", "api-ip"); code != 0 {
		t.Fatalf("release: %d %s", code, e)
	}
	if c := f.called("DELETE /v1/cloud/ips/pip_1"); len(c) != 1 || !strings.HasSuffix(c[0], "?confirm_name=api-ip") {
		t.Fatalf("release calls %v", c)
	}

	// VPCs: a subnet is named <vpc>/<subnet> when a service moves into it
	v := map[string]any{"vpc": "vpc_1", "name": "main", "kind": "custom", "cidr": "10.100.0.0/16", "subnets": 1, "services": 0, "nat_gateways": 0,
		"subnet_list": []any{map[string]any{"sbn": "sbn_1", "name": "app", "cidr": "10.100.1.0/24", "gateway": "10.100.1.1", "region": "india"}}}
	f.on("GET /v1/cloud/projects/prj_1/vpcs", map[string]any{"vpcs": []any{v}})
	f.on("GET /v1/cloud/vpcs/vpc_1", v)
	f.on("POST /v1/cloud/vpcs/vpc_1/subnets", map[string]any{"sbn": "sbn_2", "name": "db", "cidr": "10.100.2.0/24", "gateway": "10.100.2.1", "region": "us"})
	if code, _, e := f.dcloud(t, "vpc", "subnet", "add", "main", "db", "--region", "us", "--cidr", "10.100.2.0/24"); code != 0 {
		t.Fatalf("subnet add: %d %s", code, e)
	}
	if b := f.body(t, "POST /v1/cloud/vpcs/vpc_1/subnets", 0); b["name"] != "db" || b["region"] != "us" || b["cidr"] != "10.100.2.0/24" {
		t.Fatalf("subnet body %v", b)
	}
	f.on("GET /v1/cloud/vpcs/vpc_1/services", map[string]any{"services": []any{
		map[string]any{"svc": "svc_1", "name": "api", "env_name": "production", "region": "india", "city": "Bangalore", "state": "active", "subnet": map[string]any{"name": "app"}, "joined": false, "outbound": "nat", "outbound_address": "203.0.113.9"},
		map[string]any{"svc": "svc_2", "name": "db", "env_name": "production", "region": "india", "city": "Bangalore", "state": "active", "subnet": map[string]any{"name": "app"}, "joined": true, "outbound": "node"}}})
	if code, o, e := f.dcloud(t, "vpc", "services", "main"); code != 0 || !strings.Contains(o+e, "on its next deploy") || !strings.Contains(o+e, "203.0.113.9") || !strings.Contains(o+e, "changing addresses") {
		t.Fatalf("vpc services: %d %s %s", code, o, e)
	}
	f.on("PATCH /v1/cloud/services/svc_1/networking", map[string]any{"svc": "svc_1", "vpc": map[string]any{"name": "main"}, "subnet": map[string]any{"name": "app", "cidr": "10.100.1.0/24"},
		"static_ip": nil, "outbound": "node", "needs_redeploy": true})
	if code, out, e := f.dcloud(t, "network", "api", "--subnet", "main/app", "--ip", "none"); code != 0 || !strings.Contains(out+e, "main/app") || !strings.Contains(out+e, "redeploy") {
		t.Fatalf("network: %d %q %s", code, out, e)
	}
	if b := f.body(t, "PATCH /v1/cloud/services/svc_1/networking", 0); b["subnet"] != "sbn_1" || b["static_ip"] != nil {
		t.Fatalf("network body %v", b)
	} else if _, ok := b["static_ip"]; !ok {
		t.Fatal("--ip none must send static_ip null")
	}
}
