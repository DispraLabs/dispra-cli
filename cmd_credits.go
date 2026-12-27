package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/out"
)

// Credits (`dcloud credits`): what the workspace has left, how long it lasts, and the low credit warning. Any sign-in of an owner reads
// them; changing the warning takes a developer's sign-in, or a key of the whole workspace with full access. Buying is the dashboard's.

const creditsUsage = "usage: dcloud credits | credits warn <rupees>|off"

type credits struct {
	BalanceMinor int64  `json:"balance_minor"`
	State        string `json:"state"`
	WarnMinor    int64  `json:"low_credit_warning_minor"`
	SpentMonth   int64  `json:"spent_month_minor"`
	PerDay       int64  `json:"avg_per_day_minor"`
	RunwayHours  int64  `json:"runway_hours"` // -1: no usage to run out on
	DeleteAt     int64  `json:"delete_at"`    // unix seconds: out of credits, when everything charged for is deleted; 0: no date
}

func cmdCredits(env Env, args []string) int {
	warn := len(args) == 2 && args[0] == "warn"
	if len(args) != 0 && !warn {
		return env.P.Refuse(refusal("usage", creditsUsage))
	}
	if warn {
		minor, ok := warningAmount(args[1])
		if !ok {
			return env.P.Refuse(refusal("usage", fmt.Sprintf("%q is not an amount: give rupees, such as 500, or off.", args[1])))
		}
		return withApp(env, func(a *App) error { return a.creditsWarn(minor) })
	}
	return withApp(env, func(a *App) error { return a.creditsShow() })
}

// warningAmount reads rupees (500, ₹1,000, 49.50) as paise; off is 0. The server says which amounts it takes.
func warningAmount(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, "off") {
		return 0, true
	}
	v, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimPrefix(s, "₹"), ",", ""), 64)
	if err != nil || math.IsNaN(v) || v < 0 || v > 1e12 {
		return 0, false
	}
	return int64(math.Round(v * 100)), true
}

func (a *App) creditsShow() error {
	if err := a.workspace(); err != nil {
		return err
	}
	var c credits
	raw, err := a.both("/orgs/"+esc(a.org)+"/credits", &c)
	if err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(raw)
		return nil
	}
	lasts := ""
	if c.RunwayHours >= 0 && c.BalanceMinor > 0 {
		lasts = "about " + daysOrHours(c.RunwayHours) + " at " + rupees(c.PerDay) + " a day"
	}
	a.card("Credits", out.Field{Name: "Balance", Value: rupees(c.BalanceMinor)}, out.Field{Name: "Lasts", Value: lasts},
		out.Field{Name: "This month", Value: rupees(c.SpentMonth) + " spent"}, out.Field{Name: "Warn below", Value: warnWords(c.WarnMinor)})
	switch c.State {
	case "low":
		a.say("Credits are low.\n> Buy credits on the dashboard: Workspace settings > Billing")
	case "exhausted", "suspended":
		left := "Out of credits."
		if c.DeleteAt > 0 {
			left += " Everything keeps running until " + time.Unix(c.DeleteAt, 0).Local().Format("2 Jan 2006, 15:04") + ". Then it is deleted for good: services, volumes and their backups, buckets, static IPs and NAT gateways."
		}
		a.say("%s\n> Buy credits on the dashboard: Workspace settings > Billing", left)
	}
	return nil
}

func (a *App) creditsWarn(minor int64) error {
	if err := a.workspace(); err != nil {
		return err
	}
	var res map[string]any
	if err := a.do("PUT", "/orgs/"+esc(a.org)+"/credits/warning", map[string]any{"amount_minor": minor}, &res); err != nil {
		return err
	}
	if minor == 0 {
		return a.result(res, "Low credit warning is off. You still hear when credits run out.")
	}
	return a.result(res, "The workspace is warned when its credits go below %s.", rupees(minor))
}

func warnWords(minor int64) string {
	if minor == 0 {
		return "off"
	}
	return rupees(minor)
}

func daysOrHours(h int64) string {
	n, unit := h, "hour"
	if h >= 48 {
		n, unit = h/24, "day"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// rupees writes paise as people in India read them: ₹1,23,456.50, and no paise when there are none.
func rupees(minor int64) string {
	sign := ""
	if minor < 0 {
		sign, minor = "-", -minor
	}
	s := strconv.FormatInt(minor/100, 10)
	if len(s) > 3 {
		head, tail := s[:len(s)-3], s[len(s)-3:]
		for len(head) > 2 {
			tail = head[len(head)-2:] + "," + tail
			head = head[:len(head)-2]
		}
		s = head + "," + tail
	}
	if p := minor % 100; p != 0 {
		s += fmt.Sprintf(".%02d", p)
	}
	return sign + "₹" + s
}
