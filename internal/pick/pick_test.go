package pick

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

// keys gives each key press in a read of its own, as a terminal does.
type keys []string

func (k *keys) Read(p []byte) (int, error) {
	if len(*k) == 0 {
		return 0, io.EOF
	}
	n := copy(p, (*k)[0])
	*k = (*k)[1:]
	return n, nil
}

func TestRun(t *testing.T) {
	const up, down, esc = "\x1b[A", "\x1b[B", "\x1b"
	for what, c := range map[string]struct {
		keys  keys
		start int
		want  int
		query string
		err   error
	}{
		"enter":                   {keys{"\r"}, 0, 0, "", nil},
		"start":                   {keys{"\r"}, 1, 1, "", nil},
		"down":                    {keys{down, "\r"}, 0, 1, "", nil},
		"application mode arrows": {keys{"\x1bOB", "\r"}, 0, 1, "", nil},
		"up goes round to create": {keys{up, "\r"}, 0, 3, "", nil},
		"filter":                  {keys{"L", "a", "\r"}, 0, 1, "La", nil},
		"filter, backspace":       {keys{"l", "x", "\x7f", "\r"}, 0, 1, "l", nil},
		"no match creates":        {keys{"N", "e", "w", " ", "é", "\r"}, 0, 3, "New é", nil},
		"esc clears":              {keys{"l", esc, "\r"}, 0, 0, "", nil},
		"another key's sequence":  {keys{"\x1b[3~", "\r"}, 0, 0, "", nil},
		"pasted, arrow included":  {keys{"twin" + "\r"}, 0, 2, "twin", nil},
		"ctrl-c":                  {keys{"\x03"}, 0, -1, "", ErrCancelled},
		"the terminal went away":  {keys{down}, 0, -1, "", ErrCancelled},
	} {
		var w bytes.Buffer
		i, q, err := Run(bufio.NewReader(&c.keys), &w, 80, Menu{Title: "Project", Options: []string{"Shop", "Lab\x1b[2J", "Twin"}, Create: "Create a new project", Start: c.start})
		if i != c.want || q != c.query || !errors.Is(err, c.err) {
			t.Errorf("%s: %d %q %v", what, i, q, err)
		}
		if strings.Contains(w.String(), "\x1b[2J") || !strings.HasSuffix(w.String(), "\x1b[?25h") {
			t.Errorf("%s: a name's escape got through, or the cursor stays hidden: %q", what, w.String())
		}
	}
	// no option to create: nothing matching takes nothing
	if i, _, err := Run(bufio.NewReader(&keys{"x", "\r", "\x7f", "\r"}), io.Discard, 20, Menu{Title: "Region", Options: []string{"India"}}); i != 0 || err != nil {
		t.Errorf("%d %v", i, err)
	}
}

func TestLongList(t *testing.T) {
	var opts []string
	k := keys{}
	for i := 0; i < 30; i++ {
		opts = append(opts, strings.Repeat("long ", 30)+string(rune('a'+i%26)))
		k = append(k, "\x1b[B")
	}
	k = append(k[:25], "\r")
	var w bytes.Buffer
	if i, _, err := Run(bufio.NewReader(&k), &w, 40, Menu{Title: "P", Options: opts}); i != 25 || err != nil {
		t.Fatalf("%d %v", i, err)
	}
	if !strings.Contains(w.String(), "26 of 30") || strings.Count(w.String(), "\x1b[12A") == 0 {
		t.Error("the window isn't ten rows")
	}
}
