package main

import (
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/out"
)

// endpointFlags: add <service> <public_http|public_tcp|public_udp|private> [--port N] [--transport tcp|udp] [--proxy-protocol] [--region r] [--name n] [--label l],
// set <service> <name> [--port N] [--proxy-protocol on|off] [--region r|all], regenerate <service> <name>, remove <service> <name> [--force].
// <name> is the endpoint's reference name (dcloud domains shows it) or its id.
func endpointFlags(fs *flag.FlagSet) func(Env, []string) int {
	port := fs.Int("port", 0, "add, set: the container port (add default 8080)")
	transport := fs.String("transport", "", "add, private only: tcp (default) or udp")
	proxy := fs.String("proxy-protocol", "", "add: on to send PROXY protocol v2 headers (public_tcp, public_udp); set: on or off")
	name := fs.String("name", "", "add, public only: the address, <name>.global.dispracloud.app (default generated)")
	region := fs.String("region", "", "add, set, public_tcp and public_udp only: the region its traffic goes to, one the service runs in (default every region, the closest first; set: all for every region)")
	label := fs.String("label", "", "add: the reference name, {{ <service>.$URL.<name> }} (default public, tcp, udp or private)")
	force := fs.Bool("force", false, "remove: remove it even while variables reference it (they then fail their next deploy until changed)")
	return func(env Env, args []string) int {
		return cmdEndpoint(env, args, endpointOpts{port: *port, transport: *transport, proxy: *proxy, region: *region, name: *name, label: *label, force: *force})
	}
}

type endpointOpts struct {
	port                                  int
	transport, proxy, region, name, label string
	force                                 bool
}

const endpointUsage = "usage: dcloud endpoint add <service> <public_http|public_tcp|public_udp|private> [--port N] [--transport tcp|udp] [--proxy-protocol on] [--region r] [--name n] [--label l] | set <service> <name> [--port N] [--proxy-protocol on|off] [--region r|all] | regenerate <service> <name> | remove <service> <name> [--force]"

func onOff(v string) (bool, bool) {
	switch strings.ToLower(v) {
	case "on", "true", "yes":
		return true, true
	case "off", "false", "no":
		return false, true
	}
	return false, false
}

