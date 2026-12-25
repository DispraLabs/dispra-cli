// Package dconfig reads dcloud.yaml: the environment of a project as a file. The server plans and applies it
// (POST /v1/cloud/environments/{env}/config/plan|apply); this package only reads the YAML, refuses unknown keys with their line, and turns
// it into the JSON the server takes. The full rules are the server's (and schema.json for editors).
package dconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const FileName = "dcloud.yaml"

// Version is the version of the file's format this dcloud reads and writes. A file without version: is version 1, for good.
const Version = 1

// LegacyFileName is the file's name before dcloud 0.2.7. A folder that has only that file is still read (Find), and the commands say to
// rename it.
const LegacyFileName = "dispra.yaml"

// The shape of the file, for strict reading (unknown keys are refused). Sizes stay as written: the server reads 1Gi, 500m, 0.5.
type file struct {
	Version     any                 `yaml:"version"` // checkVersion
	Project     string              `yaml:"project"`
	Environment string              `yaml:"environment"`
	Groups      []string            `yaml:"groups"`
	Variables   map[string]string   `yaml:"variables"`
	Services    map[string]*service `yaml:"services"`
	Volumes     map[string]*volume  `yaml:"volumes"`
	Buckets     map[string]*bucket  `yaml:"buckets"`
}

type service struct {
	Source *struct {
		Repo       string   `yaml:"repo"`
		Branch     string   `yaml:"branch"`
		RootDir    string   `yaml:"root_dir"`
		WatchPaths []string `yaml:"watch_paths"`
		Image      string   `yaml:"image"`
		Path       string   `yaml:"path"` // a folder next to dcloud.yaml that `dcloud deploy` uploads
		Template   string   `yaml:"template"`
	} `yaml:"source"`
	Group string `yaml:"group"`
	Build *struct {
		Command    string `yaml:"command"`
		Builder    string `yaml:"builder"`
		Dockerfile string `yaml:"dockerfile"`
	} `yaml:"build"`
	Start *struct {
		Command string `yaml:"command"`
		Port    int    `yaml:"port"`
	} `yaml:"start"`
	Health *struct {
		Path             string `yaml:"path"`
		Port             int    `yaml:"port"`
		StartPeriodS     int    `yaml:"start_period_s"`
		IntervalS        int    `yaml:"interval_s"`
		TimeoutS         int    `yaml:"timeout_s"`
		FailureThreshold int    `yaml:"failure_threshold"`
		RestartAfter     int    `yaml:"restart_after"`
	} `yaml:"health"`
	Restart *struct {
		Policy string `yaml:"policy"`
		Max    int    `yaml:"max"`
	} `yaml:"restart"`
	// Size is per replica. cpu_type (auto | dedicated) and gpu (none | a16 | l4 | a100, one whole GPU per replica) are the advanced keys;
	// the server checks them (a GPU service is always on and has no volume).
	Size *struct {
		CPU     any    `yaml:"cpu"`
		Memory  any    `yaml:"memory"`
		Disk    any    `yaml:"disk"`
		CPUType string `yaml:"cpu_type"`
		GPU     string `yaml:"gpu"`
	} `yaml:"size"`
	// Autoscale is memory autoscaling: scale_up_at and scale_down_at are % of a replica's memory (0 to 99), min_memory a size (256Mi). The
	// server checks the values; strict reading only refuses a misspelt key.
	Autoscale *struct {
		Enabled     *bool `yaml:"enabled"`
		ScaleUpAt   any   `yaml:"scale_up_at"`
		ScaleDownAt any   `yaml:"scale_down_at"`
		MinMemory   any   `yaml:"min_memory"`
	} `yaml:"autoscale"`
	// Scale is the scaling mode: always_on (default) or on_demand, which starts replicas on requests and stops them after sleep_after_s
	// with none (down to min, 0 = asleep). The server checks the values and refuses on_demand with a volume.
	Scale *struct {
		Mode            string `yaml:"mode"`
		Min             *int   `yaml:"min"`
		Max             *int   `yaml:"max"`
		Concurrency     *int   `yaml:"concurrency"`
		SleepAfterS     *int   `yaml:"sleep_after_s"`
		RequestTimeoutS *int   `yaml:"request_timeout_s"`
	} `yaml:"scale"`
	Replicas  int               `yaml:"replicas"`
	Regions   map[string]int    `yaml:"regions"`
	Variables map[string]string `yaml:"variables"`
	Domains   []string          `yaml:"domains"`
	// Endpoints are the generated addresses, by the label variables use ({{ svc.$URL.<label> }}). The server checks the values.
	Endpoints map[string]*struct {
		Type          string  `yaml:"type"`
		Port          int     `yaml:"port"`
		Name          string  `yaml:"name"`
		Region        *string `yaml:"region"`
		Transport     string  `yaml:"transport"`
		ProxyProtocol *bool   `yaml:"proxy_protocol"`
	} `yaml:"endpoints"`
	Volumes map[string]string `yaml:"volumes"`
	// Buckets links the environment's buckets to the service; Network names a subnet and a static IP the project has already.
	Buckets map[string]*struct {
		Permission string `yaml:"permission"`
		VarPrefix  string `yaml:"var_prefix"`
	} `yaml:"buckets"`
	Network *struct {
		Subnet   *string `yaml:"subnet"`
		StaticIP *string `yaml:"static_ip"`
	} `yaml:"network"`
}

