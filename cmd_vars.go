package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
)

var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// varsFlags: the environment's project variables, or a service's (--service). Values are never printed: pull writes them to a file.
func varsFlags(fs *flag.FlagSet) func(Env, []string) int {
	svcName := fs.String("service", "", "a service's variables instead of the environment's")
	return func(env Env, args []string) int {
		sub := firstNonEmpty(arg(args, 0), "list")
		rest := []string{}
		if len(args) > 1 {
			rest = args[1:]
		}
		usage := "usage: dcloud vars [list | set K=V... | unset K... | import .env | pull [file]] [--service s]"
		switch {
		case sub == "list" && len(rest) == 0, sub == "pull" && len(rest) <= 1, sub == "import" && len(rest) == 1:
		case (sub == "set" || sub == "unset") && len(rest) > 0:
		default:
			return env.P.Refuse(refusal("usage", usage))
		}
		return withTarget(env, func(a *App) error {
			v := varsTarget{base: "/environments/" + esc(a.env) + "/variables", reveal: "/environments/" + esc(a.env) + "/shared-variables/reveal", owner: a.envNm}
			if *svcName != "" {
				s, err := a.service(*svcName)
				if err != nil {
					return err
				}
				v = varsTarget{svc: s.Svc, base: "/services/" + esc(s.Svc) + "/variables", reveal: "/services/" + esc(s.Svc) + "/variables/reveal", owner: s.Name}
			}
			switch sub {
			case "set":
				return a.varsSet(v, rest)
			case "unset":
				return a.varsUnset(v, rest)
			case "import":
				return a.varsImport(v, rest[0])
			case "pull":
				return a.varsPull(v, firstNonEmpty(arg(rest, 0), ".env"))
			}
			return a.varsList(v)
		})
	}
}

type varsTarget struct {
	svc, base, reveal, owner string
}

func (a *App) varsList(v varsTarget) error {
	var out struct {
		Variables []map[string]any `json:"variables"`
	}
	if err := a.get(v.base, &out); err != nil {
		return err
	}
	for _, x := range out.Variables {
		delete(x, "value") // never a value on screen, whatever the API sends
	}
	if out.Variables == nil {
		out.Variables = []map[string]any{}
	}
	if a.JSON {
		a.P.Result(map[string]any{"owner": v.owner, "variables": out.Variables})
		return nil
	}
	if len(out.Variables) == 0 {
		a.say("%s has no variables.\n> Set one: dcloud vars set NAME=value", v.owner)
		return nil
	}
	rows := [][]string{}
	for _, x := range out.Variables {
		kind := str(x["kind"])
		if r := str(x["ref_name"]); r != "" {
			kind = "-> " + r
		}
		rows = append(rows, []string{str(x["name"]), dash(kind), dash(str(x["scope"])), dash(when(str(x["updated_at"])))})
	}
	a.table([]string{"NAME", "KIND", "SCOPE", "UPDATED"}, rows)
	return nil
}

func (a *App) varsSet(v varsTarget, pairs []string) error {
	kv := map[string]string{}
	names := []string{}
	for _, p := range pairs {
		k, val, ok := strings.Cut(p, "=")
		if !ok || !varName.MatchString(k) {
			return a.refuse("invalid_arguments", fmt.Sprintf("%q is not NAME=value (a name has letters, digits and underscores, not starting with a digit).", firstNonEmpty(k, p)))
		}
		if _, dup := kv[k]; !dup {
			names = append(names, k)
		}
		kv[k] = val
	}
	for _, k := range names {
		val := kv[k]
		if err := a.do("PUT", v.base+"/"+esc(k), map[string]any{"value": val}, nil); err != nil {
			return err
		}
	}
	if a.JSON {
		a.P.Result(map[string]any{"status": "ok", "owner": v.owner, "set": names})
	} else {
		a.done("Set %s on %s. Running services see new values after a redeploy.", strings.Join(names, ", "), v.owner)
	}
	return nil
}

func (a *App) varsUnset(v varsTarget, names []string) error {
	for _, k := range names {
		if !varName.MatchString(k) {
			return a.refuse("invalid_arguments", fmt.Sprintf("%q is not a variable name.", k))
		}
	}
	if err := a.confirm(fmt.Sprintf("Delete %s from %s?", strings.Join(names, ", "), v.owner)); err != nil {
		return err
	}
	for _, k := range names {
		if err := a.do("DELETE", v.base+"/"+esc(k), nil, nil); err != nil {
			return err
		}
	}
	if a.JSON {
		a.P.Result(map[string]any{"status": "ok", "owner": v.owner, "deleted": names})
	} else {
		a.done("Deleted %s from %s.", strings.Join(names, ", "), v.owner)
	}
	return nil
}

