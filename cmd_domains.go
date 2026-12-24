package main

import (
	"errors"
	"flag"
	"fmt"
	"regexp"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/api"
)

// labelRe is an endpoint's reference name ({{ <service>.$URL.<label> }}): the service name rule.
var labelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)

type endpoint struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Scope    string `json:"scope"`
	Address  string `json:"address"`
	URL      string `json:"url"`
	Port     int    `json:"port"`
	Custom   bool   `json:"custom"`
	Verified *bool  `json:"verified"`
	State    string `json:"state"`
	Label    string `json:"label"` // its name in references: {{ <service>.$URL.<label> }}; "" for a replica address
	// Transport is tcp or udp; ProxyProtocol: the edge sends PROXY v2 headers (public_tcp, public_udp).
	Transport     string `json:"transport"`
	ProxyProtocol bool   `json:"proxy_protocol"`
	Region        string `json:"region"` // public_tcp, public_udp: where its traffic goes, "" for every region; a replica address: the replica's region
}

func (a *App) endpoints(svc string) ([]endpoint, error) {
	var out struct {
		Endpoints []endpoint `json:"endpoints"`
	}
	err := a.get("/services/"+esc(svc)+"/endpoints", &out)
	return out.Endpoints, err
}

// cmdDomains lists a service's endpoints and custom domains, or every service's in the environment.
func cmdDomains(env Env, args []string) int {
	return withTarget(env, func(a *App) error {
		var svcs []service
		if name := arg(args, 0); name != "" {
			s, err := a.service(name)
			if err != nil {
				return err
			}
			svcs = []service{s}
		} else {
			all, err := a.services()
			if err != nil {
				return err
			}
			svcs = all
		}
		type row struct {
			Service string `json:"service"`
			Svc     string `json:"svc"`
			endpoint
		}
		list := []row{}
		for _, s := range svcs {
			eps, err := a.endpoints(s.Svc)
			if err != nil {
				return err
			}
			for _, e := range eps {
				list = append(list, row{s.Name, s.Svc, e})
			}
		}
		if a.JSON {
			a.P.Result(map[string]any{"environment": a.env, "endpoints": list})
			return nil
		}
		if len(list) == 0 {
			a.say("No endpoints or domains yet.\n> Add a public address: dcloud endpoint add <service> public_http\n> Add your own domain: dcloud domain add <service> <domain>")
			return nil
		}
		rows := [][]string{}
		for _, r := range list {
			kind := r.Type
			if r.Custom {
				kind = "custom"
			}
			ref := ""
			if r.Label != "" {
				ref = "$URL." + r.Label
			}
			tr := transportOf(r.endpoint)
			if r.ProxyProtocol {
				tr += "+proxy"
			}
			if r.Region != "" && (r.Type == "public_tcp" || r.Type == "public_udp") {
				tr += " to " + r.Region
			}
			rows = append(rows, []string{r.Service, dash(ref), r.URL, kind, tr, fmt.Sprint(r.Port), dash(domainState(r.endpoint)), r.ID})
		}
		a.table([]string{"SERVICE", "REFERENCE", "ADDRESS", "TYPE", "TRANSPORT", "PORT", "STATE", "ID"}, rows)
		a.say("Use an address in a variable as {{ <service>.$URL.<name> }}, or .$HOST, .$PORT, .$PROTOCOL for a part.")
		return nil
	})
}

func domainState(e endpoint) string {
	if e.Custom && e.Verified != nil && !*e.Verified {
		return "unverified"
	}
	return e.State
}

// domainRecord is one DNS record a custom domain needs, and what the last check found.
type domainRecord struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Value   string `json:"value"`
	Purpose string `json:"purpose"`
	OK      *bool  `json:"ok"`
	Message string `json:"message"`
}

type customDomain struct {
	Dom     string         `json:"dom"`
	Domain  string         `json:"domain"`
	Status  string         `json:"status"`
	Reason  string         `json:"reason"`
	Message string         `json:"message"`
	Records []domainRecord `json:"records"`
}

// domainFlags: add <service> <domain> [--label name], rename <service> <name> <new-name>, remove <domain> [--force], verify <domain>.
func domainFlags(fs *flag.FlagSet) func(Env, []string) int {
	label := fs.String("label", "", "add: the domain's reference name, {{ <service>.$URL.<name> }} (default custom, custom-2, ...)")
	force := fs.Bool("force", false, "remove: remove it even while variables reference it (they then fail their next deploy until changed)")
	return func(env Env, args []string) int { return cmdDomain(env, args, *label, *force) }
}

