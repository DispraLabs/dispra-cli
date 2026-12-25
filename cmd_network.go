package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/out"
)

// Networking (cloud-core 0071): a project's static IPs, VPCs (each environment's default one, and custom ones with subnets per region and a
// firewall) and NAT gateways, and a service's place in them. Static IPs cost ₹0.000125 a second while reserved; the rest is free.

type staticIP struct {
	Pip        string `json:"pip"`
	Name       string `json:"name"`
	Address    string `json:"address"`
	Region     string `json:"region"`
	City       string `json:"city"`
	AttachedTo *struct {
		Svc  string `json:"svc"`
		Name string `json:"name"`
	} `json:"attached_to"`
	NATGateway *string `json:"nat_gateway"`
	HoldUntil  *string `json:"hold_until"`
}

type subnet struct {
	Sbn      string `json:"sbn"`
	Name     string `json:"name"`
	CIDR     string `json:"cidr"`
	Gateway  string `json:"gateway"`
	Region   string `json:"region"`
	City     string `json:"city"`
	Services int    `json:"services"`
}

type natGateway struct {
	Nat     string  `json:"nat"`
	VPC     string  `json:"vpc"`
	VPCName string  `json:"vpc_name"`
	Name    string  `json:"name"`
	Region  string  `json:"region"`
	City    string  `json:"city"`
	IPMode  string  `json:"ip_mode"`
	Pip     *string `json:"pip"`
	Address *string `json:"address"`
}

type vpc struct {
	VPC         string       `json:"vpc"`
	Name        string       `json:"name"`
	Kind        string       `json:"kind"`
	Env         *string      `json:"env"`
	CIDR        *string      `json:"cidr"`
	Description string       `json:"description"`
	Subnets     int          `json:"subnets"`
	Services    int          `json:"services"`
	NATs        int          `json:"nat_gateways"`
	SubnetList  []subnet     `json:"subnet_list,omitempty"`
	NATList     []natGateway `json:"nat_gateway_list,omitempty"`
}

// vpcService is a service set to a subnet of a VPC. Joined false: it moves in with its next deploy; nil: nothing of it runs.
type vpcService struct {
	Svc     string `json:"svc"`
	Name    string `json:"name"`
	Env     string `json:"env"`
	EnvName string `json:"env_name"`
	Region  string `json:"region"`
	City    string `json:"city"`
	State   string `json:"state"`
	Subnet  struct {
		Sbn  string `json:"sbn"`
		Name string `json:"name"`
	} `json:"subnet"`
	Joined          *bool   `json:"joined"`
	Volumes         int     `json:"volumes"`
	Outbound        string  `json:"outbound"`
	OutboundAddress *string `json:"outbound_address"`
	NATGateway      *struct {
		Nat  string `json:"nat"`
		Name string `json:"name"`
	} `json:"nat_gateway"`
}

const staticIPPrice = "₹0.000125 a second (about ₹324 a month) while reserved, attached or not"

func where(city, region string) string { return firstNonEmpty(city, region) }

func (a *App) staticIPs() ([]staticIP, error) {
	var out struct {
		IPs []staticIP `json:"ips"`
	}
	err := a.get("/projects/"+esc(a.prj)+"/ips", &out)
	return out.IPs, err
}

func (a *App) staticIPByName(name string) (staticIP, error) {
	ips, err := a.staticIPs()
	if err != nil {
		return staticIP{}, err
	}
	names := []string{}
	for _, ip := range ips {
		if ip.Pip == name || ip.Name == name || ip.Address == name {
			return ip, nil
		}
		names = append(names, ip.Name)
	}
	return staticIP{}, a.refuse("static_ip_not_found", fmt.Sprintf("No static IP %q in %s (it has: %s).", name, a.projectName(), dash(strings.Join(names, ", "))))
}

func (a *App) vpcs() ([]vpc, error) {
	var out struct {
		VPCs []vpc `json:"vpcs"`
	}
	err := a.get("/projects/"+esc(a.prj)+"/vpcs", &out)
	return out.VPCs, err
}

