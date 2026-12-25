// Command dcloud is the Dispra Cloud CLI, for people and for AI agents: everything inside a project of a workspace (services, deployments,
// logs, shells, variables, volumes, buckets, domains, environments, and dcloud.yaml), the projects themselves, and the
// workspace's credits. People, buying credits and workspace settings are the dashboard's.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strings"

	"golang.org/x/term"

	"github.com/DispraLabs/dispra-cli/internal/agent"
	"github.com/DispraLabs/dispra-cli/internal/api"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

var version = "dev" // set with -ldflags "-X main.version=..."

const (
	defaultAPI    = "https://api.dispralabs.com"
	defaultDevAPI = "https://devapi.dispralabs.com"
	defaultApp    = "https://cloud.dispralabs.com"
)

// Common holds the flags every command accepts, before or after its name.
type Common struct {
	JSON, Yes    bool
	Project, Env string
}

func commonFlags(fs *flag.FlagSet, c *Common) {
	fs.BoolVar(&c.JSON, "json", c.JSON, "one JSON object per line on stdout")
	fs.BoolVar(&c.Yes, "yes", c.Yes, "answer confirmations (does not turn on agent mode)")
	fs.StringVar(&c.Project, "project", c.Project, "project id (prj_...), over dcloud.yaml's project:")
	fs.StringVar(&c.Env, "env", c.Env, "environment name or id, over dcloud.yaml's environment:")
}

// Env is what commands get to work with.
type Env struct {
	Common
	P         out.Printer
	Stdin     io.Reader
	Term      *os.File // the terminal Stdin is, when menus can use its arrow keys; nil: they ask for a number
	AgentMode bool
	AgentName string
	File      *fileTarget // the dcloud.yaml this command reads, when it reads one: it names the project and environment
	Getenv    func(string) string
	Client    func() (api.Client, error) // the API host (sessions), with User-Agent set
	// RunHeader is this run's X-Trace-Id and X-Flow (cli.<command>:<key>), sent on every request so the server's records of one run
	// form one flow. Debug is stderr when DCLOUD_DEBUG is set.
	RunHeader http.Header
	Debug     io.Writer
}

// newRunHeader names one dcloud run for the server's logs: a fresh trace id and the flow cli.<command>:<key>.
func newRunHeader(cmd string) http.Header {
	h := http.Header{}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	h.Set("X-Trace-Id", hex.EncodeToString(b))
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	k := make([]byte, 12)
	_, _ = rand.Read(k)
	for i := range k {
		k[i] = alphabet[int(k[i])%len(alphabet)]
	}
	h.Set("X-Flow", "cli."+cmd+":"+string(k))
	return h
}

// withRun is a client of this run: its User-Agent, run headers and debug output.
func (env Env) withRun(c api.Client) api.Client {
	c.UserAgent = fmt.Sprintf("dcloud/%s (agent=%s)", version, env.AgentName)
	c.Header = env.RunHeader
	c.Debug = env.Debug
	return c
}

