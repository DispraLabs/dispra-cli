// Package pick is a one-line-per-option menu for a terminal: arrows move, typing filters, Enter takes. The caller puts the terminal in raw
// mode and gives a reader of its keys.
package pick

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// ErrCancelled: the person pressed Ctrl-C or Ctrl-D, or the input ended.
var ErrCancelled = errors.New("cancelled")

// Menu is one question. Create, when set, is a last option that filtering never hides ("Create a new project"): what the person typed
// becomes its text, so that typing a name nothing has offers to create it.
type Menu struct {
	Title   string
	Options []string
	Create  string
	Start   int // the option the cursor starts on
}

const rows = 10 // options shown at once

type state struct {
	Menu
	query  string
	shown  []int // indexes of Options that match query; len(Options) is Create
	cursor int   // in shown
	drawn  int   // lines on the screen to go back over
}

// Run shows the menu on w and answers the option taken (len(Options) for Create) and what was typed.
func Run(r *bufio.Reader, w io.Writer, width int, m Menu) (int, string, error) {
	for i, o := range m.Options {
		m.Options[i] = clean(o)
	}
	s := &state{Menu: m}
	s.filter()
	if m.Start > 0 && m.Start < len(s.shown) {
		s.cursor = m.Start
	}
	fmt.Fprint(w, "\x1b[?25l")
	defer fmt.Fprint(w, "\x1b[?25h")
	for {
		s.draw(w, width)
		c, _, err := r.ReadRune()
		if err != nil {
			s.end(w, "")
			return -1, "", ErrCancelled
		}
		switch c {
		case 3, 4: // Ctrl-C, Ctrl-D
			s.end(w, "")
			return -1, "", ErrCancelled
		case '\r', '\n':
			if len(s.shown) == 0 {
				continue
			}
			i := s.shown[s.cursor]
			label := s.Create
			if i < len(s.Options) {
				label = s.Options[i]
			}
			s.end(w, label)
			return i, strings.TrimSpace(s.query), nil
		case 16: // Ctrl-P
			s.move(-1)
		case 14, '\t': // Ctrl-N
			s.move(1)
		case 127, 8:
			if q := []rune(s.query); len(q) > 0 {
				s.query = string(q[:len(q)-1])
				s.filter()
			}
		case 21: // Ctrl-U
			s.query = ""
			s.filter()
		case 27:
			s.escape(r)
		default:
			if unicode.IsPrint(c) {
				s.query += string(c)
				s.filter()
			}
		}
	}
}

// escape reads the rest of an escape sequence, which arrives with its first byte; Esc alone clears the filter.
func (s *state) escape(r *bufio.Reader) {
	if r.Buffered() == 0 {
		s.query = ""
		s.filter()
		return
	}
	if b, _ := r.ReadByte(); b != '[' && b != 'O' {
		return
	}
	for r.Buffered() > 0 {
		b, _ := r.ReadByte()
		if b < '@' || b > '~' { // a parameter: the sequence goes on
			continue
		}
		switch b {
		case 'A':
			s.move(-1)
		case 'B':
			s.move(1)
		}
		return
	}
}

func (s *state) move(by int) {
	if n := len(s.shown); n > 0 {
		s.cursor = (s.cursor + by + n) % n
	}
}

func (s *state) filter() {
	s.shown, s.cursor = nil, 0
	q := strings.ToLower(strings.TrimSpace(s.query))
	for i, o := range s.Options {
		if strings.Contains(strings.ToLower(o), q) {
			s.shown = append(s.shown, i)
		}
	}
	if s.Create != "" {
		s.shown = append(s.shown, len(s.Options))
	}
}

func (s *state) draw(w io.Writer, width int) {
	var b strings.Builder
	s.back(&b)
	hint := "\x1b[2m(arrows to move, type to filter)\x1b[0m"
	if s.query != "" {
		hint = cut(s.query, width-len([]rune(s.Title))-4)
	} else if width < len(s.Title)+40 {
		hint = ""
	}
	fmt.Fprintf(&b, "\x1b[1m%s\x1b[0m: %s\r\n", s.Title, hint)
	s.drawn = 1
	from := 0
	if s.cursor >= rows {
		from = s.cursor - rows + 1
	}
	for i := from; i < len(s.shown) && i < from+rows; i++ {
		label := s.Create
		if s.shown[i] < len(s.Options) {
			label = s.Options[s.shown[i]]
		} else {
			label = "+ " + label
			if q := strings.TrimSpace(s.query); q != "" {
				label += ": " + q
			}
		}
		label = cut(label, width-3)
		if i == s.cursor {
			fmt.Fprintf(&b, "\x1b[36m> %s\x1b[0m\r\n", label)
		} else {
			fmt.Fprintf(&b, "  %s\r\n", label)
		}
		s.drawn++
	}
	if len(s.shown) == 0 {
		b.WriteString("  nothing matches\r\n")
		s.drawn++
	} else if len(s.shown) > rows {
		fmt.Fprintf(&b, "\x1b[2m  %d of %d\x1b[0m\r\n", s.cursor+1, len(s.shown))
		s.drawn++
	}
	_, _ = io.WriteString(w, b.String())
}

// back goes to the menu's first line and clears from there.
func (s *state) back(b *strings.Builder) {
	if s.drawn > 0 {
		fmt.Fprintf(b, "\x1b[%dA\r\x1b[J", s.drawn)
	}
}

// end leaves one line of the menu: the question and what was taken.
func (s *state) end(w io.Writer, label string) {
	var b strings.Builder
	s.back(&b)
	fmt.Fprintf(&b, "\x1b[1m%s\x1b[0m: %s\r\n", s.Title, label)
	_, _ = io.WriteString(w, b.String())
}

// cut keeps a label on one line: a wrapped one would be drawn over wrongly.
func cut(s string, width int) string {
	r := []rune(s)
	if width < 4 || len(r) <= width {
		return s
	}
	return string(r[:width-3]) + "..."
}

// clean drops control characters: a project's name must not drive the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
}
