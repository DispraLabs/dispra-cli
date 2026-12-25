package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/api"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

// Templates: search and read the Marketplace (https://dispralabs.com/cloud/templates), import a template into an environment, and list
// an environment's past imports.

type listing struct {
	Slug    string   `json:"slug"`
	Title   string   `json:"title"`
	Summary string   `json:"summary"`
	Tags    []string `json:"tags"`
	Imports int      `json:"imports"`
	Version int      `json:"version"`
	Creator struct {
		Name     string `json:"name"`
		Username string `json:"username"`
	} `json:"creator"`
	UpdatedAt string `json:"updated_at"`
}

type listingDetail struct {
	listing
	DescriptionMD string     `json:"description_md"`
	Docs          []tplDoc   `json:"docs"`
	Creates       tplCreates `json:"creates"`
}

type tplDoc struct {
	Path      string `json:"path"`
	Title     string `json:"title"`
	ContentMD string `json:"content_md,omitempty"`
}

type tplCreates struct {
	Services []struct {
		Name  string `json:"name"`
		Group string `json:"group"`
		Image string `json:"image"`
		Ports []int  `json:"ports"`
	} `json:"services"`
	Volumes []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	} `json:"volumes"`
	Groups         []string    `json:"groups"`
	VariablesToSet []ownerName `json:"variables_to_set"`
}

type ownerName struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

func (o ownerName) String() string { return o.Owner + "." + o.Name }

// neededValue is a variable the template asks for: its owner as the environment names it, and key ("owner/NAME", the template's own names),
// under which its value is sent.
type neededValue struct {
	Key string `json:"key"`
	ownerName
}

func (n neededValue) String() string {
	if n.Owner == "project" {
		return n.Name
	}
	return n.ownerName.String()
}

// setFlag is --set <service>.NAME=value (NAME=value for a shared variable), once per value.
type setFlag map[string]string

func (s setFlag) String() string { return "" }
func (s setFlag) Set(v string) error {
	name, value, ok := strings.Cut(v, "=")
	if !ok || name == "" {
		return fmt.Errorf("write it as <service>.NAME=value, or NAME=value for a shared variable")
	}
	s[strings.TrimPrefix(name, "project.")] = value
	return nil
}

// notice is a warning or refusal of an import plan: {code, message} (a bare string is read as the message).
type notice struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (n *notice) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		n.Message = s
		return nil
	}
	type plain notice
	return json.Unmarshal(b, (*plain)(n))
}

type renamedName struct {
	From    string `json:"from"`
	Name    string `json:"name"`
	Renamed bool   `json:"renamed"`
}

// importPlan is what an import would do (the preview), or did (the import adds import, created and deployments).
type importPlan struct {
	Template struct {
		Slug    string `json:"slug"`
		Tpl     string `json:"tpl"`
		Version int    `json:"version"`
		Title   string `json:"title"`
	} `json:"template"`
	Subnets   []planSubnet  `json:"subnets"`
	Services  []renamedName `json:"services"`
	Addresses []planAddress `json:"addresses"`
	Volumes   []renamedName `json:"volumes"`
	Groups    []struct {
		Name   string `json:"name"`
		Merged bool   `json:"merged"`
	} `json:"groups"`
	SharedVariables []struct {
		Name         string `json:"name"`
		KeptExisting bool   `json:"kept_existing"`
	} `json:"shared_variables"`
	NeedsValues []neededValue `json:"needs_values"`
	Warnings    []notice      `json:"warnings"`
	Refusals    []notice      `json:"refusals"`
	Import      string        `json:"import"`
	Created     struct {
		Services []struct {
			Name string `json:"name"`
			Svc  string `json:"svc"`
		} `json:"services"`
	} `json:"created"`
	Deployments []depRef `json:"deployments"`
}

// planAddress is an address the import creates (or created): on the template's container port, with the subdomain in Name.
type planAddress struct {
	Key        string `json:"key"`
	Service    string `json:"service"`
	Type       string `json:"type"`
	Port       int    `json:"port"`
	Label      string `json:"label"`
	Address    string `json:"address"`
	PublicPort int    `json:"public_port"`
}

// String is the address as --address names it: <service>.<name in references>.
func (x planAddress) String() string { return x.Service + "." + x.Label }