type bucket struct {
	Region string `yaml:"region"`
	Public *bool  `yaml:"public"`
	Quota  any    `yaml:"quota"`
	CORS   []struct {
		AllowedOrigins []string `yaml:"allowed_origins"`
		AllowedMethods []string `yaml:"allowed_methods"`
		AllowedHeaders []string `yaml:"allowed_headers"`
		ExposeHeaders  []string `yaml:"expose_headers"`
		MaxAgeS        *int     `yaml:"max_age_s"`
	} `yaml:"cors"`
}

type volume struct {
	Size    any `yaml:"size"`
	Backups *struct {
		Every string `yaml:"every"`
		Keep  int    `yaml:"keep"`
		Off   bool   `yaml:"off"`
	} `yaml:"backups"`
}

// Find is the dcloud.yaml at or above dir: the nearest folder that has one, or that has only a dispra.yaml from before the rename
// (IsLegacy says so). In a folder with both, dcloud.yaml wins.
func Find(dir string) (string, error) {
	for d := dir; ; {
		for _, name := range []string{FileName, LegacyFileName} {
			p := filepath.Join(d, name)
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", fmt.Errorf("no %s here or in a folder above (write one with dcloud init, or run dcloud config export > %s)", FileName, FileName)
		}
		d = parent
	}
}

// IsLegacy: the file Find found has the name from before dcloud 0.2.7.
func IsLegacy(path string) bool { return filepath.Base(path) == LegacyFileName }

// RenameHint is what the commands say when they read a dispra.yaml.
func RenameHint(path string) string {
	return fmt.Sprintf("%s: the file is now called %s, and dcloud 2 stops reading this name. Rename it: mv %s %s",
		path, FileName, path, filepath.Join(filepath.Dir(path), FileName))
}

// Load reads the file at path: checked for unknown keys, then as JSON for the server.
func Load(path string) (json.RawMessage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

// Target is the project and environment the file at path names ("" for one it doesn't). It reads only those two keys and the version, which
// says what they mean: any other mistake in the file is for the commands that use the rest of it.
func Target(path string) (project, environment string, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	if err := checkVersion(raw); err != nil {
		return "", "", err
	}
	var t struct {
		Project     string `yaml:"project"`
		Environment string `yaml:"environment"`
	}
	if err := yaml.Unmarshal(raw, &t); err != nil {
		return "", "", fmt.Errorf("%s: %s", path, strings.TrimPrefix(err.Error(), "yaml: "))
	}
	return strings.TrimSpace(t.Project), strings.TrimSpace(t.Environment), nil
}

// AddTarget puts project: (with its name as a comment) and environment: at the top of a file that has no project:, below the comments it
// starts with and its version: (added when it has none), and leaves every other line alone. A file that already names an environment keeps it.
func AddTarget(raw []byte, project, name, environment string) ([]byte, error) {
	var have struct {
		Version     any    `yaml:"version"`
		Environment string `yaml:"environment"`
	}
	if err := yaml.Unmarshal(raw, &have); err != nil {
		return nil, err
	}
	add := TargetLines(project, name, "")
	if have.Environment == "" {
		add = TargetLines(project, name, environment)
	}
	if have.Version == nil {
		add = VersionLine + add
	}
	lines, at := strings.SplitAfter(string(raw), "\n"), 0
	for at < len(lines) {
		t := strings.TrimSpace(lines[at])
		if t != "" && !strings.HasPrefix(t, "#") && t != "---" && !strings.HasPrefix(lines[at], "version:") {
			break
		}
		at++
	}
	head := strings.Join(lines[:at], "")
	if head != "" && !strings.HasSuffix(head, "\n") {
		head += "\n"
	}
	next := []byte(head + add + strings.Join(lines[at:], ""))
	if _, err := Parse(next); err != nil { // a file written in another style ({ ... }): better told than broken
		return nil, err
	}
	return next, nil
}

// VersionLine is the first line of a new file.
var VersionLine = fmt.Sprintf("version: %d\n", Version)

// TargetLines are the two lines that say which environment a file is for; the name is only a comment, since a project can be renamed.
func TargetLines(project, name, environment string) string {
	s := "project: " + project
	if name = strings.Join(strings.Fields(name), " "); name != "" {
		s += " # " + name
	}
	s += "\n"
	if environment != "" {
		v, _ := yaml.Marshal(environment)
		s += "environment: " + string(v)
	}
	return s
}

// Parse checks YAML text and turns it into JSON.
func Parse(raw []byte) (json.RawMessage, error) {
	if err := checkVersion(raw); err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var f file
	if err := dec.Decode(&f); err != nil {
		if errors.Is(err, errEOF) || strings.Contains(err.Error(), "EOF") {
			return nil, errors.New("the file is empty")
		}
		return nil, fmt.Errorf("%s: %s", FileName, strings.TrimPrefix(err.Error(), "yaml: "))
	}
	var generic any
	if err := yaml.Unmarshal(raw, &generic); err != nil {
		return nil, err
	}
	b, err := json.Marshal(jsonable(generic))
	if err != nil {
		return nil, err
	}
	return b, nil
}

// checkVersion refuses a file of a version this dcloud doesn't read, before its new keys are told as typos. Text that isn't YAML is left to Parse.
func checkVersion(raw []byte) error {
	var f struct {
		Version any `yaml:"version"`
	}
	if yaml.Unmarshal(raw, &f) != nil || f.Version == nil {
		return nil
	}
	switch v := f.Version.(type) {
	case int:
		if v == Version {
			return nil
		}
		if v > Version {
			return fmt.Errorf("%s: this dcloud reads version %d of the file, and it is version %d. Upgrade dcloud: dcloud upgrade", FileName, Version, v)
		}
	case float64: // version: 1.0
		if v == Version {
			return nil
		}
	case string:
		if n, err := strconv.ParseFloat(v, 64); err == nil && n == Version {
			return nil
		}
	}
	return fmt.Errorf("%s: there is no version %v of the file: write version: %d", FileName, f.Version, Version)
}

var errEOF = errors.New("EOF")

// jsonable turns YAML maps (any keys) into JSON objects (string keys).
func jsonable(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			t[k] = jsonable(x)
		}
		return t
	case map[any]any:
		m := map[string]any{}
		for k, x := range t {
			m[fmt.Sprint(k)] = jsonable(x)
		}
		return m
	case []any:
		for i, x := range t {
			t[i] = jsonable(x)
		}
		return t
	}
	return v
}