func cmdEndpoint(env Env, args []string, o endpointOpts) int {
	sub := arg(args, 0)
	if len(args) != 3 || (sub != "add" && sub != "set" && sub != "regenerate" && sub != "remove") {
		return env.P.Refuse(refusal("usage", endpointUsage))
	}
	if o.port != 0 && (o.port < 1 || o.port > 65535) {
		return env.P.Refuse(refusal("invalid_port", "A port is a whole number from 1 to 65535."))
	}
	if o.label != "" && !labelRe.MatchString(o.label) {
		return env.P.Refuse(refusal("invalid_label", "A reference name is 1 to 63 letters, digits, - and _, starting with a letter or digit."))
	}
	var proxyOn, proxySet bool
	if o.proxy != "" {
		if proxyOn, proxySet = onOff(o.proxy); !proxySet {
			return env.P.Refuse(refusal("usage", "--proxy-protocol is on or off."))
		}
	}
	if sub == "add" {
		switch args[2] {
		case "public_http", "public_tcp", "public_udp", "private":
		default:
			return env.P.Refuse(refusal("invalid_type", "The type is public_http, public_tcp, public_udp or private."))
		}
		if o.transport != "" && o.transport != "tcp" && o.transport != "udp" {
			return env.P.Refuse(refusal("invalid_transport", "--transport is tcp or udp."))
		}
	}
	if sub == "set" && o.port == 0 && !proxySet && o.region == "" {
		return env.P.Refuse(refusal("usage", "dcloud endpoint set <service> <name> needs --port, --proxy-protocol or --region."))
	}
	return withTarget(env, func(a *App) error {
		svc, err := a.service(args[1])
		if err != nil {
			return err
		}
		base := "/services/" + esc(svc.Svc) + "/endpoints"
		if sub == "add" {
			body := map[string]any{"type": args[2]}
			if o.port != 0 {
				body["port"] = o.port
			}
			if o.transport != "" {
				body["transport"] = o.transport
			}
			if proxySet && proxyOn {
				body["proxy_protocol"] = true
			}
			if o.region != "" && o.region != "all" {
				body["region"] = o.region
			}
			if o.name != "" {
				body["name"] = o.name
			}
			if o.label != "" {
				body["label"] = o.label
			}
			var e endpoint
			if err := a.do("POST", base, body, &e); err != nil {
				return err
			}
			return a.showEndpoint(svc, e, "Added")
		}
		e, err := a.findEndpoint(svc, args[2])
		if err != nil {
			return err
		}
		switch sub {
		case "set":
			body := map[string]any{}
			if o.port != 0 {
				body["port"] = o.port
			}
			if proxySet {
				body["proxy_protocol"] = proxyOn
			}
			if o.region != "" {
				body["region"] = strings.TrimPrefix(o.region, "all") // "" is every region
			}
			var out endpoint
			if err := a.do("PATCH", base+"/"+esc(e.ID), body, &out); err != nil {
				return err
			}
			return a.showEndpoint(svc, out, "Changed")
		case "regenerate":
			if err := a.confirm(fmt.Sprintf("Regenerate %s? %s stops working at once.", e.Label, e.URL)); err != nil {
				return err
			}
			var out endpoint
			if err := a.do("POST", base+"/"+esc(e.ID)+"/regenerate", map[string]any{}, &out); err != nil {
				return err
			}
			return a.showEndpoint(svc, out, "Regenerated")
		}
		if err := a.confirm(fmt.Sprintf("Remove %s (%s) from %s? It stops answering at once.", dash(e.Label), e.URL, svc.Name)); err != nil {
			return err
		}
		p := base + "/" + esc(e.ID)
		if o.force {
			p += "?force=true"
		}
		if err := a.cl.Do(a.ctx, "DELETE", p, nil, nil); err != nil {
			return a.apiFail(err)
		}
		if a.JSON {
			a.P.Result(map[string]any{"status": "removed", "service": svc.Name, "endpoint": e.ID})
		} else {
			a.done("Removed %s from %s.", e.URL, svc.Name)
		}
		return nil
	})
}

// findEndpoint is the endpoint of svc whose reference name (case ignored) or id is key.
func (a *App) findEndpoint(svc service, key string) (endpoint, error) {
	eps, err := a.endpoints(svc.Svc)
	if err != nil {
		return endpoint{}, err
	}
	for _, e := range eps {
		if e.ID == key || (e.Label != "" && strings.EqualFold(e.Label, key)) {
			return e, nil
		}
	}
	return endpoint{}, a.refuse("endpoint_not_found", fmt.Sprintf("%s has no address named %s. See `dcloud domains %s`.", svc.Name, key, svc.Name))
}

func (a *App) showEndpoint(svc service, e endpoint, verb string) error {
	if a.JSON {
		a.P.Result(e)
		return nil
	}
	a.done("%s an address for %s.", verb, svc.Name)
	proxy := ""
	if e.ProxyProtocol {
		proxy = "PROXY protocol v2 on"
	}
	fields := []out.Field{{Name: "Address", Value: e.URL}, {Name: "ID", Value: e.ID}, {Name: "Type", Value: e.Type}, {Name: "Goes to", Value: "container port " + strconv.Itoa(e.Port) + " (" + transportOf(e) + ")"}, {Name: "Region", Value: regionOf(e)}, {Name: "Headers", Value: proxy}}
	if e.Label != "" {
		fields = append(fields, out.Field{Name: "In variables", Value: "{{ " + svc.Name + ".$URL." + e.Label + " }}"})
	}
	a.card(firstNonEmpty(e.Label, e.ID), fields...)
	return nil
}

// regionOf is where a public TCP or UDP address sends its traffic; "" for the other types.
func regionOf(e endpoint) string {
	if e.Type != "public_tcp" && e.Type != "public_udp" {
		return ""
	}
	if e.Region == "" {
		return "every region, the closest first"
	}
	return e.Region
}

func transportOf(e endpoint) string {
	if e.Transport == "" {
		return "tcp"
	}
	return e.Transport
}