func (a *App) vpcByName(name string) (vpc, error) {
	vs, err := a.vpcs()
	if err != nil {
		return vpc{}, err
	}
	names := []string{}
	for _, v := range vs {
		if v.VPC == name || v.Name == name {
			var full vpc
			if err := a.get("/vpcs/"+esc(v.VPC), &full); err != nil {
				return vpc{}, err
			}
			return full, nil
		}
		names = append(names, v.Name)
	}
	return vpc{}, a.refuse("vpc_not_found", fmt.Sprintf("No VPC %q in %s (it has: %s).", name, a.projectName(), dash(strings.Join(names, ", "))))
}

func (a *App) natGateways() ([]natGateway, error) {
	var out struct {
		NATs []natGateway `json:"nat_gateways"`
	}
	err := a.get("/projects/"+esc(a.prj)+"/nat-gateways", &out)
	return out.NATs, err
}

func (a *App) natByName(name string) (natGateway, error) {
	ns, err := a.natGateways()
	if err != nil {
		return natGateway{}, err
	}
	names := []string{}
	for _, n := range ns {
		if n.Nat == name || n.Name == name {
			return n, nil
		}
		names = append(names, n.Name)
	}
	return natGateway{}, a.refuse("nat_not_found", fmt.Sprintf("No NAT gateway %q in %s (it has: %s).", name, a.projectName(), dash(strings.Join(names, ", "))))
}

func (a *App) result(v any, format string, args ...any) error {
	if a.JSON {
		a.P.Result(v)
	} else {
		a.P.Done(format, args...)
	}
	return nil
}

func validRegion(r string) bool { return r == "india" || r == "us" }

/* ---------------------------------------------------------------- static IPs */

func cmdIPs(env Env, _ []string) int {
	return withTarget(env, func(a *App) error {
		ips, err := a.staticIPs()
		if err != nil {
			return err
		}
		if ips == nil {
			ips = []staticIP{}
		}
		if a.JSON {
			a.P.Result(map[string]any{"project": a.prj, "ips": ips})
			return nil
		}
		if len(ips) == 0 {
			a.say("%s has no static IPs. One costs %s.\n> Reserve one: dcloud ip reserve <name> --region india", a.projectName(), staticIPPrice)
			return nil
		}
		rows := [][]string{}
		for _, ip := range ips {
			use := "-"
			switch {
			case ip.AttachedTo != nil:
				use = ip.AttachedTo.Name
			case ip.NATGateway != nil:
				use = "NAT " + *ip.NATGateway
			}
			if ip.HoldUntil != nil {
				use += " (on hold until " + when(*ip.HoldUntil) + ")"
			}
			rows = append(rows, []string{ip.Name, ip.Address, where(ip.City, ip.Region), use, ip.Pip})
		}
		a.table([]string{"STATIC IP", "ADDRESS", "REGION", "ATTACHED TO", "ID"}, rows)
		return nil
	})
}

const ipUsage = "usage: dcloud ip reserve <name> --region india|us [--service s] | show <name> | attach <name> <service> | detach <name> | rename <name> <new-name> | release <name>"

