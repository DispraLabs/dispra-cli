package out

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"
)

// How dcloud looks to a person. A terminal gets symbols and colours; a pipe or a file gets the same words without them, so that what is
// copied, grepped or handed to an AI assistant is plain text. No boxes: a box is what makes terminal output hard to copy.

// Look is what a stream can show.
type Look struct {
	Fancy bool // a terminal: symbols, a spinner, tables that fold when they are too wide
	Color bool
	Width int // columns, 0 when unknown
}

// LookOf reads what w can show. NO_COLOR turns the colours off and keeps the rest (https://no-color.org).
func LookOf(w io.Writer, getenv func(string) string) Look {
	f, ok := w.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) || getenv("TERM") == "dumb" {
		return Look{}
	}
	if runtime.GOOS == "windows" && getenv("WT_SESSION") == "" && getenv("TERM") == "" { // the old console prints escapes as text
		return Look{}
	}
	width, _, err := term.GetSize(int(f.Fd()))
	if err != nil || width < 0 {
		width = 0
	}
	return Look{Fancy: true, Color: getenv("NO_COLOR") == "", Width: width}
}

func (l Look) paint(code, s string) string {
	if !l.Color || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (l Look) Bold(s string) string   { return l.paint("1", s) }
func (l Look) Dim(s string) string    { return l.paint("2", s) }
func (l Look) Red(s string) string    { return l.paint("31", s) }
func (l Look) Green(s string) string  { return l.paint("32", s) }
func (l Look) Yellow(s string) string { return l.paint("33", s) }
func (l Look) Cyan(s string) string   { return l.paint("36", s) }

// Clean drops control characters from one line: a name or a server's words must not drive the terminal.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

var ticked = regexp.MustCompile("`([^`]+)`")

// prose is one line of text: `commands` in backticks are coloured where there are colours, and keep their backticks where there are none.
func (l Look) prose(s string) string {
	s = Clean(s)
	if !l.Color {
		return s
	}
	return ticked.ReplaceAllStringFunc(s, func(m string) string { return l.Cyan(m[1 : len(m)-1]) })
}

// Text renders a message: its first line as prose, and each line starting with "> " as a next step ("> Attach it: dcloud volume attach ..."),
// the command on its own so that it is easy to see and copy.
func (l Look) Text(s string) string {
	lines := strings.Split(s, "\n")
	for i, x := range lines {
		step, ok := strings.CutPrefix(x, "> ")
		if !ok {
			lines[i] = l.prose(x)
			continue
		}
		label, cmd, has := strings.Cut(Clean(step), ": ")
		if !has {
			lines[i] = "  " + l.Cyan(label)
			continue
		}
		lines[i] = "  " + l.Dim(label+":") + " " + l.Cyan(cmd)
	}
	return strings.Join(lines, "\n")
}

// State colours a state's word, with a dot in front on a terminal: green is well, yellow is on its way, red needs a look.
func (l Look) State(s string) string {
	s = strings.ReplaceAll(Clean(s), "_", " ")
	if !l.Fancy || s == "" || s == "-" {
		return s
	}
	word, _, _ := strings.Cut(strings.ToLower(s), " (")
	switch word {
	case "live", "active", "running", "ready", "ok", "healthy", "verified", "connected", "attached", "available", "yes", "issued":
		return l.Green("● " + s)
	case "failed", "error", "unhealthy", "crashed", "crashing", "missing", "revoked", "rejected", "no":
		return l.Red("● " + s)
	case "superseded", "stopped", "cancelled", "sleeping", "asleep", "rolled back", "soft deleted", "deleted", "removed":
		return l.Dim("○ " + s)
	}
	return l.Yellow("● " + s)
}

// Bar is a small gauge of pct on a terminal, and nothing elsewhere (the number beside it says it).
func (l Look) Bar(pct float64) string {
	if !l.Fancy {
		return ""
	}
	const n = 12
	full := min(max(int(pct/100*n+0.5), 0), n)
	fill, paint := strings.Repeat("█", full), l.Green
	if pct >= 90 {
		paint = l.Red
	} else if pct >= 75 {
		paint = l.Yellow
	}
	return paint(fill) + l.Dim(strings.Repeat("░", n-full)) + "  "
}

var escapes = regexp.MustCompile("\x1b\\[[0-9;]*m")

func width(s string) int { return utf8.RuneCountInString(escapes.ReplaceAllString(s, "")) }

func pad(s string, n int) string { return s + strings.Repeat(" ", max(0, n-width(s))) }

// Field is one line of a card.
type Field struct {
	Name, Value string
	Gauge       string // Look.Bar, drawn before the value
}

// value colours a field's or a cell's value by what it is.
func (l Look) value(name, v string) string {
	switch strings.ToLower(name) {
	case "state", "status", "check", "in stock":
		return l.State(v)
	}
	v = Clean(v)
	if strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "http://") {
		return l.Cyan(v)
	}
	return v
}