// line is the address for people: where it is and the port of the service it reaches.
func (x planAddress) line() string {
	at := x.Address
	switch {
	case x.Type == "private":
		at = firstNonEmpty(at, "a private address")
	case x.Type == "public_http":
		at = "https://" + at
	case x.PublicPort > 0:
		at = fmt.Sprintf("%s:%d", at, x.PublicPort)
	}
	return fmt.Sprintf("%s: %s to port %d", x, at, x.Port)
}

// addressFlag is --address <service>=<subdomain>, or <service>.<name>=<subdomain> for a service with several, once per address.
type addressFlag map[string]string

func (s addressFlag) String() string { return "" }
func (s addressFlag) Set(v string) error {
	of, name, ok := strings.Cut(v, "=")
	if !ok || of == "" || name == "" {
		return fmt.Errorf("write it as <service>=my-app, or <service>.<name>=my-app for a service with several addresses")
	}
	s[of] = name
	return nil
}

// takeAddresses matches what --address gave with the plan's public addresses: the subdomains to send, by key.
func takeAddresses(list []planAddress, given addressFlag) (map[string]string, error) {
	out := map[string]string{}
	names := []string{}
	for _, x := range list {
		if x.Type != "private" {
			names = append(names, x.String())
		}
	}
	for of, name := range given {
		var hits []planAddress
		for _, x := range list {
			from, _, _ := strings.Cut(x.Key, "/") // the template's own name of the service
			if x.Type != "private" && slices.Contains([]string{x.String(), x.Service, from + "." + x.Label, from}, of) {
				hits = append(hits, x)
			}
		}
		switch {
		case len(hits) == 1:
			out[hits[0].Key] = name
		case len(hits) > 1:
			return nil, fmt.Errorf("%s has more than one address: write it as <service>.<name> (%s)", of, strings.Join(names, ", "))
		default:
			return nil, fmt.Errorf("the template has no public address %s: it has %s", of, firstNonEmpty(strings.Join(names, ", "), "none"))
		}
	}
	return out, nil
}

// planSubnet is a subnet the imported services could join.
type planSubnet struct {
	Sbn     string `json:"sbn"`
	Name    string `json:"name"`
	VPCName string `json:"vpc_name"`
}

func (s planSubnet) String() string { return s.VPCName + "/" + s.Name }

// pickSubnet finds the subnet --subnet names among those of the plan: its id, its name, or vpc/name when two VPCs have one of that name.
func pickSubnet(list []planSubnet, want string) (planSubnet, error) {
	var hits []planSubnet
	names := []string{}
	for _, s := range list {
		if s.Sbn == want || s.Name == want || s.String() == want {
			hits = append(hits, s)
		}
		names = append(names, s.String())
	}
	switch {
	case len(hits) == 1:
		return hits[0], nil
	case len(hits) > 1:
		return planSubnet{}, fmt.Errorf("more than one VPC has a subnet named %s: write it as <vpc>/<subnet> (%s)", want, strings.Join(names, ", "))
	case len(list) == 0:
		return planSubnet{}, fmt.Errorf("the project has no VPC with a subnet in its region: see dcloud vpc")
	}
	return planSubnet{}, fmt.Errorf("the project has no subnet %s in its region: it has %s", want, strings.Join(names, ", "))
}

// depRef names a deployment and its service.
type depRef struct {
	Svc string `json:"svc"`
	Dep string `json:"dep"`
}

// decodeBoth reads an answer as its typed form (to show it) and as it came (to pass it on with --json, new fields included).
// pagedRaw is a list page's data as it came, and its place (metadata.pagination).
type pagedRaw struct {
	data  json.RawMessage
	place *api.Pagination
}

func (p *pagedRaw) UnmarshalJSON(b []byte) error {
	p.data = append(json.RawMessage(nil), b...)
	return nil
}
func (p *pagedRaw) SetMetadata(m api.Metadata) {
	p.place = m.Pagination
}

// both is the data typed, and as --json prints it: next_cursor and pagination beside the list.
func (p *pagedRaw) both(typed any) map[string]any {
	m := decodeBoth(p.data, typed)
	if p.place != nil {
		if p.place.NextCursor != "" {
			m["next_cursor"] = p.place.NextCursor
		}
		m["pagination"] = p.place
	}
	return m
}