func ipFlags(fs *flag.FlagSet) func(Env, []string) int {
	region := fs.String("region", "", "reserve (required): india (Bangalore) or us (Atlanta)")
	svc := fs.String("service", "", "reserve: attach it to this service at once")
	return func(env Env, args []string) int {
		sub := arg(args, 0)
		want := map[string]int{"reserve": 2, "show": 2, "attach": 3, "detach": 2, "rename": 3, "release": 2}[sub]
		if want == 0 || len(args) != want {
			return env.P.Refuse(refusal("usage", ipUsage))
		}
		return withTarget(env, func(a *App) error {
			if sub == "reserve" {
				if !validRegion(*region) {
					return a.refuse("region_required", "Pick the region: dcloud ip reserve "+args[1]+" --region india (Bangalore) or --region us (Atlanta).")
				}
				body := map[string]any{"name": args[1], "region": *region}
				if *svc != "" {
					s, err := a.service(*svc)
					if err != nil {
						return err
					}
					body["svc"] = s.Svc
				}
				if err := a.confirm(fmt.Sprintf("Reserve a static IP in %s? It costs %s until released.", *region, staticIPPrice)); err != nil {
					return err
				}
				var ip staticIP
				if err := a.do("POST", "/projects/"+esc(a.prj)+"/ips", body, &ip); err != nil {
					return err
				}
				if a.JSON {
					a.P.Result(ip)
					return nil
				}
				a.done("Reserved %s.", ip.Address)
				a.ipCard(ip)
				if ip.AttachedTo == nil {
					a.say("> Attach it: dcloud ip attach %s <service>", ip.Name)
				}
				return nil
			}
			ip, err := a.staticIPByName(args[1])
			if err != nil {
				return err
			}
			switch sub {
			case "show":
				if a.JSON {
					a.P.Result(ip)
					return nil
				}
				a.ipCard(ip)
				return nil
			case "attach":
				s, err := a.service(args[2])
				if err != nil {
					return err
				}
				var out staticIP
				if err := a.do("POST", "/ips/"+esc(ip.Pip)+"/attach", map[string]any{"svc": s.Svc}, &out); err != nil {
					return err
				}
				return a.result(out, "%s answers on %s within a minute (every port of its endpoints except 22, 80 and 443) and leaves from it. No redeploy needed.", s.Name, ip.Address)
			case "detach":
				if err := a.confirm(fmt.Sprintf("Detach %s from its service? Anything reaching the service on that address stops; the address stays reserved and billed.", ip.Address)); err != nil {
					return err
				}
				var out staticIP
				if err := a.do("POST", "/ips/"+esc(ip.Pip)+"/detach", map[string]any{}, &out); err != nil {
					return err
				}
				return a.result(out, "Detached %s. It stays reserved for %s.", ip.Address, a.projectName())
			case "rename":
				var out staticIP
				if err := a.do("PATCH", "/ips/"+esc(ip.Pip), map[string]any{"name": args[2]}, &out); err != nil {
					return err
				}
				return a.result(out, "Renamed %s to %s.", ip.Name, out.Name)
			}
			if err := a.confirm(fmt.Sprintf("Release %s? Billing stops and the address is gone for good: you can't get it back.", ip.Address)); err != nil {
				return err
			}
			var out map[string]any
			if err := a.doAdmin("Releasing an IP address", "DELETE", "/ips/"+esc(ip.Pip)+"?confirm_name="+esc(ip.Name), nil, &out); err != nil {
				return err
			}
			return a.result(out, "Released %s.", ip.Address)
		})
	}
}

func (a *App) ipCard(ip staticIP) {
	use := "nothing yet"
	if ip.AttachedTo != nil {
		use = ip.AttachedTo.Name
	} else if ip.NATGateway != nil {
		use = "NAT gateway " + *ip.NATGateway
	}
	a.card(ip.Name, out.Field{Name: "Address", Value: ip.Address}, out.Field{Name: "ID", Value: ip.Pip}, out.Field{Name: "Region", Value: where(ip.City, ip.Region)},
		out.Field{Name: "Attached to", Value: use}, out.Field{Name: "Price", Value: staticIPPrice})
}

/* ---------------------------------------------------------------- VPCs */

func cmdVPCs(env Env, _ []string) int {
	return withTarget(env, func(a *App) error {
		vs, err := a.vpcs()
		if err != nil {
			return err
		}
		if vs == nil {
			vs = []vpc{}
		}
		if a.JSON {
			a.P.Result(map[string]any{"project": a.prj, "vpcs": vs})
			return nil
		}
		rows := [][]string{}
		for _, v := range vs {
			rng := "(environment network)"
			if v.CIDR != nil {
				rng = *v.CIDR
			}
			rows = append(rows, []string{v.Name, v.Kind, rng, strconv.Itoa(v.Subnets), strconv.Itoa(v.Services), strconv.Itoa(v.NATs), v.VPC})
		}
		a.table([]string{"VPC", "KIND", "RANGE", "SUBNETS", "SERVICES", "NAT", "ID"}, rows)
		return nil
	})
}