// isTTY: /dev/null is a character device but not a terminal, so use x/term.
func isTTY(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

func stdinIsTTY() bool { return isTTY(os.Stdin) }

// command is one subcommand: flags adds its own flags; run gets the arguments left after flags.
type command struct {
	usage string
	help  string
	flags func(fs *flag.FlagSet) func(env Env, args []string) int
}

var commands map[string]command

func init() {
	commands = map[string]command{
		"upgrade": {"upgrade [version] [--check]", "install the latest dcloud (or the version given)", upgradeFlags},
		"version": {"version", "print the version", func(*flag.FlagSet) func(Env, []string) int {
			return func(env Env, _ []string) int { return printVersion(env.P) }
		}},
		"login":        {"login [--no-browser]", "sign in through the browser (device login)", loginFlags},
		"whoami":       {"whoami", "who this sign-in is", noFlags(cmdWhoami)},
		"logout":       {"logout", "sign out on this device", noFlags(cmdLogout)},
		"status":       {"status", "the environment's services and their deployments", noFlags(cmdStatus)},
		"services":     {"services", "same as status", noFlags(cmdStatus)},
		"service":      {"service delete <service>", "delete a service for good (its volumes are kept)", serviceFlags},
		"delete":       {"delete <service>", "delete a service for good, with its variables and addresses (asks first; its volumes are kept)", noFlags(cmdDelete)},
		"projects":     {"projects", "your workspace's projects", noFlags(cmdProjects)},
		"project":      {"project create <name> [--region india|us] | show <project> | update <project> [--name <new>] [--description <text>] | delete <project>", "create, show, change or delete a project", projectFlags},
		"credits":      {"credits | credits warn <rupees>|off", "the workspace's credits, and when to warn that they are low", noFlags(cmdCredits)},
		"partner":      {strings.TrimPrefix(partnerUsage, "usage: dcloud "), "for Dispra partners: what you earned, your customers, payouts and public page", partnerFlags},
		"environments": {"environments", "the project's environments", noFlags(cmdEnvironments)},
		"env":          {"env create <name> [--from <env>] | rename <environment> <new-name> | delete <environment>", "create an environment (copying another's services), rename or delete one", envFlags},
		"activity":     {"activity [--all] [--limit N] [--page N] [--cursor c]", "what happened in the environment, or the project with --all", activityFlags},
		"calls":        {"calls [--filter errors|slow] [--key tok_...] [--search text] [--limit N] [--page N] [--cursor c]", "calls made with the project's developer keys", callsFlags},
		"groups":       {"groups", "the resource groups services, volumes and buckets are sorted into on the dashboard", noFlags(cmdGroups)},
		"group":        {strings.TrimPrefix(groupUsage, "usage: dcloud "), "manage a resource group, or put something in one", groupFlags},
		"regions":      {"regions [service]", "the regions a service runs in", noFlags(cmdRegions)},
		"region":       {strings.TrimPrefix(regionUsage, "usage: dcloud "), "run a service in one more region, or in one less", regionFlags},
		"deployments":  {"deployments [service] [--limit N] [--page N] [--cursor c]", "a service's deployments, newest first", deploymentsFlags},
		"cancel":       {"cancel <service> [dep_...]", "stop a deployment that is under way (default: the newest)", noFlags(cmdCancel)},
		"webhooks":     {"webhooks", "the project's webhooks", noFlags(cmdWebhooks)},
		"webhook":      {strings.TrimPrefix(webhookUsage, "usage: dcloud "), "manage a webhook, its deliveries and the signing secret", webhookFlags},
		"open":         {"open [service]", "open the dashboard page", noFlags(cmdOpen)},
		"deploy":       {"deploy [service] [-f dcloud.yaml] [--wait] [--no-apply]", "apply dcloud.yaml when it changed (shows it, then asks), and build and deploy the latest commit", deployFlags("deploy")},
		"redeploy":     {"redeploy <service>", "deploy the live build again (new variables)", deployFlags("redeploy")},
		"rollback":     {"rollback <service> [dep_...]", "go back to an earlier deployment (default: the one before)", deployFlags("rollback")},
		"restart":      {"restart <service>", "restart its replicas, no build", lifecycleFlags("restart")},
		"stop":         {"stop <service>", "stop it until started", lifecycleFlags("stop")},
		"start":        {"start <service>", "start a stopped service", lifecycleFlags("start")},
		"settings":     {"settings <service> [--repo owner/name] [--branch b] [--root-dir dir] [--watch-paths a,b] [--builder dockerfile|railpack] [--dockerfile path] [--build-command c] [--start-command c] [--health-path /healthz] [--restart always|on-failure|never] [--max-restarts N] [--redeploy]", "show or change where it comes from, which pushes deploy it, and how it is built and started", settingsFlags},
		"scale":        {"scale <service> [--cpu 1000m] [--memory 1Gi] [--disk 2Gi] [--replicas N] [--autoscale on|off] [--scale-up-at 85] [--scale-down-at 50] [--min-memory 256Mi] [--cpu-type auto|dedicated] [--gpu none|a16|l4|a100] [--mode always-on|on-demand] [--min 0] [--max 10] [--concurrency 80] [--sleep-after 60s] [--request-timeout 300s]", "show or change its size, CPU type, GPU, replicas, memory autoscaling and scaling (always on or on demand)", scaleFlags},
		"gpus":         {"gpus [region...]", "the GPUs each region offers (one whole GPU per replica) and their prices", noFlags(cmdGPUs)},
		"logs":         {"logs [service] [-n 100] [--no-follow] [--build [dep_...]] [--page[=N]] [--limit N] [--cursor c] [--search text]", "read and follow logs", logsFlags},
		"ssh":          {"ssh <service> [--replica N]", "a shell in a running replica", sshFlags},
		"metrics":      {"metrics [service] [--range 1h]", "CPU, memory, traffic and latency over a range", metricsFlags},
		"vars":         {"vars [list|set K=V...|unset K...|import .env|pull [file]] [--service s]", "variables (the environment's, or a service's); put a value with {{ svc.$URL.name }} in single quotes so the shell keeps $URL", varsFlags},
		"volumes":      {"volumes", "the environment's volumes", noFlags(cmdVolumes)},
		"volume":       {strings.TrimPrefix(volumeUsage, "usage: dcloud "), "manage a volume: its size, services and backups", volumeFlags},
		"buckets":      {"buckets", "the environment's object storage buckets (S3-compatible)", noFlags(cmdBuckets)},
		"bucket":       {"bucket create <name> --region india|us [--public] | show | public on|off | quota 50Gi|none | delete | files|file|upload|download|mkdir|rm | keys | key create|revoke | link|edit-link|unlink <service> | usage | activity", "manage a bucket: its files, keys and links to services", bucketFlags},
		"ips":          {"ips", "the project's static IPs (₹0.000125 a second each while reserved)", noFlags(cmdIPs)},
		"ip":           {"ip reserve <name> --region india|us [--service s] | show | attach <service> | detach | rename <new> | release", "manage a static IP: a fixed public address a service is reached on and leaves from", ipFlags},
		"vpcs":         {"vpcs", "the project's VPCs: each environment's default one and custom ones", noFlags(cmdVPCs)},
		"vpc":          {"vpc create <name> --cidr 10.100.0.0/16 | show | services | delete | subnet add|delete | firewall [set -f rules.json]", "manage a VPC, its subnets and firewall", vpcFlags},
		"nats":         {"nats", "the project's NAT gateways", noFlags(cmdNATs)},
		"nat":          {"nat create <name> --vpc <vpc> --region india|us [--ip <static ip>] | use <name> <static ip>|shared | delete", "manage a NAT gateway: a custom VPC's outbound address in a region", natFlags},
		"network":      {"network [service] [--subnet <vpc>/<subnet>|default] [--ip <static ip>|none]", "show or change a service's VPC, subnet and static IP", networkFlags},
		"domains":      {"domains [service]", "endpoints and custom domains, with the reference name variables use ({{ svc.$URL.name }})", noFlags(cmdDomains)},
		"domain":       {"domain add <service> <domain> [--label name] | rename <service> <name> <new-name> | remove <domain> [--force] | verify <domain>", "manage a custom domain, or rename an endpoint's reference", domainFlags},
		"endpoint":     {"endpoint add <service> <public_http|public_tcp|public_udp|private> [--port N] [--transport tcp|udp] [--proxy-protocol on] [--region r] | set <service> <name> [--port N] [--proxy-protocol on|off] [--region r|all] | regenerate <service> <name> | remove <service> <name> [--force]", "add or change a generated address: HTTPS, TCP, UDP or private", endpointFlags},
		"plan":         {"plan [-f dcloud.yaml] [--prune]", "what applying dcloud.yaml would change", configFlags("plan")},
		"apply":        {"apply [-f dcloud.yaml] [--prune] [--no-deploy]", "apply dcloud.yaml (shows the plan, then asks); --prune also deletes what it leaves out", configFlags("apply")},
		"config":       {"config export | validate [-f dcloud.yaml]", "write the environment as dcloud.yaml, or check a file", configFlags("config")},
		"init":         {"init [--project <project>] [--env name] [--name web] [--port 3000] [--branch main] [--upload]", "write a first dcloud.yaml from this folder (its project, environment, GitHub repository and branch), or add the project to one", initFlags},
		"github":       {"github | github connect [owner/repo] [--no-browser]", "the GitHub repositories Dispra can deploy, or connect one through the browser", githubFlags},
		"templates":    {"templates [search words] [--tag t] [--limit N] [--page N] [--cursor c]", "search the template Marketplace", templatesFlags},
		"template":     {"template <slug> [--docs [path]]", "a Marketplace template: what it creates, the variables to set, its docs", templateFlags},
		"import":       {"import <slug> [--set <service>.NAME=value]... [--wait]", "import a template into the environment (shows the preview, asks for the values it needs, then asks)", importFlags},
		"imports":      {"imports", "the environment's past template imports", noFlags(cmdImports)},
		"agents":       {"agents [--print] [--claude]", "write the instructions AI agents read (AGENTS.md, CLAUDE.md)", agentsFlags},
		"api":          {"api METHOD /v1/cloud/... [--data JSON]", "call any developer API route with this sign-in", apiFlags},
	}
}

func noFlags(fn func(Env, []string) int) func(*flag.FlagSet) func(Env, []string) int {
	return func(*flag.FlagSet) func(Env, []string) int { return fn }
}

// helpGroups is the order of `dcloud help` for a person: what one works on, most used first. A command in no group is under "More".
var helpGroups = []struct {
	name     string
	commands []string
}{
	{"Start", []string{"login", "init", "deploy", "status", "open"}},
	{"Projects and environments", []string{"projects", "project", "environments", "env", "groups", "group", "activity", "credits"}},
	{"Services", []string{"services", "deployments", "redeploy", "rollback", "cancel", "restart", "stop", "start", "settings", "scale", "regions", "region", "gpus", "delete", "service"}},
	{"See what runs", []string{"logs", "metrics", "ssh"}},
	{"dcloud.yaml and variables", []string{"plan", "apply", "config", "vars"}},
	{"Addresses and network", []string{"domains", "domain", "endpoint", "network", "ips", "ip", "vpcs", "vpc", "nats", "nat"}},
	{"Storage", []string{"volumes", "volume", "buckets", "bucket"}},
	{"Webhooks and keys", []string{"webhooks", "webhook", "calls"}},
	{"GitHub and templates", []string{"github", "templates", "template", "import", "imports"}},
	{"Partner program", []string{"partner"}},
	{"dcloud itself", []string{"whoami", "logout", "upgrade", "version", "agents", "api"}},
}

// help is `dcloud help` on a terminal: the commands in groups, each on a line.
func help(w io.Writer, l out.Look) {
	fmt.Fprintf(w, "%s, the Dispra Cloud CLI\n\n  %s\n", l.Bold("dcloud"), l.Cyan("dcloud <command> [args]"))
	line := func(n string) {
		text := []rune(commands[n].help)
		if room := l.Width - 17; l.Width > 0 && room > 20 && len(text) > room {
			text = append(text[:room-1], '…')
		}
		fmt.Fprintf(w, "  %s %s\n", l.Cyan(fmt.Sprintf("%-13s", n)), string(text))
	}
	grouped := map[string]bool{}
	for _, g := range helpGroups {
		fmt.Fprintf(w, "\n%s\n", l.Bold(g.name))
		for _, n := range g.commands {
			grouped[n] = true
			line(n)
		}
	}
	rest := []string{}
	for n := range commands {
		if !grouped[n] {
			rest = append(rest, n)
		}
	}
	if sort.Strings(rest); len(rest) > 0 {
		fmt.Fprintf(w, "\n%s\n", l.Bold("More"))
		for _, n := range rest {
			line(n)
		}
	}
	fmt.Fprintf(w, "\n%s\n", l.Bold("With every command"))
	for _, f := range [][2]string{{"--project", "the project (prj_...) instead of dcloud.yaml's"}, {"--env", "the environment instead of dcloud.yaml's"}, {"--yes", "answer the questions with yes"}, {"--json", "JSON for scripts and AI agents"}} {
		fmt.Fprintf(w, "  %s %s\n", l.Cyan(fmt.Sprintf("%-13s", f[0])), f[1])
	}
	fmt.Fprintln(w, "\n"+l.Text("One command: `dcloud <command> -h`. In CI, set DCLOUD_TOKEN to a developer key instead of signing in."))
}

// commandHelp is `dcloud <command> -h` on a terminal: what it does, its forms, and its own flags.
func commandHelp(p out.Printer, cmd command, fs *flag.FlagSet) {
	l := p.ErrLook
	p.Note("%s\n", strings.ToUpper(cmd.help[:1])+cmd.help[1:])
	p.Usage("dcloud " + cmd.usage)
	common := map[string]bool{"json": true, "yes": true, "project": true, "env": true}
	head := false
	fs.VisitAll(func(f *flag.Flag) {
		if common[f.Name] {
			return
		}
		if !head {
			head = true
			fmt.Fprintf(p.Err, "\n%s\n", l.Bold("Flags"))
		}
		name := "--" + f.Name
		if f.Name == "f" || f.Name == "n" {
			name = "-" + f.Name
		}
		fmt.Fprintf(p.Err, "  %s  %s\n", l.Cyan(fmt.Sprintf("%-17s", name)), f.Usage)
	})
	fmt.Fprintln(p.Err, "\n"+l.Dim("Also: --project, --env, --yes, --json"))
}

// usage is `dcloud help` in a pipe: a plain list, which the docs' CLI reference is made from.
func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: dcloud [--json] [--yes] [--project prj_...] [--env name] <command> [args]")
	fmt.Fprintln(w, "\ncommands:")
	names := make([]string, 0, len(commands))
	for n := range commands {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(w, "  %-13s %s\n", n, commands[n].help)
	}
	fmt.Fprintln(w, "\nSign in with `dcloud login`, or set DCLOUD_TOKEN to a developer key (CI). dcloud.yaml says which project and\nenvironment a folder works in: `dcloud init` writes it.")
}

