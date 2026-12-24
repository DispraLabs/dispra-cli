package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/term"
)

// sshFlags opens a shell in a running replica: the API mints a one-use console ticket, the CLI opens the control plane's console WebSocket
// with it (no Origin header: a CLI ticket is refused from a page) and relays the terminal. Binary frames are terminal bytes both ways; text
// frames are JSON control: {"t":"resize","cols","rows"} from here, {"t":"ready"} and {"t":"exit","reason"} from the replica.
func sshFlags(fs *flag.FlagSet) func(Env, []string) int {
	replica := fs.Int("replica", -1, "the replica slot to open the shell in (0 to 99; default the first)")
	return func(env Env, args []string) int {
		return withTarget(env, func(a *App) error {
			if *replica < -1 || *replica > 99 {
				return a.refuse("invalid_replica", "--replica is a replica slot from 0 to 99.")
			}
			if a.JSON || !isTTY(os.Stdin) || !isTTY(os.Stdout) {
				return a.refuse("terminal_required", "dcloud ssh needs an interactive terminal (stdin and stdout); it has no --json form.")
			}
			svc, err := a.service(arg(args, 0))
			if err != nil {
				return err
			}
			var tk struct {
				WSURL string `json:"ws_url"`
			}
			if err := a.do("POST", "/services/"+esc(svc.Svc)+"/console", nil, &tk); err != nil {
				return err
			}
			if tk.WSURL == "" {
				return a.refuse("console_unavailable", "The API answered no shell address for "+svc.Name+".")
			}
			fd := int(os.Stdin.Fd())
			cols, rows, _ := term.GetSize(int(os.Stdout.Fd()))
			u, err := consoleURL(tk.WSURL, cols, rows, *replica)
			if err != nil {
				return a.refuse("console_unavailable", err.Error())
			}
			hdr := http.Header{}
			a.cl.API.Apply(hdr)
			hdr.Set("User-Agent", a.cl.API.UserAgent)
			ws, resp, err := websocket.Dial(a.ctx, u, &websocket.DialOptions{HTTPHeader: hdr})
			if err != nil {
				msg := err.Error()
				if resp != nil {
					msg = "the shell refused to open"
					if resp.Body != nil {
						var body struct{ Code, Message string } // the response envelope
						if raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16)); json.Unmarshal(raw, &body) == nil && body.Message != "" {
							msg = body.Message
							if body.Code != "" {
								msg += " (" + body.Code + ")"
							}
						}
					}
				}
				return a.refuse("console_failed", "Couldn't open a shell in "+svc.Name+": "+msg)
			}
			defer ws.CloseNow()
			ws.SetReadLimit(1 << 20)
			old, err := term.MakeRaw(fd)
			if err != nil {
				return a.refuse("terminal_required", err.Error())
			}
			reason := relayConsole(a.ctx, ws, os.Stdin, os.Stdout, func() (int, int) {
				c, r, _ := term.GetSize(int(os.Stdout.Fd()))
				return c, r
			})
			_ = term.Restore(fd, old)
			switch reason {
			case "", "closed", "exit", "eof":
				return nil
			}
			a.say("The shell ended: %s.", reason)
			return nil
		})
	}
}

// consoleURL adds the terminal's size and the replica slot to the ticket's WebSocket address.
func consoleURL(ws string, cols, rows, slot int) (string, error) {
	u, err := url.Parse(ws)
	if err != nil || (u.Scheme != "wss" && u.Scheme != "ws") {
		return "", errors.New("the shell address is not a WebSocket URL")
	}
	q := u.Query()
	if cols > 0 && rows > 0 {
		q.Set("cols", strconv.Itoa(cols))
		q.Set("rows", strconv.Itoa(rows))
	}
	if slot >= 0 {
		q.Set("slot", strconv.Itoa(slot))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// relayConsole copies keystrokes up (binary), terminal bytes down, and the terminal size up when it changes, until either side ends. It
// returns why the session ended.
func relayConsole(ctx context.Context, ws *websocket.Conn, in io.Reader, out io.Writer, size func() (int, int)) string {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := in.Read(buf)
			if n > 0 && ws.Write(ctx, websocket.MessageBinary, buf[:n]) != nil {
				break
			}
			if err != nil {
				break
			}
		}
		cancel()
	}()
	go func() { // no SIGWINCH on every platform: poll the size
		c, r := size()
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if nc, nr := size(); nc > 0 && nr > 0 && (nc != c || nr != r) {
					c, r = nc, nr
					b, _ := json.Marshal(map[string]any{"t": "resize", "cols": c, "rows": r})
					_ = ws.Write(ctx, websocket.MessageText, b)
				}
			}
		}
	}()
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return "eof"
			}
			if r := websocket.CloseStatus(err); r == websocket.StatusNormalClosure || r == websocket.StatusGoingAway {
				return "closed"
			}
			return strings.TrimPrefix(err.Error(), "failed to get reader: ")
		}
		if typ == websocket.MessageBinary {
			_, _ = out.Write(data)
			continue
		}
		var ctl struct {
			T      string `json:"t"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal(data, &ctl) == nil && ctl.T == "exit" {
			_ = ws.Close(websocket.StatusNormalClosure, "")
			return firstNonEmpty(ctl.Reason, "exit")
		}
	}
}
