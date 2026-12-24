package main

import (
	"flag"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// A project's webhooks: the addresses its events are sent to, signed with the project's one secret.

type webhook struct {
	Whk             string   `json:"whk"`
	URL             string   `json:"url"`
	Events          []string `json:"events"`
	Enabled         bool     `json:"enabled"`
	Healthy         bool     `json:"healthy"`
	DeliveredPct24h *float64 `json:"delivered_pct_24h"`
}

func (a *App) webhooks() ([]webhook, map[string]any, error) {
	var res struct {
		Webhooks []webhook `json:"webhooks"`
	}
	raw, err := a.both("/projects/"+esc(a.prj)+"/webhooks?limit=100", &res)
	return res.Webhooks, raw, err
}

// webhookByName finds a webhook by its id or its address.
func (a *App) webhookByName(name string) (webhook, error) {
	ws, _, err := a.webhooks()
	if err != nil {
		return webhook{}, err
	}
	var found []webhook
	for _, w := range ws {
		if w.Whk == name || w.URL == name {
			found = append(found, w)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return webhook{}, a.refuse("webhook_not_found", fmt.Sprintf("No webhook %q in %s. dcloud webhooks lists them.", name, a.projectName()))
	}
	return webhook{}, a.refuse("webhook_ambiguous", fmt.Sprintf("%d webhooks send to %s: name one by its id (dcloud webhooks).", len(found), name))
}

func cmdWebhooks(env Env, _ []string) int {
	return withTarget(env, func(a *App) error {
		ws, raw, err := a.webhooks()
		if err != nil {
			return err
		}
		if a.JSON {
			a.P.Result(raw)
			return nil
		}
		if len(ws) == 0 {
			a.say("%s has no webhooks.\n> Make one: dcloud webhook create https://example.com/hooks", a.projectName())
			return nil
		}
		rows := [][]string{}
		for _, w := range ws {
			state := "on"
			switch {
			case !w.Enabled:
				state = "paused"
			case !w.Healthy:
				state = "failing"
			}
			delivered := "-"
			if w.DeliveredPct24h != nil {
				delivered = num(*w.DeliveredPct24h) + "%"
			}
			rows = append(rows, []string{w.URL, eventNames(w.Events), state, delivered, w.Whk})
		}
		a.table([]string{"ADDRESS", "EVENTS", "STATE", "DELIVERED (24H)", "ID"}, rows)
		return nil
	})
}

func eventNames(events []string) string {
	if len(events) == 0 {
		return "every event"
	}
	return strings.Join(events, ", ")
}

const webhookUsage = "usage: dcloud webhook create <https://...> [--events a,b] | update <webhook> [--url https://...] [--events a,b|all] [--enabled on|off] | delete <webhook> | test <webhook> | " +
	"deliveries [webhook] [--failed] [--event e] [--limit N] [--cursor c] | secret [--reveal | --rotate]"

func webhookFlags(fs *flag.FlagSet) func(Env, []string) int {
	to := fs.String("url", "", "update: a new https address")
	events := fs.String("events", "", "create, update: the events it gets, e.g. deployment.succeeded,deployment.failed (default, or all: every event)")
	enabled := fs.String("enabled", "", "update: off pauses it, on starts it again")
	failed := fs.Bool("failed", false, "deliveries: only those that were given up, of every webhook")
	event := fs.String("event", "", "deliveries: only this event, of every webhook")
	limit := fs.Int("limit", 50, "deliveries: how many (1 to 100)")
	cursor := fs.String("cursor", "", "deliveries: the next page (next_cursor of the previous one)")
	reveal := fs.Bool("reveal", false, "secret: show the whole secret")
	rotate := fs.Bool("rotate", false, "secret: replace it; the old one stops at once")
	return func(env Env, args []string) int {
		sub := arg(args, 0)
		ok := len(args) == map[string]int{"create": 2, "update": 2, "delete": 2, "test": 2, "deliveries": 1, "secret": 1}[sub] || (sub == "deliveries" && len(args) == 2)
		if !ok || len(args) == 0 || (*reveal && *rotate) || (sub == "deliveries" && len(args) == 2 && (*failed || *event != "")) {
			return env.P.Refuse(refusal("usage", webhookUsage))
		}
		on, given := onOff(*enabled)
		if *enabled != "" && !given {
			return env.P.Refuse(refusal("usage", "--enabled is on or off."))
		}
		list := []string{}
		if *events != "all" {
			for _, e := range strings.Split(*events, ",") {
				if e = strings.TrimSpace(e); e != "" {
					list = append(list, e)
				}
			}
		}
		if sub == "update" && *to == "" && *events == "" && !given {
			return env.P.Refuse(refusal("usage", "Say what to change: --url, --events or --enabled."))
		}
		return withTarget(env, func(a *App) error {
			path := "/projects/" + esc(a.prj) + "/webhooks/"
			var res map[string]any
			switch sub {
			case "create":
				if err := a.do("PUT", path+"new", map[string]any{"url": args[1], "events": list}, &res); err != nil {
					return err
				}
				return a.result(res, "Created the webhook %v: %s to %s.\n> Send it a test: dcloud webhook test %v\n> Check its signature with: dcloud webhook secret --reveal", res["whk"], eventNames(list), args[1], res["whk"])
			case "secret":
				return a.webhookSecret(*reveal, *rotate)
			case "deliveries":
				return a.webhookDeliveries(arg(args, 1), *failed, *event, *limit, *cursor)
			}
			w, err := a.webhookByName(args[1])
			if err != nil {
				return err
			}
			switch sub {
			case "update": // the API replaces the webhook: what is not named stays as it is
				body := map[string]any{"url": firstNonEmpty(*to, w.URL), "events": list}
				if *events == "" {
					body["events"] = append([]string{}, w.Events...)
				}
				if given {
					body["enabled"] = on
				}
				if err := a.do("PUT", path+esc(w.Whk), body, &res); err != nil {
					return err
				}
				return a.result(res, "Updated the webhook %s.", w.Whk)
			case "test":
				if err := a.do("POST", path+esc(w.Whk)+"/test", nil, &res); err != nil {
					return err
				}
				return a.result(res, "Sent a test event to %s.\n> See how it went: dcloud webhook deliveries %s", w.URL, w.Whk)
			}
			if err := a.confirm("Delete the webhook to " + w.URL + "? Nothing more is sent to it."); err != nil {
				return err
			}
			if err := a.do("DELETE", path+esc(w.Whk), nil, &res); err != nil {
				return err
			}
			return a.result(res, "Deleted the webhook to %s.", w.URL)
		})
	}
}

func (a *App) webhookDeliveries(name string, failed bool, event string, limit int, cursor string) error {
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	path := "/projects/" + esc(a.prj) + "/webhook-deliveries"
	if name != "" {
		w, err := a.webhookByName(name)
		if err != nil {
			return err
		}
		path = "/projects/" + esc(a.prj) + "/webhooks/" + esc(w.Whk) + "/deliveries"
	}
	for k, v := range map[string]string{"cursor": cursor, "event": event, "state": map[bool]string{true: "failed"}[failed]} {
		if v != "" {
			q.Set(k, v)
		}
	}
	var res struct {
		Deliveries []struct {
			At         string `json:"at"`
			Event      string `json:"event"`
			Whk        string `json:"whk"`
			StatusCode int    `json:"status_code"`
			Attempt    int    `json:"attempt"`
			State      string `json:"state"`
			ErrorKind  string `json:"error_kind"`
		} `json:"deliveries"`
	}
	return a.listPage(path+"?"+q.Encode(), &res, func() ([]string, [][]string, string) {
		rows := [][]string{}
		for _, d := range res.Deliveries {
			answer := d.ErrorKind
			if d.StatusCode > 0 {
				answer = strconv.Itoa(d.StatusCode)
			}
			rows = append(rows, []string{when(d.At), d.Event, d.State, dash(answer), strconv.Itoa(d.Attempt), d.Whk})
		}
		return []string{"AT", "EVENT", "STATE", "ANSWER", "ATTEMPTS", "WEBHOOK"}, rows, "Nothing was sent."
	})
}

func (a *App) webhookSecret(reveal, rotate bool) error {
	path := "/projects/" + esc(a.prj) + "/webhook-secret"
	var res map[string]any
	switch {
	case rotate:
		if err := a.confirm("Replace the webhook signing secret of " + a.projectName() + "? The old one stops at once: your receivers refuse deliveries until they have the new one."); err != nil {
			return err
		}
		if err := a.doAdmin("Replacing the webhook secret", "POST", path+"/rotate", nil, &res); err != nil {
			return err
		}
	case reveal:
		if err := a.do("POST", path+"/reveal", nil, &res); err != nil {
			return err
		}
	default:
		if err := a.get(path, &res); err != nil {
			return err
		}
	}
	if a.JSON {
		a.P.Result(res)
		return nil
	}
	if s, _ := res["secret"].(string); s != "" {
		if rotate {
			a.done("Replaced the webhook signing secret.")
		}
		fmt.Fprintln(a.stdout(), s)
		return nil
	}
	if m, _ := res["masked"].(string); m != "" {
		fmt.Fprintln(a.stdout(), m)
		a.say("> See the whole secret: dcloud webhook secret --reveal")
		return nil
	}
	a.say("%s has no webhook secret yet: its first webhook makes it.", a.projectName())
	return nil
}