// list decodes the list named key into out.
func (p *pagedRaw) list(key string, out any) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(p.data, &m); err != nil {
		return err
	}
	b, err := json.Marshal(map[string]json.RawMessage{key: m[key]})
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func decodeBoth(raw json.RawMessage, typed any) map[string]any {
	_ = json.Unmarshal(raw, typed)
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	return m
}

// withClient opens the client without a project or environment (the Marketplace is the same for everyone).
func withClient(env Env, fn func(a *App) error) int {
	a, err := open(env)
	if err != nil {
		return exit(err)
	}
	defer a.close()
	return exit(fn(a))
}

// templatesFlags: dcloud templates [search words] [--tag t] lists Marketplace templates.
func templatesFlags(fs *flag.FlagSet) func(Env, []string) int {
	tag := fs.String("tag", "", "only templates with this tag")
	pg := pagingFlags(fs, 0, "")
	return func(env Env, args []string) int {
		return withClient(env, func(a *App) error {
			path := "/marketplace/templates" + pg.query(map[string]string{"q": strings.TrimSpace(strings.Join(args, " ")), "tag": *tag})
			var raw pagedRaw
			if err := a.get(path, &raw); err != nil {
				return err
			}
			var res struct {
				Templates []listing `json:"templates"`
			}
			m := raw.both(&res)
			if a.JSON {
				if m["templates"] == nil {
					m["templates"] = []any{}
				}
				a.P.Result(m)
				return nil
			}
			if len(res.Templates) == 0 {
				a.say("No templates match. Browse them all at https://dispralabs.com/cloud/templates")
				return nil
			}
			rows := [][]string{}
			for _, t := range res.Templates {
				rows = append(rows, []string{t.Slug, t.Title, fmt.Sprint(t.Imports), dash(strings.Join(t.Tags, ",")), dash(t.Summary)})
			}
			a.table([]string{"TEMPLATE", "TITLE", "IMPORTS", "TAGS", "SUMMARY"}, rows)
			a.sayPlace(raw.place)
			a.say("> Read one: dcloud template <slug>\n> Import it: dcloud import <slug>")
			return nil
		})
	}
}

// docsFlag is --docs (list a template's docs) or --docs <path> / --docs=<path> (print one).
type docsFlag struct {
	on   bool
	path string
}

func (d *docsFlag) String() string   { return d.path }
func (d *docsFlag) IsBoolFlag() bool { return true }
func (d *docsFlag) Set(s string) error {
	d.on = true
	if s != "true" {
		d.path = s
	}
	return nil
}

// templateFlags: dcloud template <slug> [--docs [path]] reads a Marketplace template: its listing, its docs list, or one doc.
func templateFlags(fs *flag.FlagSet) func(Env, []string) int {
	var docs docsFlag
	fs.Var(&docs, "docs", "list the template's docs; --docs <path> prints one")
	return func(env Env, args []string) int {
		slug := arg(args, 0)
		if docs.on && docs.path == "" {
			docs.path = arg(args, 1)
		} else if len(args) > 1 {
			slug = ""
		}
		if slug == "" || len(args) > 2 {
			return env.P.Refuse(refusal("usage", "usage: dcloud template <slug> [--docs [path]]"))
		}
		return withClient(env, func(a *App) error {
			base := "/marketplace/templates/" + esc(slug)
			switch {
			case docs.path != "":
				var raw json.RawMessage
				if err := a.get(base+"/docs/"+docPath(docs.path), &raw); err != nil {
					return err
				}
				var d tplDoc
				m := decodeBoth(raw, &d)
				if a.JSON {
					a.P.Result(m)
					return nil
				}
				fmt.Fprintln(a.stdout(), strings.TrimRight(d.ContentMD, "\n"))
				return nil
			case docs.on:
				var raw json.RawMessage
				if err := a.get(base+"/docs", &raw); err != nil {
					return err
				}
				var res struct {
					Docs []tplDoc `json:"docs"`
				}
				m := decodeBoth(raw, &res)
				if a.JSON {
					if m["docs"] == nil {
						m["docs"] = []any{}
					}
					a.P.Result(m)
					return nil
				}
				if len(res.Docs) == 0 {
					a.say("%s has no docs.", slug)
					return nil
				}
				rows := [][]string{}
				for _, d := range res.Docs {
					rows = append(rows, []string{d.Path, d.Title})
				}
				a.table([]string{"PATH", "TITLE"}, rows)
				a.say("> Read one: dcloud template %s --docs <path>", slug)
				return nil
			}
			var raw json.RawMessage
			if err := a.get(base, &raw); err != nil {
				return err
			}
			var l listingDetail
			m := decodeBoth(raw, &l)
			if a.JSON {
				a.P.Result(m)
				return nil
			}
			a.showListing(l)
			return nil
		})
	}
}

