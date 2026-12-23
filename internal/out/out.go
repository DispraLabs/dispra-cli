// Package out is the CLI output contract: with JSON on, one JSON object per
// line on stdout, and nothing a person would read. Without it, words and symbols for a person (style.go): what was asked for (a list, an
// object) on stdout, everything said about it on stderr.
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
	// ShowCode prints the code after the message for a person too: the API's refusals, whose codes the docs list.
	ShowCode bool `json:"-"`
}

// Printer writes to Out/Err; nil means os.Stdout/os.Stderr.
type Printer struct {
	JSON             bool
	Out, Err         io.Writer
	OutLook, ErrLook Look // what Out and Err can show; zero: plain text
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

// Result prints v on stdout, for a script: one JSON line, or indented without --json. Only `dcloud api` shows a person JSON (it is the API);
// every other command has words of its own.
func (p Printer) Result(v any) {
	enc := json.NewEncoder(p.out())
	if !p.JSON {
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
	}
	_ = enc.Encode(v)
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
		p.refusal(r)
	}
	if r.Status == "action_required" || r.Status == "login_required" {
		return 2
	}
	return 1
}

// refusal is a refusal for a person: red is an error, yellow is theirs to act on, and a "no" they gave themselves is neither.
func (p Printer) refusal(r Refusal) {
	l := p.ErrLook
	if strings.HasPrefix(r.Message, "usage: ") {
		p.Usage(r.Message)
		return
	}
	mark := ""
	switch {
	case !l.Fancy || r.Code == "CANCELLED" || r.Code == "INTERRUPTED":
	case r.Status == "refused":
		mark = l.Red("✗") + " "
	default:
		mark = l.Yellow("!") + " "
	}
	code := ""
	if r.ShowCode && r.Code != "" {
		code = " " + l.Dim("("+Clean(r.Code)+")")
	}
	fmt.Fprintln(p.err(), mark+l.Text(r.Message)+code)
	if strings.Contains(r.Action, " ") { // a sentence; a single word (login, confirm, open_link) is for programs
		fmt.Fprintln(p.err(), "  "+l.prose(r.Action))
	}
	if r.ActionURL != "" {
		fmt.Fprintln(p.err(), "  "+l.Cyan(Clean(r.ActionURL)))
	}
}

// Info prints human text to stderr as it is.
func (p Printer) Info(format string, args ...any) {
	fmt.Fprintf(p.err(), format+"\n", args...)
}