// Card is one object: its title, then a line per field. Fields without a value are left out.
func (l Look) Card(title string, fields []Field) string {
	n := 0
	for _, f := range fields {
		if f.Value != "" {
			n = max(n, width(f.Name))
		}
	}
	var b strings.Builder
	indent := ""
	if title != "" {
		b.WriteString(l.Bold(Clean(title)) + "\n")
		indent = "  "
	}
	for _, f := range fields {
		if f.Value != "" {
			b.WriteString(indent + l.Dim(pad(f.Name, n)) + "  " + f.Gauge + l.value(f.Name, f.Value) + "\n")
		}
	}
	return b.String()
}

// Table is a list of objects, a row each. On a terminal too narrow for the rows it is a card for each instead: a wrapped table can be
// neither read nor copied.
func (l Look) Table(header []string, rows [][]string) string {
	w := make([]int, len(header))
	cells := make([][]string, len(rows))
	for i, h := range header {
		w[i] = width(h)
	}
	for r, row := range rows {
		cells[r] = make([]string, len(row))
		for i, c := range row {
			c = l.value(header[i], c)
			if i == 0 {
				c = l.Bold(c)
			}
			cells[r][i], w[i] = c, max(w[i], width(c))
		}
	}
	total := 2 * (len(w) - 1)
	for _, n := range w {
		total += n
	}
	var b strings.Builder
	if l.Width > 0 && total > l.Width && len(header) > 2 {
		for r, row := range rows {
			if r > 0 {
				b.WriteString("\n")
			}
			fields := []Field{}
			for i := 1; i < len(row); i++ {
				if row[i] != "-" {
					fields = append(fields, Field{Name: sentence(header[i]), Value: row[i]})
				}
			}
			b.WriteString(l.Card(row[0], fields))
		}
		return b.String()
	}
	line := func(cs []string, paint func(string) string) {
		for i, c := range cs {
			if i < len(cs)-1 {
				c = pad(c, w[i]+2)
			}
			b.WriteString(paint(c))
		}
		b.WriteString("\n")
	}
	line(header, l.Dim)
	for _, c := range cells {
		line(c, func(s string) string { return s })
	}
	return b.String()
}

// sentence is a table's header as a card's field: "LAST USED" is "Last used". ID, CPU and the like stay.
func sentence(h string) string {
	words := strings.Fields(h)
	for i, w := range words {
		switch w {
		case "ID", "CPU", "GPU", "VRAM", "NAT", "IP", "VPC":
		default:
			w = strings.ToLower(w)
			if i == 0 {
				w = strings.ToUpper(w[:1]) + w[1:]
			}
		}
		words[i] = w
	}
	return strings.Join(words, " ")
}

/* ---------------------------------------------------------------- the printer's human side */

// Done says a thing was done, in one line (with its next steps under it).
func (p Printer) Done(format string, args ...any) {
	mark := ""
	if p.ErrLook.Fancy {
		mark = p.ErrLook.Green("✓") + " "
	}
	fmt.Fprintln(p.err(), mark+p.ErrLook.Text(fmt.Sprintf(format, args...)))
}

// Fail says what a command waited for went wrong.
func (p Printer) Fail(format string, args ...any) {
	mark := ""
	if p.ErrLook.Fancy {
		mark = p.ErrLook.Red("✗") + " "
	}
	fmt.Fprintln(p.err(), mark+p.ErrLook.Text(fmt.Sprintf(format, args...)))
}

// Note prints a line for people.
func (p Printer) Note(format string, args ...any) {
	fmt.Fprintln(p.err(), p.ErrLook.Text(fmt.Sprintf(format, args...)))
}

// Title prints what the list under it is about.
func (p Printer) Title(s string) { fmt.Fprintln(p.err(), p.ErrLook.Bold(Clean(s))) }

// Warn prints a warning.
func (p Printer) Warn(s string) {
	fmt.Fprintln(p.err(), p.ErrLook.Yellow("warning:")+" "+p.ErrLook.prose(s))
}

// Card prints one object on stdout, set off by a blank line on a terminal.
func (p Printer) Card(title string, fields []Field) {
	p.block(p.OutLook.Card(title, fields))
}

// Table prints a list on stdout.
func (p Printer) Table(header []string, rows [][]string) {
	_, _ = io.WriteString(p.out(), p.OutLook.Table(header, rows))
}

// Lines prints lines to copy whole (a .env block), on stdout.
func (p Printer) Lines(lines ...string) { p.block(strings.Join(lines, "\n") + "\n") }

func (p Printer) block(s string) {
	if p.OutLook.Fancy {
		s = "\n" + s + "\n"
	}
	_, _ = io.WriteString(p.out(), s)
}