const vpcUsage = "usage: dcloud vpc create <name> --cidr 10.100.0.0/16 | show <name> | services <name> | delete <name> | subnet add <vpc> <name> --region india|us --cidr 10.100.1.0/24" +
	" | subnet delete <vpc> <subnet> | firewall <vpc> | firewall set <vpc> -f rules.json"

func vpcFlags(fs *flag.FlagSet) func(Env, []string) int {
	cidr := fs.String("cidr", "", "create, subnet add (required): the IPv4 range")
	region := fs.String("region", "", "subnet add (required): india or us")
	desc := fs.String("description", "", "create: what the VPC is for")
	file := fs.String("f", "", "firewall set: a JSON file with the whole rule list ([{priority, direction, action, protocol, ports, sources, targets, description}])")
	return func(env Env, args []string) int {
		sub := arg(args, 0)
		if sub == "subnet" || (sub == "firewall" && arg(args, 1) == "set") {
			sub += " " + arg(args, 1)
		}
		want := map[string]int{"create": 2, "show": 2, "services": 2, "delete": 2, "subnet add": 4, "subnet delete": 4, "firewall": 2, "firewall set": 3}[sub]
		if want == 0 || len(args) != want {
			return env.P.Refuse(refusal("usage", vpcUsage))
		}
		return withTarget(env, func(a *App) error {
			if sub == "create" {
				if *cidr == "" {
					return a.refuse("usage", "Give the VPC's range: dcloud vpc create "+args[1]+" --cidr 10.100.0.0/16")
				}
				body := map[string]any{"name": args[1], "cidr": *cidr}
				if *desc != "" {
					body["description"] = *desc
				}
				var v vpc
				if err := a.do("POST", "/projects/"+esc(a.prj)+"/vpcs", body, &v); err != nil {
					return err
				}
				return a.result(v, "Created VPC %s (%s).\n> Add a subnet per region: dcloud vpc subnet add %s <name> --region india --cidr <range>", v.Name, *cidr, v.Name)
			}
			name := args[1]
			if strings.HasPrefix(sub, "subnet ") || sub == "firewall set" {
				name = args[2]
			}
			v, err := a.vpcByName(name)
			if err != nil {
				return err
			}
			switch sub {
			case "show":
				return a.vpcShow(v)
			case "services":
				return a.vpcServices(v)
			case "delete":
				if err := a.confirm(fmt.Sprintf("Delete VPC %s? Its range and firewall rules are removed.", v.Name)); err != nil {
					return err
				}
				var out map[string]any
				if err := a.doAdmin("Deleting a VPC", "DELETE", "/vpcs/"+esc(v.VPC)+"?confirm_name="+esc(v.Name), nil, &out); err != nil {
					return err
				}
				return a.result(out, "Deleted VPC %s.", v.Name)
			case "subnet add":
				if !validRegion(*region) || *cidr == "" {
					return a.refuse("usage", "dcloud vpc subnet add "+v.Name+" "+args[3]+" --region india|us --cidr <range inside the VPC's>")
				}
				var s subnet
				if err := a.do("POST", "/vpcs/"+esc(v.VPC)+"/subnets", map[string]any{"name": args[3], "region": *region, "cidr": *cidr}, &s); err != nil {
					return err
				}
				return a.result(s, "Added subnet %s (%s, gateway %s) in %s.\n> Move a service into it: dcloud network <service> --subnet %s/%s", s.Name, s.CIDR, s.Gateway, where(s.City, s.Region), v.Name, s.Name)
			case "subnet delete":
				for _, s := range v.SubnetList {
					if s.Name == args[3] || s.Sbn == args[3] {
						if err := a.confirm(fmt.Sprintf("Delete subnet %s (%s)?", s.Name, s.CIDR)); err != nil {
							return err
						}
						var out map[string]any
						if err := a.do("DELETE", "/subnets/"+esc(s.Sbn), nil, &out); err != nil {
							return err
						}
						return a.result(out, "Deleted subnet %s.", s.Name)
					}
				}
				return a.refuse("subnet_not_found", fmt.Sprintf("No subnet %q in VPC %s.", args[3], v.Name))
			case "firewall":
				var fw map[string]any
				if err := a.get("/vpcs/"+esc(v.VPC)+"/firewall", &fw); err != nil {
					return err
				}
				return a.firewallShow(fw)
			}
			raw, err := os.ReadFile(*file)
			if *file == "" || err != nil {
				return a.refuse("usage", "Give the rules file: dcloud vpc firewall set "+v.Name+" -f rules.json")
			}
			var rules []any
			if err := json.Unmarshal(raw, &rules); err != nil {
				return a.refuse("invalid_rules", "The file must hold a JSON list of rules: "+err.Error())
			}
			if err := a.confirm(fmt.Sprintf("Replace every firewall rule of %s with the %d in %s? A wrong rule can cut traffic.", v.Name, len(rules), *file)); err != nil {
				return err
			}
			var fw map[string]any
			if err := a.do("PUT", "/vpcs/"+esc(v.VPC)+"/firewall", map[string]any{"rules": rules}, &fw); err != nil {
				return err
			}
			if a.JSON {
				a.P.Result(fw)
				return nil
			}
			a.done("Saved %d firewall rules on %s. They apply on every node within a minute.", len(rules), v.Name)
			return nil
		})
	}
}

