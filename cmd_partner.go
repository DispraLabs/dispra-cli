package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/out"
)

// The partner program (`dcloud partner`): what the person signed in earned as a Dispra partner, from whom, what was sent, and their page on
// dispralabs.com/partners. A partner is a person, so a developer key can't be one. Applying, the code and the bank account are the partner
// portal's.

const (
	partnerUsage  = "usage: dcloud partner [summary] | customers [--search text] | payouts | payout <id> | page [export <file>|edit <file>|publish|unpublish] [--about about.md]"
	partnerPortal = "https://partner.dispralabs.com"
)

type partnerSummary struct {
	Partner struct {
		Name        string `json:"name"`
		Code        string `json:"code"`
		CodeActive  bool   `json:"code_active"`
		Link        string `json:"link"`
		Accumulated int64  `json:"accumulated_minor"`
		Sent        int64  `json:"sent_out_minor"`
		Earned      int64  `json:"earned_minor"`
		Customers   int64  `json:"customers"`
		HasDetails  bool   `json:"has_payout_details"`
		NextPayout  string `json:"next_payout_at"`
	} `json:"partner"`
}

type partnerPayout struct {
	ID       string `json:"id"`
	From     string `json:"period_from"`
	To       string `json:"period_to"` // the moment after the last day
	PayAt    string `json:"pay_at"`
	Amount   int64  `json:"amount_minor"`
	Status   string `json:"status"`
	PaidTo   string `json:"paid_to"`
	Failure  string `json:"failure_reason"`
	Payments int    `json:"payments"`
}

type partnerPage struct {
	Slug       string          `json:"slug"`
	Status     string          `json:"status"`
	Note       string          `json:"status_note"`
	Draft      json.RawMessage `json:"draft"`
	HasChanges bool            `json:"has_changes"`
}

func partnerFlags(fs *flag.FlagSet) func(Env, []string) int {
	search := fs.String("search", "", "customers: only names with this text")
	about := fs.String("about", "", "page edit: a Markdown file for the About text")
	pg := pagingFlags(fs, 0, "customers and payouts: ")
	return func(env Env, args []string) int {
		what, rest := arg(args, 0), args
		if len(args) > 0 {
			rest = args[1:]
		}
		var run func(a *App) error
		switch {
		case (what == "" || what == "summary") && len(rest) == 0:
			run = func(a *App) error { return a.partnerSummary() }
		case what == "customers" && len(rest) == 0:
			run = func(a *App) error { return a.partnerCustomers(*search, pg) }
		case what == "payouts" && len(rest) == 0:
			run = func(a *App) error { return a.partnerPayouts(pg) }
		case what == "payout" && len(rest) == 1:
			run = func(a *App) error { return a.partnerPayout(rest[0]) }
		case what == "page" && len(rest) == 0:
			run = func(a *App) error { return a.partnerPageShow() }
		case what == "page" && rest[0] == "export" && len(rest) <= 2:
			run = func(a *App) error { return a.partnerPageExport(arg(rest, 1)) }
		case what == "page" && rest[0] == "edit" && len(rest) <= 2 && (len(rest) == 2 || *about != ""):
			run = func(a *App) error { return a.partnerPageEdit(arg(rest, 1), *about) }
		case what == "page" && len(rest) == 1 && (rest[0] == "publish" || rest[0] == "unpublish"):
			run = func(a *App) error { return a.partnerPagePublish(rest[0] == "publish") }
		default:
			return env.P.Refuse(refusal("usage", partnerUsage))
		}
		return withClient(env, func(a *App) error {
			if a.key {
				return a.refuse("login_required", "The partner program is about a person, and a developer key isn't one. Unset DCLOUD_TOKEN and run `dcloud login`.")
			}
			return run(a)
		})
	}
}

func (a *App) partnerSummary() error {
	var s partnerSummary
	raw, err := a.both("/partner/summary", &s)
	if err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(raw)
		return nil
	}
	p := s.Partner
	code := p.Code
	if code != "" && !p.CodeActive {
		code += " (off)"
	}
	a.card(p.Name, out.Field{Name: "Accumulated", Value: rupees(p.Accumulated)}, out.Field{Name: "Sent out", Value: rupees(p.Sent)},
		out.Field{Name: "Total earned", Value: rupees(p.Earned)}, out.Field{Name: "Next payout", Value: payoutDay(p.NextPayout)},
		out.Field{Name: "Customers", Value: fmt.Sprint(p.Customers)}, out.Field{Name: "Code", Value: code}, out.Field{Name: "Link", Value: p.Link})
	switch {
	case p.Code == "":
		a.say("You haven't chosen your partner code.\n> Choose it: " + partnerPortal)
	case !p.HasDetails:
		a.say("No bank account yet, so payouts wait.\n> Add one: " + partnerPortal)
	}
	return nil
}