// Ask prints a question: what it asks in bold, what follows from a yes under it, then the prompt.
func (p Printer) Ask(question, hint string) {
	l := p.ErrLook
	ask, detail, has := strings.Cut(question, "? ")
	if !has {
		fmt.Fprintf(p.err(), "%s %s ", l.Bold(Clean(question)), l.Dim(hint))
		return
	}
	fmt.Fprintf(p.err(), "%s\n  %s\n%s %s ", l.Bold(Clean(ask)+"?"), l.prose(detail), "Go ahead?", l.Dim(hint))
}

// Usage prints how a command is called. "usage: dcloud ip reserve <name> | show <name>" is one line for each form.
func (p Printer) Usage(usage string) {
	l := p.ErrLook
	fmt.Fprintln(p.err(), l.Bold("Usage"))
	for _, f := range forms(strings.TrimPrefix(usage, "usage: ")) {
		fmt.Fprintln(p.err(), "  "+l.Cyan(f))
	}
}

// forms splits a usage line at each " | " outside brackets, and gives every form the first one's command.
func forms(usage string) []string {
	var parts []string
	depth, from := 0, 0
	for i := 0; i < len(usage); i++ {
		switch usage[i] {
		case '[', '<', '(':
			depth++
		case ']', '>', ')':
			depth--
		case '|':
			if depth == 0 && i > 0 && usage[i-1] == ' ' && i+1 < len(usage) && usage[i+1] == ' ' {
				parts, from = append(parts, strings.TrimSpace(usage[from:i])), i+1
			}
		}
	}
	parts = append(parts, strings.TrimSpace(usage[from:]))
	first := strings.Fields(parts[0])
	for i := 1; i < len(parts); i++ {
		if len(first) > 1 && !strings.HasPrefix(parts[i], "dcloud ") {
			parts[i] = first[0] + " " + first[1] + " " + parts[i]
		}
	}
	return parts
}

// PlanWriter is stdout for the lines of a plan, one Write each: "+ " is green, "- " red, "~ " yellow, and warnings stand out.
func (p Printer) PlanWriter() io.Writer { return planWriter{p.out(), p.OutLook} }

type planWriter struct {
	w io.Writer
	l Look
}

func (p planWriter) Write(b []byte) (int, error) {
	s := Clean(strings.TrimSuffix(string(b), "\n"))
	switch {
	case strings.HasPrefix(s, "+ "):
		s = p.l.Green(s)
	case strings.HasPrefix(s, "- "), strings.HasPrefix(s, "refused: "):
		s = p.l.Red(s)
	case strings.HasPrefix(s, "~ "), strings.HasPrefix(s, "warning: "):
		s = p.l.Yellow(s)
	case strings.HasPrefix(s, "= "), strings.HasPrefix(s, "    "), strings.HasPrefix(s, "Not in the file"):
		s = p.l.Dim(s)
	}
	_, err := io.WriteString(p.w, s+"\n")
	return len(b), err
}

/* ---------------------------------------------------------------- waiting */

// Spinner is one line that says what dcloud waits for, on a terminal only; nil is a spinner that shows nothing.
type Spinner struct {
	w    io.Writer
	look Look
	mu   sync.Mutex
	text string
	stop chan struct{}
	done chan struct{}
	once sync.Once
}

// Spin starts a spinner on stderr. Stop it before printing anything else.
func (p Printer) Spin(text string) *Spinner {
	if p.JSON || !p.ErrLook.Fancy {
		return nil
	}
	s := &Spinner{w: p.err(), look: p.ErrLook, text: text, stop: make(chan struct{}), done: make(chan struct{})}
	go s.run(time.Now())
	return s
}

func (s *Spinner) run(start time.Time) {
	defer close(s.done)
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	for i := 0; ; i++ {
		s.mu.Lock()
		text := []rune(Clean(s.text))
		s.mu.Unlock()
		tail := ""
		if d := time.Since(start); d >= 3*time.Second {
			tail = " " + Took(d)
		}
		if room := s.look.Width - 3 - len(tail); s.look.Width > 0 && len(text) > room { // a wrapped line can't be drawn over
			text = text[:max(room, 0)]
		}
		fmt.Fprintf(s.w, "\r\x1b[K%s %s%s", s.look.Cyan(string(frames[i%len(frames)])), string(text), s.look.Dim(tail))
		select {
		case <-s.stop:
			fmt.Fprint(s.w, "\r\x1b[K")
			return
		case <-t.C:
		}
	}
}

// Say changes what the spinner says.
func (s *Spinner) Say(text string) {
	if s != nil {
		s.mu.Lock()
		s.text = text
		s.mu.Unlock()
	}
}

// Stop removes the spinner's line; more than once is fine.
func (s *Spinner) Stop() {
	if s != nil {
		s.once.Do(func() { close(s.stop) })
		<-s.done
	}
}

// Took is a duration for people: 42s, 3m 05s.
func Took(d time.Duration) string {
	n := int(d.Round(time.Second) / time.Second)
	if n < 60 {
		return fmt.Sprintf("%ds", n)
	}
	return fmt.Sprintf("%dm %02ds", n/60, n%60)
}