func (a *App) vpcShow(v vpc) error {
	if a.JSON {
		a.P.Result(v)
		return nil
	}
	rng := "the environment's private network"
	if v.CIDR != nil {
		rng = *v.CIDR
	}
	a.card(v.Name, out.Field{Name: "ID", Value: v.VPC}, out.Field{Name: "Kind", Value: v.Kind}, out.Field{Name: "Range", Value: rng}, out.Field{Name: "Services", Value: strconv.Itoa(v.Services)},
		out.Field{Name: "Description", Value: v.Description})
	if len(v.SubnetList) > 0 {
		rows := [][]string{}
		for _, s := range v.SubnetList {
			rows = append(rows, []string{s.Name, s.CIDR, s.Gateway, where(s.City, s.Region), strconv.Itoa(s.Services), s.Sbn})
		}
		a.table([]string{"SUBNET", "RANGE", "GATEWAY", "REGION", "SERVICES", "ID"}, rows)
	}
	for _, n := range v.NATList {
		addr := "shared addresses"
		if n.Address != nil {
			addr = *n.Address
		}
		a.say("NAT gateway %s in %s leaves from %s", n.Name, where(n.City, n.Region), addr)
	}
	return nil
}

func (a *App) vpcServices(v vpc) error {
	var out struct {
		Services []vpcService `json:"services"`
	}
	if err := a.get("/vpcs/"+esc(v.VPC)+"/services", &out); err != nil {
		return err
	}
	if a.JSON {
		if out.Services == nil {
			out.Services = []vpcService{}
		}
		a.P.Result(map[string]any{"vpc": v.VPC, "services": out.Services})
		return nil
	}
	if len(out.Services) == 0 {
		a.say("No services in %s yet.\n> Move one in: dcloud network <service> --subnet %s/<subnet>", v.Name, v.Name)
		return nil
	}
	rows, waiting := [][]string{}, 0
	for _, s := range out.Services {
		from := "changing addresses"
		switch {
		case s.Outbound == "static_ip" && s.OutboundAddress != nil:
			from = *s.OutboundAddress + " (its own)"
		case s.Outbound == "nat" && s.OutboundAddress != nil:
			from = *s.OutboundAddress
		case s.Outbound == "nat":
			from = "shared addresses"
		}
		in := "yes"
		if s.State == "stopped" || s.Joined == nil {
			in = "not running"
		} else if !*s.Joined {
			in = "on its next deploy"
			waiting++
		}
		rows = append(rows, []string{s.Name, s.EnvName, s.Subnet.Name, where(s.City, s.Region), from, in, s.Svc})
	}
	a.table([]string{"SERVICE", "ENVIRONMENT", "SUBNET", "REGION", "CALLS OUT FROM", "IN THE VPC", "ID"}, rows)
	if waiting > 0 {
		a.say("> Move the waiting ones in: dcloud redeploy <service>")
	}
	return nil
}