// varsImport sets every variable of a .env file in one batch (all or nothing).
func (a *App) varsImport(v varsTarget, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return a.refuse("file_unreadable", err.Error())
	}
	defer f.Close()
	kv, err := parseDotenv(f)
	if err != nil {
		return a.refuse("invalid_file", path+": "+err.Error())
	}
	if len(kv) == 0 {
		return a.refuse("invalid_file", path+" has no variables.")
	}
	if len(kv) > 500 {
		return a.refuse("invalid_file", path+" has more than 500 variables: split it.")
	}
	names := make([]string, 0, len(kv))
	for k := range kv {
		names = append(names, k)
	}
	sort.Strings(names)
	changes := make([]map[string]any, 0, len(names))
	for _, k := range names {
		c := map[string]any{"name": k, "value": kv[k]}
		if v.svc != "" {
			c["svc"] = v.svc
		}
		changes = append(changes, c)
	}
	if err := a.do("POST", "/environments/"+esc(a.env)+"/variables/batch", map[string]any{"changes": changes}, nil); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(map[string]any{"status": "ok", "owner": v.owner, "set": names})
	} else {
		a.done("Imported %d variables into %s: %s.", len(names), v.owner, strings.Join(names, ", "))
	}
	return nil
}

// varsPull reveals every value into a .env file (mode 0600); an existing file is replaced only with --yes.
func (a *App) varsPull(v varsTarget, path string) error {
	if _, err := os.Stat(path); err == nil && !a.Yes {
		return a.refuse("file_exists", path+" exists: run again with --yes to replace it, or name another file.")
	}
	var out struct {
		Variables []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"variables"`
	}
	if err := a.do("POST", v.reveal, nil, &out); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s variables, pulled by dcloud. Keep this file out of git.\n", v.owner)
	for _, x := range out.Variables {
		fmt.Fprintf(&b, "%s=%s\n", x.Name, quoteDotenv(x.Value))
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return a.refuse("write_failed", err.Error())
	}
	_ = f.Chmod(0o600) // a file that was there keeps no wider mode
	if _, err := f.WriteString(b.String()); err != nil {
		f.Close()
		return a.refuse("write_failed", err.Error())
	}
	if err := f.Close(); err != nil {
		return a.refuse("write_failed", err.Error())
	}
	if a.JSON {
		a.P.Result(map[string]any{"status": "ok", "owner": v.owner, "file": path, "count": len(out.Variables)})
	} else {
		a.done("Wrote %d variables of %s to %s.", len(out.Variables), v.owner, path)
	}
	return nil
}

// parseDotenv reads NAME=value lines: # comments and blank lines are skipped, "export " is allowed, values may be 'single quoted'
// (literal) or "double quoted" (\n \r \t \" \\ escapes); an unquoted value ends at " #".
func parseDotenv(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 2<<20)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || !varName.MatchString(k) {
			return nil, fmt.Errorf("line %d is not NAME=value", n)
		}
		v = strings.TrimSpace(v)
		switch {
		case len(v) >= 2 && v[0] == '\'' && strings.LastIndexByte(v, '\'') > 0:
			v = v[1:strings.LastIndexByte(v, '\'')]
		case len(v) >= 1 && v[0] == '"':
			s, err := unquoteDouble(v)
			if err != nil {
				return nil, fmt.Errorf("line %d: %v", n, err)
			}
			v = s
		default:
			if i := strings.Index(v, " #"); i >= 0 {
				v = strings.TrimSpace(v[:i])
			}
		}
		out[k] = v
	}
	return out, sc.Err()
}

func unquoteDouble(v string) (string, error) {
	var b strings.Builder
	for i := 1; i < len(v); i++ {
		c := v[i]
		switch {
		case c == '"':
			return b.String(), nil
		case c == '\\' && i+1 < len(v):
			i++
			switch v[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			default:
				b.WriteByte(v[i])
			}
		default:
			b.WriteByte(c)
		}
	}
	return "", errors.New("a double quote is not closed")
}

var plainValue = regexp.MustCompile(`^[A-Za-z0-9_./:@+,=-]*$`)

// quoteDotenv writes a value parseDotenv reads back as it was.
func quoteDotenv(v string) string {
	if plainValue.MatchString(v) {
		return v
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)
	return `"` + r.Replace(v) + `"`
}

func str(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
