package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/out"
)

// What a person reads: sizes, times and objects in words. --json never comes through here.

// card shows one object: what a command made, or was asked to show.
func (a *App) card(title string, fields ...out.Field) { a.P.Card(title, fields) }

// done says a change was made; with --json the result line says it. Lines starting with "> " are next steps (out.Look.Text).
func (a *App) done(format string, args ...any) {
	if !a.JSON {
		a.P.Done(format, args...)
	}
}

// spin says what dcloud waits for, on a terminal.
func (a *App) spin(format string, args ...any) *out.Spinner {
	return a.P.Spin(fmt.Sprintf(format, args...))
}

// num is a number without zeros nobody needs: 1, 0.5, 1.2.
func num(f float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(f, 'f', 1, 64), ".0")
}

// human is bytes in the largest binary unit that keeps a number of at least 1.
func human(n int64) string {
	switch {
	case n >= 1<<40:
		return num(float64(n)/(1<<40)) + " TiB"
	case n >= 1<<30:
		return num(float64(n)/(1<<30)) + " GiB"
	case n >= 1<<20:
		return num(float64(n)/(1<<20)) + " MiB"
	case n >= 1<<10:
		return num(float64(n)/(1<<10)) + " KiB"
	}
	return fmt.Sprintf("%d B", n)
}

func memory(mb int) string { return human(int64(mb) << 20) }

// vcpu is millicores as cores: 500 is 0.5 vCPU.
func vcpu(millis int) string {
	return strconv.FormatFloat(float64(millis)/1000, 'f', -1, 64) + " vCPU"
}

// when is a time of the API in this computer's time zone.
func when(at string) string {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return at
	}
	return t.Local().Format("2 Jan 2006, 15:04")
}

func count(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.FormatInt(n, 10) + " " + many
}

// dashboardURL is a page of the project on the dashboard; "" with a developer key whose workspace nothing has asked for.
func (a *App) dashboardURL(parts ...string) string {
	if a.org == "" {
		return ""
	}
	u := a.appURL() + "/w/" + esc(a.org)
	for _, p := range parts {
		u += "/" + esc(p)
	}
	return u
}