func (a *App) partnerCustomers(search string, pg paging) error {
	var raw pagedRaw
	if err := a.get("/partner/customers"+pg.query(map[string]string{"q": strings.TrimSpace(search)}), &raw); err != nil {
		return err
	}
	var res struct {
		Customers []struct {
			Name    string `json:"name"`
			Joined  string `json:"joined_at"`
			Deleted bool   `json:"deleted"`
			Paid    int64  `json:"paid_minor"`
			Share   int64  `json:"share_minor"`
		} `json:"customers"`
	}
	m := raw.both(&res)
	if a.JSON {
		a.P.Result(m)
		return nil
	}
	if len(res.Customers) == 0 {
		a.say("No customers%s.", map[bool]string{true: " yet", false: " match"}[search == ""])
		return nil
	}
	rows := [][]string{}
	for _, c := range res.Customers {
		if c.Deleted {
			c.Name += " (deleted)"
		}
		rows = append(rows, []string{c.Name, payoutDay(c.Joined), rupees(c.Paid), rupees(c.Share)})
	}
	a.table([]string{"CUSTOMER", "JOINED", "PAID", "YOUR SHARE"}, rows)
	a.sayPlace(raw.place)
	return nil
}

func (a *App) partnerPayouts(pg paging) error {
	var raw pagedRaw
	if err := a.get("/partner/payouts"+pg.query(nil), &raw); err != nil {
		return err
	}
	var res struct {
		Payouts []partnerPayout `json:"payouts"`
	}
	m := raw.both(&res)
	if a.JSON {
		a.P.Result(m)
		return nil
	}
	if len(res.Payouts) == 0 {
		a.say("No payouts yet. One is made every 14 days, on a Friday.")
		return nil
	}
	rows := [][]string{}
	for _, y := range res.Payouts {
		rows = append(rows, []string{payoutDay(y.PayAt), rupees(y.Amount), y.Status, payoutDays(y.From, y.To), dash(y.PaidTo), y.ID})
	}
	a.table([]string{"PAYOUT", "AMOUNT", "STATUS", "FOR", "PAID TO", "ID"}, rows)
	a.sayPlace(raw.place)
	a.say("> What is in one: dcloud partner payout <id>")
	return nil
}

func (a *App) partnerPayout(id string) error {
	var res struct {
		Payout  partnerPayout `json:"payout"`
		Entries []struct {
			Label    string `json:"label"`
			Customer string `json:"customer"`
			Amount   int64  `json:"amount_minor"`
			Base     int64  `json:"base_minor"`
			At       string `json:"at"`
		} `json:"entries"`
	}
	raw, err := a.both("/partner/payouts/"+esc(id), &res)
	if err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(raw)
		return nil
	}
	y := res.Payout
	a.card("Payout of "+payoutDay(y.PayAt), out.Field{Name: "Amount", Value: rupees(y.Amount)}, out.Field{Name: "Status", Value: y.Status},
		out.Field{Name: "Why", Value: y.Failure}, out.Field{Name: "For", Value: payoutDays(y.From, y.To)}, out.Field{Name: "Paid to", Value: y.PaidTo})
	rows := [][]string{}
	for _, e := range res.Entries {
		paid := "-"
		if e.Base != 0 {
			paid = rupees(e.Base)
		}
		rows = append(rows, []string{payoutDay(e.At), e.Label, dash(e.Customer), paid, rupees(e.Amount)})
	}
	if len(rows) > 0 {
		a.table([]string{"DATE", "WHAT", "CUSTOMER", "PAYMENT", "YOUR SHARE"}, rows)
	}
	return nil
}

func (a *App) partnerListing() (p partnerPage, raw map[string]any, err error) {
	var res struct {
		Listing partnerPage `json:"listing"`
	}
	raw, err = a.both("/partner/listing", &res)
	return res.Listing, raw, err
}

func (a *App) partnerPageShow() error {
	p, raw, err := a.partnerListing()
	if err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(raw)
		return nil
	}
	var d struct {
		Name      string   `json:"name"`
		Tagline   string   `json:"tagline"`
		Services  []string `json:"services"`
		Locations []string `json:"locations"`
		About     string   `json:"about"`
	}
	if err := json.Unmarshal(p.Draft, &d); err != nil {
		return a.refuse("bad_answer", "The page can't be read: "+err.Error())
	}
	status := strings.ReplaceAll(p.Status, "_", " ")
	if p.Status == "published" && p.HasChanges {
		status += ", with changes that aren't on the site yet"
	}
	a.card(d.Name, out.Field{Name: "Status", Value: status}, out.Field{Name: "Why", Value: p.Note}, out.Field{Name: "Address", Value: p.address()},
		out.Field{Name: "Tagline", Value: d.Tagline}, out.Field{Name: "Services", Value: strings.Join(d.Services, ", ")},
		out.Field{Name: "Locations", Value: strings.Join(d.Locations, "; ")})
	if d.About != "" {
		a.say("%s", d.About)
	}
	a.say("> Edit it: dcloud partner page export page.json, change the file, dcloud partner page edit page.json")
	return nil
}