// docPath escapes each segment of a doc's path, keeping its slashes.
func docPath(p string) string {
	parts := strings.Split(strings.Trim(p, "/"), "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

func (a *App) showListing(l listingDetail) {
	w, look := a.stdout(), a.P.OutLook
	head := func(s string) { fmt.Fprintf(w, "\n%s\n", look.Bold(s)) }
	fields := []out.Field{{Name: "Template", Value: l.Slug}, {Name: "By", Value: firstNonEmpty(l.Creator.Name, l.Creator.Username)}, {Name: "Version", Value: fmt.Sprint(l.Version)},
		{Name: "Imports", Value: fmt.Sprint(l.Imports)}, {Name: "Updated", Value: when(l.UpdatedAt)}, {Name: "Tags", Value: strings.Join(l.Tags, ", ")}}
	fmt.Fprint(w, look.Card(firstNonEmpty(l.Title, l.Slug), append([]out.Field{{Name: "About", Value: l.Summary}}, fields...)))
	head("What it creates")
	rows := []out.Field{}
	for _, s := range l.Creates.Services {
		extra := []string{}
		if s.Group != "" {
			extra = append(extra, "resource group "+s.Group)
		}
		if len(s.Ports) > 0 {
			ps := []string{}
			for _, p := range s.Ports {
				ps = append(ps, fmt.Sprint(p))
			}
			extra = append(extra, "port "+strings.Join(ps, ", "))
		}
		line := s.Name
		if len(extra) > 0 {
			line += " (" + strings.Join(extra, "; ") + ")"
		}
		rows = append(rows, out.Field{Name: "  service", Value: line})
	}
	for _, v := range l.Creates.Volumes {
		rows = append(rows, out.Field{Name: "  volume", Value: fmt.Sprintf("%s (%s, created empty)", v.Name, human(v.Size))})
	}
	for _, g := range l.Creates.Groups {
		rows = append(rows, out.Field{Name: "  resource group", Value: g})
	}
	fmt.Fprint(w, look.Card("", rows))
	if len(l.Creates.VariablesToSet) > 0 {
		head("Variables you'll need to set")
		for _, v := range l.Creates.VariablesToSet {
			fmt.Fprintf(w, "  %s\n", out.Clean(v.String()))
		}
	}
	if d := strings.TrimSpace(l.DescriptionMD); d != "" {
		fmt.Fprintf(w, "\n%s\n", d)
	}
	fmt.Fprintln(w)
	if len(l.Docs) > 0 {
		a.say("> Its docs (%d): dcloud template %s --docs", len(l.Docs), l.Slug)
	}
	a.say("> Import it into an environment: dcloud import %s", l.Slug)
}

// importFlags: dcloud import <slug> previews the import into the environment, asks for the values the template needs, asks, imports, and with --wait follows every deployment.
func importFlags(fs *flag.FlagSet) func(Env, []string) int {
	wait := fs.Bool("wait", false, "wait until every imported service's deployment ends (exit 1 if one fails)")
	subnet := fs.String("subnet", "", "a subnet of the project's VPCs the services join: its name, vpc/name or sbn_ id (default: the environment's own network)")
	addresses := addressFlag{}
	fs.Var(addresses, "address", "the subdomain of a public address, `<service>=my-app` (<service>.<name>=my-app for a service with several); repeat it for more (default: a generated one)")
	set := setFlag{}
	fs.Var(set, "set", "a value the template asks for, `<service>.NAME=value` (NAME=value for a shared variable); repeat it for more")
	return func(env Env, args []string) int {
		slug := arg(args, 0)
		if slug == "" || len(args) > 1 {
			return env.P.Refuse(refusal("usage", "usage: dcloud import <slug> [--set <service>.NAME=value]... [--address <service>=<subdomain>]... [--subnet <name>] [--yes] [--wait]"))
		}
		return withTarget(env, func(a *App) error { return a.importTemplate(slug, set, addresses, *subnet, *wait) })
	}
}

// takeValues matches what --set gave with the variables the template asks for: the values to send, by key, and what is still missing.
func takeValues(needs []neededValue, set setFlag) (values map[string]string, missing []neededValue, unknown []string) {
	values, used := map[string]string{}, map[string]bool{}
	for _, n := range needs {
		found := false
		for _, name := range []string{n.String(), strings.Replace(n.Key, "/", ".", 1)} { // web-2.NAME, or the template's own web.NAME
			if v, ok := set[name]; ok && !found {
				values[n.Key], used[name], found = v, true, true
			}
		}
		if !found {
			missing = append(missing, n)
		}
	}
	for name := range set {
		if !used[name] {
			unknown = append(unknown, name)
		}
	}
	sort.Strings(unknown)
	return values, missing, unknown
}

// askValues asks a person for each missing value; Enter leaves one for later.
func (a *App) askValues(values map[string]string, missing []neededValue) (left []neededValue) {
	a.say("The template needs these values. Press Enter to leave one for later: its service is then created but not deployed.")
	for _, n := range missing {
		a.P.Ask("Value of "+n.String()+":", "")
		line, _ := a.input().ReadString('\n')
		if v := strings.TrimRight(line, "\r\n"); v != "" {
			values[n.Key] = v
		} else {
			left = append(left, n)
		}
	}
	return left
}

func (a *App) importTemplate(slug string, set setFlag, addresses addressFlag, subnet string, wait bool) error {
	path := "/environments/" + esc(a.env) + "/template-imports"
	body := map[string]any{"template": slug}
	var raw json.RawMessage
	if err := a.do("POST", path+"/preview", body, &raw); err != nil {
		return err
	}
	var p importPlan
	plan := decodeBoth(raw, &p)
	var chosen map[string]string // the subdomains asked for, by address key
	if len(addresses) > 0 {      // ask again with them: the plan then says whether each can be used
		var err error
		if chosen, err = takeAddresses(p.Addresses, addresses); err != nil {
			return fail(a.P.Refuse(refusal("unknown_address", strings.ToUpper(err.Error()[:1])+err.Error()[1:]+". Nothing changed.")))
		}
		body["addresses"], raw, p = chosen, nil, importPlan{}
		if err := a.do("POST", path+"/preview", body, &raw); err != nil {
			return err
		}
		plan = decodeBoth(raw, &p)
	}
	title := firstNonEmpty(p.Template.Title, slug)
	if len(p.Refusals) > 0 {
		if !a.JSON {
			a.showImportPlan(p, "", chosen)
		}
		msgs := []string{}
		for _, r := range p.Refusals {
			msgs = append(msgs, r.Message)
		}
		return fail(a.P.Refuse(out.Refusal{Status: "refused", Code: "import_refused", Extra: map[string]any{"plan": plan},
			Message: fmt.Sprintf("%s can't be imported into %s: %s. Nothing changed.", title, a.envNm, strings.Join(msgs, "; "))}))
	}
	joins := ""
	if subnet != "" {
		s, err := pickSubnet(p.Subnets, subnet)
		if err != nil {
			return fail(a.P.Refuse(refusal("unknown_subnet", strings.ToUpper(err.Error()[:1])+err.Error()[1:]+". Nothing changed.")))
		}
		body["subnet"], plan["subnet"], joins = s.Sbn, s.Sbn, s.String()
	}
	values, missing, unknown := takeValues(p.NeedsValues, set)
	if len(unknown) > 0 {
		names := []string{}
		for _, n := range p.NeedsValues {
			names = append(names, n.String())
		}
		return fail(a.P.Refuse(refusal("unknown_value", fmt.Sprintf("%s doesn't ask for %s. It asks for: %s. Nothing changed.", title, strings.Join(unknown, ", "), firstNonEmpty(strings.Join(names, ", "), "nothing")))))
	}
	ask := func() string {
		s := fmt.Sprintf("Import %s into %s? It creates %d services and deploys them.", title, a.envNm, len(p.Services))
		if len(missing) > 0 {
			names := []string{}
			for _, n := range missing {
				names = append(names, n.String())
			}
			s = fmt.Sprintf("Import %s into %s? It creates %d services and deploys those that don't wait for a value (%s).", title, a.envNm, len(p.Services), strings.Join(names, ", "))
		}
		return s
	}
	how := " Review the plan and run again with --yes."
	if len(missing) > 0 {
		how = " Review the plan and run again with --yes and --set <service>.NAME=value for each value it needs."
	}
	if !a.Yes && (a.JSON || a.AgentMode) { // one refusal that carries the plan to review
		if !a.JSON {
			a.showImportPlan(p, joins, chosen)
		}
		return fail(a.P.Refuse(out.Refusal{Status: "action_required", Code: "confirmation_required", Action: "confirm",
			Message: ask() + how, Extra: map[string]any{"plan": plan}}))
	}
	if !a.JSON {
		a.showImportPlan(p, joins, chosen)
	}
	if len(missing) > 0 && !a.Yes {
		missing = a.askValues(values, missing)
	}
	if err := a.confirm(ask()); err != nil {
		return err
	}
	if len(values) > 0 {
		body["values"] = values
	}
	raw = nil
	if err := a.do("POST", path, body, &raw); err != nil {
		return err
	}
	var r importPlan
	res := decodeBoth(raw, &r)
	names := map[string]string{}
	for _, s := range r.Created.Services {
		names[s.Svc] = s.Name
	}
	if !a.JSON {
		a.done("Imported %s into %s (%s).", firstNonEmpty(r.Template.Title, title), a.envNm, r.Import)
		for _, d := range r.Deployments {
			a.say("  %s: deploying (%s)", firstNonEmpty(names[d.Svc], d.Svc), d.Dep)
		}
		for _, x := range r.Addresses {
			a.say("  %s", x.line())
		}
		for _, x := range r.Warnings {
			a.P.Warn(x.Message)
		}
		if len(r.NeedsValues) > 0 {
			a.say("Set these variables, then deploy the services that wait for them:")
			for _, v := range r.NeedsValues {
				if v.Owner == "project" {
					a.say("> dcloud vars set %s=...", v.Name)
				} else {
					a.say("> dcloud vars set %s=... --service %s", v.Name, v.Owner)
				}
			}
			for _, s := range r.Created.Services {
				if !slices.ContainsFunc(r.Deployments, func(d depRef) bool { return d.Svc == s.Svc }) {
					a.say("> dcloud deploy %s", s.Name)
				}
			}
		}
	}
	if !wait {
		if a.JSON {
			res["status"] = "ok"
			res["environment"] = a.env
			a.P.Result(res)
		} else if len(r.Deployments) > 0 {
			a.say("> See how they do: dcloud status\n> Read a build: dcloud logs <service> --build <dep_...>")
		}
		return nil
	}
	states, failed, err := a.waitDeployments(r.Deployments, names)
	if err != nil {
		return err
	}
	if a.JSON {
		res["status"] = map[bool]string{true: "failed", false: "ok"}[failed]
		res["environment"] = a.env
		res["deployments"] = states
		a.P.Result(res)
	}
	if failed {
		return fail(1)
	}
	return nil
}

// waitDeployments polls every deployment of an import, or of a dcloud.yaml, until each ends; failed is true when one didn't go live.
func (a *App) waitDeployments(refs []depRef, names map[string]string) ([]map[string]any, bool, error) {
	states := make([]map[string]any, len(refs))
	last := make([]string, len(refs))
	done, start := 0, time.Now()
	var sp *out.Spinner
	defer func() { sp.Stop() }()
	for done < len(refs) {
		for i, d := range refs {
			if states[i] != nil {
				continue
			}
			var dep deployment
			if err := a.get("/services/"+esc(d.Svc)+"/deployments/"+esc(d.Dep), &dep); err != nil {
				return nil, false, err
			}
			name := firstNonEmpty(names[d.Svc], d.Svc)
			if dep.State != last[i] {
				sp.Stop()
				a.deploymentState(name, d.Dep, dep.State, time.Since(start))
				sp, last[i] = a.spin("Waiting for %s", count(int64(len(refs)-done), "deployment", "deployments")), dep.State
			}
			if finalStates[dep.State] {
				states[i] = map[string]any{"service": name, "svc": d.Svc, "dep": d.Dep, "state": dep.State, "error_code": dep.ErrorCode}
				done++
			}
		}
		if done == len(refs) {
			break
		}
		select {
		case <-a.ctx.Done():
			return nil, false, a.apiFail(a.ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
	sp.Stop()
	failed := false
	for i, s := range states {
		if s["state"] != "live" {
			failed = true
		}
		a.deploymentEnded(str(s["service"]), refs[i].Svc, str(s["dep"]), str(s["state"]), str(s["error_code"]), time.Since(start))
	}
	return states, failed, nil
}

// showImportPlan prints the plan; named are the addresses (by key) whose subdomain was chosen.
func (a *App) showImportPlan(p importPlan, joins string, named map[string]string) {
	w := a.P.PlanWriter()
	fmt.Fprintf(w, "Importing %s (version %d) into %s:\n", firstNonEmpty(p.Template.Title, p.Template.Slug), p.Template.Version, a.envNm)
	for _, kind := range []struct {
		name string
		list []renamedName
	}{{"service", p.Services}, {"volume", p.Volumes}} {
		for _, x := range kind.list {
			if x.Renamed {
				fmt.Fprintf(w, "+ %s %s (renamed from %s: the name is taken)\n", kind.name, x.Name, x.From)
			} else {
				fmt.Fprintf(w, "+ %s %s\n", kind.name, x.Name)
			}
		}
	}
	for _, x := range p.Addresses {
		if x.Type != "private" && named[x.Key] == "" {
			fmt.Fprintf(w, "+ address %s: a new one to port %d\n", x, x.Port) // the name in the plan is only free, not kept for this import
			continue
		}
		fmt.Fprintf(w, "+ address %s\n", x.line())
	}
	for _, g := range p.Groups {
		if g.Merged {
			fmt.Fprintf(w, "~ resource group %s (merged into your existing one)\n", g.Name)
		} else {
			fmt.Fprintf(w, "+ resource group %s\n", g.Name)
		}
	}
	for _, v := range p.SharedVariables {
		if v.KeptExisting {
			fmt.Fprintf(w, "= shared variable %s (kept your existing value)\n", v.Name)
		} else {
			fmt.Fprintf(w, "+ shared variable %s\n", v.Name)
		}
	}
	if joins != "" {
		fmt.Fprintf(w, "Network: subnet %s\n", joins)
	} else if len(p.Subnets) > 0 {
		names := []string{}
		for _, s := range p.Subnets {
			names = append(names, s.String())
		}
		fmt.Fprintf(w, "Network: the environment's own (--subnet joins a VPC: %s)\n", strings.Join(names, ", "))
	}
	if len(p.NeedsValues) > 0 {
		names := []string{}
		for _, v := range p.NeedsValues {
			names = append(names, v.String())
		}
		fmt.Fprintf(w, "Needs values: %s\n", strings.Join(names, ", "))
	}
	for _, x := range p.Warnings {
		fmt.Fprintf(w, "warning: %s\n", x.Message)
	}
	for _, x := range p.Refusals {
		fmt.Fprintf(w, "refused: %s\n", x.Message)
	}
}

// cmdImports lists the environment's past template imports.
func cmdImports(env Env, args []string) int {
	if len(args) > 0 {
		return env.P.Refuse(refusal("usage", "usage: dcloud imports"))
	}
	return withTarget(env, func(a *App) error {
		var raw json.RawMessage
		if err := a.get("/environments/"+esc(a.env)+"/template-imports", &raw); err != nil {
			return err
		}
		var res struct {
			Imports []struct {
				Import   string `json:"import"`
				Template struct {
					Slug  string `json:"slug"`
					Title string `json:"title"`
				} `json:"template"`
				Version   int    `json:"version"`
				CreatedAt string `json:"created_at"`
				Services  []struct {
					Name string `json:"name"`
				} `json:"services"`
			} `json:"imports"`
		}
		m := decodeBoth(raw, &res)
		if a.JSON {
			if m["imports"] == nil {
				m["imports"] = []any{}
			}
			m["environment"] = a.env
			a.P.Result(m)
			return nil
		}
		if len(res.Imports) == 0 {
			a.say("Nothing was imported into %s yet.\n> Find a template: dcloud templates", a.envNm)
			return nil
		}
		rows := [][]string{}
		for _, x := range res.Imports {
			svcs := []string{}
			for _, s := range x.Services {
				svcs = append(svcs, s.Name)
			}
			rows = append(rows, []string{dash(x.Template.Slug), fmt.Sprint(x.Version), dash(strings.Join(svcs, ", ")), dash(when(x.CreatedAt)), x.Import})
		}
		a.table([]string{"TEMPLATE", "VERSION", "SERVICES", "IMPORTED", "ID"}, rows)
		return nil
	})
}