// printVersion: "dcloud 0.1.0" for a person, {"version":"0.1.0"} with --json.
func printVersion(p out.Printer) int {
	if p.JSON {
		p.Result(map[string]string{"version": version})
		return 0
	}
	fmt.Fprintf(p.Out, "dcloud %s\n", version)
	return 0
}

func run(args []string, stdout, stderr io.Writer) int {
	return runWith(args, stdout, stderr, os.Stdin, os.Getenv, stdinIsTTY())
}

func runWith(args []string, stdout, stderr io.Writer, stdin io.Reader, getenv func(string) string, tty bool) int {
	var c Common
	printer := func(json bool) out.Printer {
		return out.Printer{JSON: json, Out: stdout, Err: stderr, OutLook: out.LookOf(stdout, getenv), ErrLook: out.LookOf(stderr, getenv)}
	}
	showHelp := func() {
		if p := printer(false); p.ErrLook.Fancy {
			help(stderr, p.ErrLook)
			return
		}
		usage(stderr)
	}
	pre := flag.NewFlagSet("dcloud", flag.ContinueOnError)
	pre.SetOutput(io.Discard) // parseFail says what is wrong
	commonFlags(pre, &c)
	showVersion := pre.Bool("version", false, "print the version")
	if err := pre.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			showHelp()
			return 0
		}
		return parseFail(err, "help", args, printer)
	}
	if *showVersion {
		return printVersion(printer(c.JSON))
	}
	if pre.NArg() == 0 || pre.Arg(0) == "help" {
		if _, ok := commands[pre.Arg(1)]; ok { // dcloud help deploy
			return runWith([]string{pre.Arg(1), "-h"}, stdout, stderr, stdin, getenv, tty)
		}
		showHelp()
		if pre.NArg() == 0 {
			return 1
		}
		return 0
	}
	name, rest := pre.Arg(0), pre.Args()[1:]
	cmd, ok := commands[name]
	if !ok {
		p := printer(c.JSON)
		msg := "unknown command: " + name + " (`dcloud help` lists them)"
		if name == "link" || name == "unlink" {
			msg = "dcloud " + name + " is gone: dcloud.yaml says which project and environment a folder works in (project: and environment:). `dcloud init` writes them."
		}
		return p.Refuse(out.Refusal{Status: "refused", Code: "unknown_command", Message: msg})
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	commonFlags(fs, &c)
	runFn := cmd.flags(fs)
	positional, err := parseInterspersed(fs, rest)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if p := printer(false); p.ErrLook.Fancy {
				commandHelp(p, cmd, fs)
				return 0
			}
			fs.SetOutput(stderr)
			fmt.Fprintf(stderr, "usage: dcloud %s\n", cmd.usage)
			fs.PrintDefaults()
			return 0
		}
		return parseFail(err, name+" -h", append(append([]string{}, args...), rest...), printer)
	}
	env := Env{Common: c, Stdin: stdin, Getenv: getenv}
	if stdin == io.Reader(os.Stdin) && tty && isTTY(os.Stderr) && runtime.GOOS != "windows" && getenv("TERM") != "dumb" {
		env.Term = os.Stdin
	}
	env.P = printer(env.JSON)
	env.AgentMode, env.AgentName = agent.Detect(getenv, tty)
	env.RunHeader = newRunHeader(name)
	if getenv("DCLOUD_DEBUG") != "" {
		env.Debug = stderr
		fmt.Fprintf(stderr, "dcloud: %s %s, run %s trace_id=%s\n", version, name, env.RunHeader.Get("X-Flow"), env.RunHeader.Get("X-Trace-Id"))
	}
	env.Client = func() (api.Client, error) {
		base := firstNonEmpty(getenv("DCLOUD_API_URL"), getenv("DISPRA_API_URL"), defaultAPI)
		cl, err := api.New(base)
		return env.withRun(cl), err
	}
	remind := upgradeReminder(env, name, stderr)
	code := runFn(env, positional)
	remind()
	return code
}

// parseInterspersed lets flags come after positional arguments (dcloud logs api -n 50), as people type them.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// parseFail is a flag error: exit 1 (a JSON "usage" refusal with --json), with the help that says what the command takes.
func parseFail(err error, help string, args []string, printer func(bool) out.Printer) int {
	json := false
	for _, a := range args {
		if a == "--json" || a == "-json" {
			json = true
		}
	}
	msg := err.Error()
	if !json {
		msg += "\n> What it takes: dcloud " + help
	}
	return printer(json).Refuse(out.Refusal{Status: "refused", Code: "usage", Message: msg})
}
