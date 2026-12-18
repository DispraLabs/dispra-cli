// Package out is the CLI output contract: with JSON on, one JSON object per
// line on stdout; human text always on stderr.
package out

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

type Refusal struct {
	Status    string `json:"status"` // refused | action_required | login_required
	Code      string `json:"code"`   // printed in UPPER_SNAKE, like the API's business codes
	Message   string `json:"message"`
	Action    string `json:"action"`
	ActionURL string `json:"action_url"`
	// Extra fields merged into the JSON object (e.g. user_code, expires_in); the five core keys cannot be overwritten.
	Extra map[string]any `json:"-"`
}

// Printer writes to Out/Err; nil means os.Stdout/os.Stderr.
type Printer struct {
	JSON     bool
	Out, Err io.Writer
}

func (p Printer) out() io.Writer {
	if p.Out != nil {
		return p.Out
	}
	return os.Stdout
}

func (p Printer) err() io.Writer {
	if p.Err != nil {
		return p.Err
	}
	return os.Stderr
}

// Result prints v: one JSON line on stdout with JSON on, else indented to stderr.
func (p Printer) Result(v any) {
	if p.JSON {
		_ = json.NewEncoder(p.out()).Encode(v)
		return
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Fprintf(p.err(), "%s\n", b)
}

// Refuse writes the refusal and returns the exit code: 2 when the person must
// act (action_required, login_required), 1 otherwise.
func (p Printer) Refuse(r Refusal) int {
	r.Code = strings.ToUpper(r.Code)
	if p.JSON {
		b, _ := json.Marshal(r)
		m := map[string]any{}
		_ = json.Unmarshal(b, &m)
		for k, v := range r.Extra {
			if _, reserved := m[k]; !reserved {
				m[k] = v
			}
		}
		_ = json.NewEncoder(p.out()).Encode(m)
	} else {
		fmt.Fprintln(p.err(), r.Message)
		if r.Action != "" {
			fmt.Fprintln(p.err(), r.Action)
		}
		if r.ActionURL != "" {
			fmt.Fprintln(p.err(), r.ActionURL)
		}
	}
	if r.Status == "action_required" || r.Status == "login_required" {
		return 2
	}
	return 1
}

// Info prints human text to stderr.
func (p Printer) Info(format string, args ...any) {
	fmt.Fprintf(p.err(), format+"\n", args...)
}