func (p partnerPage) address() string {
	if p.Slug == "" {
		return ""
	}
	return "https://dispralabs.com/partners/" + p.Slug
}

// partnerPageExport writes the draft to a file, or prints it.
func (a *App) partnerPageExport(file string) error {
	p, _, err := a.partnerListing()
	if err != nil {
		return err
	}
	fields := map[string]any{}
	if err := json.Unmarshal(p.Draft, &fields); err != nil {
		return a.refuse("bad_answer", "The page can't be read: "+err.Error())
	}
	delete(fields, "logo_url") // the portal's upload sets it
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(fields); err != nil {
		return a.refuse("bad_answer", "The page can't be written: "+err.Error())
	}
	if file == "" || file == "-" {
		_, err := a.stdout().Write(b.Bytes())
		return err
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return a.refuse("file_exists", file+" is already there. Give another name, or delete it first.")
	}
	if err == nil {
		_, err = f.Write(b.Bytes())
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		return a.refuse("write_failed", err.Error())
	}
	return a.result(map[string]any{"file": file}, "Your page's draft is in %s.\n> Change it, then: dcloud partner page edit %s", file, file)
}

// partnerPageEdit puts a file's fields, and the About text of a Markdown file, over the draft. What neither names stays.
func (a *App) partnerPageEdit(file, about string) error {
	fields := map[string]any{}
	if file != "" {
		b, err := a.readInput(file)
		if err != nil {
			return a.refuse("read_failed", err.Error())
		}
		if err := json.Unmarshal(b, &fields); err != nil || fields == nil {
			return a.refuse("bad_file", file+" isn't a page: it takes the JSON that `dcloud partner page export` writes.")
		}
	}
	if about != "" {
		b, err := a.readInput(about)
		if err != nil {
			return a.refuse("read_failed", err.Error())
		}
		fields["about"] = string(b)
	}
	p, _, err := a.partnerListing()
	if err != nil {
		return err
	}
	draft := map[string]any{}
	if err := json.Unmarshal(p.Draft, &draft); err != nil {
		return a.refuse("bad_answer", "The page can't be read: "+err.Error())
	}
	slug := p.Slug
	for k, v := range fields {
		if k == "slug" {
			slug, _ = v.(string)
			continue
		}
		if _, known := draft[k]; !known {
			return a.refuse("bad_file", fmt.Sprintf("A page has no %q. `dcloud partner page export` shows what it has.", k))
		}
		draft[k] = v
	}
	var res map[string]any
	if err := a.do("PUT", "/partner/listing", map[string]any{"slug": slug, "draft": draft}, &res); err != nil {
		return err
	}
	return a.result(res, "Draft saved. Visitors don't see it yet.\n> Look at it: "+partnerPortal+"/page\n> Put it on the site: dcloud partner page publish")
}

func (a *App) readInput(file string) ([]byte, error) {
	if file == "-" {
		return io.ReadAll(a.input())
	}
	return os.ReadFile(file)
}

func (a *App) partnerPagePublish(on bool) error {
	p, _, err := a.partnerListing()
	if err != nil {
		return err
	}
	question, path := "Put your page on "+p.address()+"?", "/partner/listing/publish"
	if !on {
		question, path = "Take your page off "+p.address()+"? The draft stays.", "/partner/listing/unpublish"
	}
	if err := a.confirm(question); err != nil {
		return err
	}
	var res map[string]any
	if err := a.do("POST", path, nil, &res); err != nil {
		return err
	}
	if on {
		return a.result(res, "Published. %s shows it within five minutes.", p.address())
	}
	return a.result(res, "Your page is off the site within five minutes.")
}

// The program's calendar is India's: a payout day is the same day wherever it is read.
var india = time.FixedZone("IST", 5*3600+1800)

func payoutDay(at string) string {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return at
	}
	return t.In(india).Format("2 Jan 2006")
}

// payoutDays is a period by its first and last day; to is the moment after the last.
func payoutDays(from, to string) string {
	t, err := time.Parse(time.RFC3339Nano, to)
	if err != nil {
		return payoutDay(from)
	}
	return payoutDay(from) + " to " + payoutDay(t.Add(-time.Second).Format(time.RFC3339Nano))
}