func cmdDomain(env Env, args []string, label string, force bool) int {
	sub := arg(args, 0)
	usage := "usage: dcloud domain add <service> <domain> [--label name] | rename <service> <name> <new-name> | remove <domain> [--force] | verify <domain>"
	if !(sub == "add" && len(args) == 3 || sub == "rename" && len(args) == 4 || (sub == "remove" || sub == "verify") && len(args) == 2) {
		return env.P.Refuse(refusal("usage", usage))
	}
	for _, l := range []string{label, map[bool]string{true: arg(args, 3)}[sub == "rename"]} {
		if l != "" && !labelRe.MatchString(l) {
			return env.P.Refuse(refusal("invalid_label", "A reference name is 1 to 63 letters, digits, - and _, starting with a letter or digit."))
		}
	}
	return withTarget(env, func(a *App) error {
		if sub == "rename" {
			return a.renameEndpoint(args[1], args[2], args[3])
		}
		if sub == "add" {
			svc, err := a.service(args[1])
			if err != nil {
				return err
			}
			body := map[string]any{"domain": hostname(args[2])}
			if label != "" {
				body["label"] = label
			}
			var d customDomain
			if err := a.do("POST", "/services/"+esc(svc.Svc)+"/domains", body, &d); err != nil {
				return err
			}
			a.showDomain(d, fmt.Sprintf("Added %s to %s. Create these DNS records at your provider:", d.Domain, svc.Name), true)
			a.say("> Then check them: dcloud domain verify %s", d.Domain)
			return nil
		}
		host := hostname(args[1])
		svc, dom, err := a.findDomain(host)
		if err != nil {
			return err
		}
		if sub == "remove" {
			if err := a.confirm(fmt.Sprintf("Remove %s from %s? It stops answering at once.", host, svc.Name)); err != nil {
				return err
			}
			p := "/domains/" + esc(dom)
			if force {
				p += "?force=true"
			}
			if err := a.cl.Do(a.ctx, "DELETE", p, nil, nil); err != nil {
				// variables reference it by its name: say which, and how to go ahead anyway
				var ae *api.Error
				if errors.As(err, &ae) && strings.HasSuffix(strings.ToUpper(ae.Code), "ENDPOINT_IN_USE") {
					var u struct {
						Label     string   `json:"label"`
						Variables []string `json:"variables"`
					}
					who := "Variables"
					if a.cl.Do(a.ctx, "GET", "/services/"+esc(svc.Svc)+"/endpoints/"+esc(dom)+"/users", nil, &u) == nil && len(u.Variables) > 0 {
						who = fmt.Sprintf("{{ %s.$URL.%s }} is used by %s:", svc.Name, u.Label, strings.Join(u.Variables, ", "))
						return a.refuse("endpoint_in_use", fmt.Sprintf("%s change them first, or run dcloud domain remove %s --force (they then fail their next deploy).", who, host))
					}
					return a.refuse("endpoint_in_use", fmt.Sprintf("%s still use %s. Change them first, or run dcloud domain remove %s --force (they then fail their next deploy).", who, host, host))
				}
				return a.apiFail(err)
			}
			if a.JSON {
				a.P.Result(map[string]any{"status": "removed", "dom": dom, "domain": host, "service": svc.Name})
			} else {
				a.done("Removed %s from %s. Delete its DNS records at your provider.", host, svc.Name)
			}
			return nil
		}
		var d customDomain
		if err := a.do("POST", "/domains/"+esc(dom)+"/verify", nil, &d); err != nil {
			return err
		}
		a.showDomain(d, fmt.Sprintf("%s: %s %s", d.Domain, strings.ReplaceAll(d.Status, "_", " "), d.Message), d.Status == "verified" || d.Status == "live" || d.Status == "active")
		return nil
	})
}

// renameEndpoint renames the endpoint of service named from (case ignored) to to; the API rewrites every reference to it.
func (a *App) renameEndpoint(svcName, from, to string) error {
	svc, err := a.service(svcName)
	if err != nil {
		return err
	}
	eps, err := a.endpoints(svc.Svc)
	if err != nil {
		return err
	}
	for _, e := range eps {
		if e.Label != "" && strings.EqualFold(e.Label, from) {
			var out endpoint
			if err := a.do("PATCH", "/services/"+esc(svc.Svc)+"/endpoints/"+esc(e.ID), map[string]any{"label": to}, &out); err != nil {
				return err
			}
			if a.JSON {
				a.P.Result(map[string]any{"status": "renamed", "service": svc.Name, "endpoint": out.ID, "label": out.Label})
			} else {
				a.done("Renamed %s's %s to %s. Variables now use {{ %s.$URL.%s }}.", svc.Name, from, out.Label, svc.Name, out.Label)
			}
			return nil
		}
	}
	return a.refuse("endpoint_not_found", fmt.Sprintf("%s has no address named %s. See `dcloud domains %s`.", svc.Name, from, svc.Name))
}

func (a *App) showDomain(d customDomain, title string, good bool) {
	if a.JSON {
		a.P.Result(d)
		return
	}
	if title = strings.TrimSpace(title); good {
		a.done("%s", title)
	} else {
		a.say("%s", title)
	}
	rows := [][]string{}
	for _, r := range d.Records {
		check := "-"
		if r.OK != nil {
			check = map[bool]string{true: "ok", false: "missing"}[*r.OK]
		}
		rows = append(rows, []string{r.Type, r.Name, r.Value, check})
	}
	if len(rows) > 0 {
		a.table([]string{"TYPE", "NAME", "VALUE", "CHECK"}, rows)
	}
}

// findDomain is the service and dom_ id of a custom domain of the environment, by hostname.
func (a *App) findDomain(host string) (service, string, error) {
	svcs, err := a.services()
	if err != nil {
		return service{}, "", err
	}
	for _, s := range svcs {
		eps, err := a.endpoints(s.Svc)
		if err != nil {
			return service{}, "", err
		}
		for _, e := range eps {
			if e.Custom && strings.EqualFold(hostname(e.Address), host) {
				return s, e.ID, nil
			}
		}
	}
	return service{}, "", a.refuse("domain_not_found", fmt.Sprintf("No custom domain %s in %s (dcloud domains lists them).", host, a.envNm))
}

// hostname drops a scheme, path, port and trailing dot, lower-cased, as the API stores a domain.
func hostname(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "/:"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSuffix(s, ".")
}