func (a *App) firewallShow(fw map[string]any) error {
	if a.JSON {
		a.P.Result(fw)
		return nil
	}
	rows := [][]string{}
	for _, r := range asList(fw["rules"]) {
		m, _ := r.(map[string]any)
		rows = append(rows, []string{fmt.Sprint(m["priority"]), fmt.Sprint(m["direction"]), fmt.Sprint(m["action"]), fmt.Sprint(m["protocol"]), dash(fmt.Sprint(m["ports"])),
			dash(joinAny(m["sources"])), dash(joinAny(m["targets"]))})
	}
	if len(rows) == 0 {
		a.say("No rules of your own.")
	} else {
		a.table([]string{"PRIORITY", "DIRECTION", "ACTION", "PROTOCOL", "PORTS", "SOURCES", "SERVICES"}, rows)
	}
	for _, r := range asList(fw["implied_rules"]) {
		m, _ := r.(map[string]any)
		a.say("Always: %v", firstNonEmpty(fmt.Sprint(m["description"]), fmt.Sprintf("%v %v %v", m["action"], m["direction"], m["protocol"])))
	}
	return nil
}

func asList(v any) []any { l, _ := v.([]any); return l }

func joinAny(v any) string {
	parts := []string{}
	for _, x := range asList(v) {
		parts = append(parts, fmt.Sprint(x))
	}
	return strings.Join(parts, ", ")
}

/* ---------------------------------------------------------------- NAT gateways */

func cmdNATs(env Env, _ []string) int {
	return withTarget(env, func(a *App) error {
		ns, err := a.natGateways()
		if err != nil {
			return err
		}
		if ns == nil {
			ns = []natGateway{}
		}
		if a.JSON {
			a.P.Result(map[string]any{"project": a.prj, "nat_gateways": ns})
			return nil
		}
		if len(ns) == 0 {
			a.say("%s has no NAT gateways.\n> Create one: dcloud nat create <name> --vpc <vpc> --region india", a.projectName())
			return nil
		}
		rows := [][]string{}
		for _, n := range ns {
			addr := "shared"
			if n.Address != nil {
				addr = *n.Address
			}
			rows = append(rows, []string{n.Name, firstNonEmpty(n.VPCName, n.VPC), where(n.City, n.Region), addr, n.Nat})
		}
		a.table([]string{"NAT GATEWAY", "VPC", "REGION", "LEAVES FROM", "ID"}, rows)
		return nil
	})
}

const natUsage = "usage: dcloud nat create <name> --vpc <vpc> --region india|us [--ip <static ip>] | use <name> <static ip>|shared | delete <name>"

func natFlags(fs *flag.FlagSet) func(Env, []string) int {
	vpcName := fs.String("vpc", "", "create (required): the custom VPC")
	region := fs.String("region", "", "create (required): india or us")
	ip := fs.String("ip", "", "create: a detached static IP of the region to leave from (default: the region's shared addresses)")
	return func(env Env, args []string) int {
		sub := arg(args, 0)
		want := map[string]int{"create": 2, "use": 3, "delete": 2}[sub]
		if want == 0 || len(args) != want {
			return env.P.Refuse(refusal("usage", natUsage))
		}
		return withTarget(env, func(a *App) error {
			if sub == "create" {
				if *vpcName == "" || !validRegion(*region) {
					return a.refuse("usage", "dcloud nat create "+args[1]+" --vpc <vpc> --region india|us [--ip <static ip>]")
				}
				v, err := a.vpcByName(*vpcName)
				if err != nil {
					return err
				}
				body := map[string]any{"name": args[1], "region": *region}
				if *ip != "" {
					sip, err := a.staticIPByName(*ip)
					if err != nil {
						return err
					}
					body["pip"] = sip.Pip
				}
				var n natGateway
				if err := a.do("POST", "/vpcs/"+esc(v.VPC)+"/nat-gateways", body, &n); err != nil {
					return err
				}
				return a.result(n, "Created NAT gateway %s for %s in %s.", n.Name, v.Name, where(n.City, n.Region))
			}
			n, err := a.natByName(args[1])
			if err != nil {
				return err
			}
			if sub == "use" {
				body := map[string]any{"pip": nil}
				what := "the region's shared addresses"
				if args[2] != "shared" {
					sip, err := a.staticIPByName(args[2])
					if err != nil {
						return err
					}
					body["pip"], what = sip.Pip, sip.Address
				}
				var out natGateway
				if err := a.do("PATCH", "/nat-gateways/"+esc(n.Nat), body, &out); err != nil {
					return err
				}
				return a.result(out, "%s leaves from %s.", n.Name, what)
			}
			if err := a.confirm(fmt.Sprintf("Delete NAT gateway %s? Services of %s in %s leave from their machine's address again.", n.Name, firstNonEmpty(n.VPCName, n.VPC), where(n.City, n.Region))); err != nil {
				return err
			}
			var out map[string]any
			if err := a.do("DELETE", "/nat-gateways/"+esc(n.Nat), nil, &out); err != nil {
				return err
			}
			return a.result(out, "Deleted NAT gateway %s.", n.Name)
		})
	}
}