// ToYAML writes a config (as the server exports it) as dcloud.yaml text, with its version, keys in the file's order.
func ToYAML(cfg map[string]any) ([]byte, error) {
	cfg = maps.Clone(cfg)
	if cfg == nil {
		cfg = map[string]any{}
	}
	cfg["version"] = Version
	var buf bytes.Buffer
	buf.WriteString("# dcloud.yaml: this environment as a file. dcloud plan shows what applying it changes; dcloud apply applies it.\n")
	buf.WriteString("# Values of variables are never exported: \"{{ secret }}\" keeps a variable as it is. Write a value to manage it here.\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(ordered(cfg, []string{"version", "project", "environment", "groups", "variables", "services", "volumes", "buckets"})); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

var serviceOrder = []string{"source", "group", "build", "start", "health", "restart", "size", "autoscale", "scale", "replicas", "regions", "variables", "endpoints", "domains", "network", "volumes", "buckets"}

// ordered builds a yaml.Node mapping with the given keys first (then the rest sorted by the encoder's order of a map).
func ordered(m map[string]any, first []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	add := func(k string, v any) {
		var val yaml.Node
		switch k {
		case "services":
			val = yaml.Node{Kind: yaml.MappingNode}
			svcs, _ := v.(map[string]any)
			for _, name := range sortedKeys(svcs) {
				s, _ := svcs[name].(map[string]any)
				val.Content = append(val.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: name}, ordered(s, serviceOrder))
			}
		default:
			_ = val.Encode(v)
			if val.Kind == yaml.MappingNode || val.Kind == yaml.SequenceNode {
				if len(val.Content) <= 8 && flowable(v) {
					val.Style = yaml.FlowStyle
				}
			}
		}
		n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k}, &val)
	}
	seen := map[string]bool{}
	for _, k := range first {
		if v, ok := m[k]; ok && v != nil {
			add(k, v)
			seen[k] = true
		}
	}
	for _, k := range sortedKeys(m) {
		if !seen[k] && m[k] != nil {
			add(k, m[k])
		}
	}
	return n
}

// flowable: a small map or list of scalars reads best on one line ({ repo: acme/api, branch: main }).
func flowable(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for _, x := range t {
			switch x.(type) {
			case map[string]any, []any:
				return false
			}
		}
		return true
	case []any:
		for _, x := range t {
			switch x.(type) {
			case map[string]any, []any:
				return false
			}
		}
		return true
	}
	return false
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