/* ---------------------------------------------------------------- a service's networking */

func networkFlags(fs *flag.FlagSet) func(Env, []string) int {
	sub := fs.String("subnet", "", "move it into <vpc>/<subnet> (applies at its next deploy), or default for the environment's default VPC")
	ip := fs.String("ip", "", "give it this static IP (within a minute), or none")
	return func(env Env, args []string) int {
		if len(args) > 1 {
			return env.P.Refuse(refusal("usage", "usage: dcloud network [service] [--subnet <vpc>/<subnet>|default] [--ip <static ip>|none]"))
		}
		return withTarget(env, func(a *App) error {
			s, err := a.service(arg(args, 0))
			if err != nil {
				return err
			}
			body := map[string]any{}
			switch {
			case *sub == "default":
				body["subnet"] = nil
			case *sub != "":
				vName, sName, ok := strings.Cut(*sub, "/")
				if !ok {
					return a.refuse("usage", "Name the subnet as <vpc>/<subnet>, like main/app, or default.")
				}
				v, err := a.vpcByName(vName)
				if err != nil {
					return err
				}
				found := ""
				for _, x := range v.SubnetList {
					if x.Name == sName || x.Sbn == sName {
						found = x.Sbn
					}
				}
				if found == "" {
					return a.refuse("subnet_not_found", fmt.Sprintf("No subnet %q in VPC %s.", sName, v.Name))
				}
				body["subnet"] = found
			}
			switch {
			case *ip == "none":
				body["static_ip"] = nil
			case *ip != "":
				sip, err := a.staticIPByName(*ip)
				if err != nil {
					return err
				}
				body["static_ip"] = sip.Pip
			}
			var n map[string]any
			if len(body) == 0 {
				if err := a.get("/services/"+esc(s.Svc)+"/networking", &n); err != nil {
					return err
				}
			} else if err := a.do("PATCH", "/services/"+esc(s.Svc)+"/networking", body, &n); err != nil {
				return err
			}
			if a.JSON {
				a.P.Result(n)
				return nil
			}
			pick := func(k, f string) string {
				m, _ := n[k].(map[string]any)
				if m == nil {
					return ""
				}
				v, _ := m[f].(string)
				return v
			}
			subnetText := "default VPC (" + pick("vpc", "name") + ")"
			if sn := pick("subnet", "name"); sn != "" {
				subnetText = pick("vpc", "name") + "/" + sn + " (" + pick("subnet", "cidr") + ")"
			}
			if len(body) > 0 {
				a.done("Changed the network of %s.", s.Name)
			}
			a.card(s.Name, out.Field{Name: "Network", Value: subnetText}, out.Field{Name: "Static IP", Value: dash(pick("static_ip", "address"))}, out.Field{Name: "Leaves from", Value: str(n["outbound"])})
			if r, _ := n["needs_redeploy"].(bool); r {
				a.say("> Deploy %s to move it: dcloud redeploy %s", s.Name, s.Name)
			}
			return nil
		})
	}
}
