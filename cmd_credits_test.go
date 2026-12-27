package main

import (
	"strings"
	"testing"
	"time"
)

func TestCredits(t *testing.T) {
	f := newFakeAPI(t)
	p := newPerson(t, f)
	t.Chdir(t.TempDir())
	const get, put = "GET /v1/cloud/orgs/ws_1/credits", "PUT /v1/cloud/orgs/ws_1/credits/warning"
	f.on(get, map[string]any{"currency": "INR", "balance_minor": 137750, "state": "active", "low_credit_warning_minor": 50000,
		"spent_month_minor": 24500, "avg_per_day_minor": 2450, "runway_hours": 1349, "suspend_at": 0, "delete_at": 0})
	code, o, _ := p.dcloud(true, "", "credits")
	for _, w := range []string{"₹1,377.50", "about 56 days at ₹24.50 a day", "₹245 spent", "₹500"} {
		if code != 0 || !strings.Contains(o, w) {
			t.Fatalf("credits: %d, no %q in %s", code, w, o)
		}
	}
	if code, o, _ := p.dcloud(false, "", "--json", "credits"); code != 0 || !strings.Contains(o, `"currency"`) || !strings.Contains(o, "137750") {
		t.Fatalf("--json: %d %s", code, o)
	}

	// a workspace that uses nothing and turned the warning off
	f.on(get, map[string]any{"balance_minor": -41250, "state": "exhausted", "runway_hours": -1, "suspend_at": 0, "delete_at": 1800759200})
	until := "until " + time.Unix(1800759200, 0).Local().Format("2 Jan 2006, 15:04") + "."
	if code, o, e := p.dcloud(true, "", "credits"); code != 0 || strings.Contains(o, "about") || !strings.Contains(o, "off") || !strings.Contains(o+e, "Out of credits") ||
		!strings.Contains(strings.Join(strings.Fields(o+e), " "), until) || !strings.Contains(o+e, "Buy credits") {
		t.Fatalf("out of credits: %d %s %s", code, o, e)
	}
	// everything is deleted already: no date
	f.on(get, map[string]any{"balance_minor": -41250, "state": "exhausted", "runway_hours": -1, "delete_at": 0})
	if code, o, e := p.dcloud(true, "", "credits"); code != 0 || !strings.Contains(o+e, "Out of credits.") || strings.Contains(o+e, "deleted") {
		t.Fatalf("out of credits, no date: %d %s %s", code, o, e)
	}

	f.on(put, map[string]any{"status": "applied", "low_credit_warning_minor": 100000, "state": "active"})
	if code, _, e := p.dcloud(true, "", "credits", "warn", "₹1,000"); code != 0 || !strings.Contains(e, "below ₹1,000") {
		t.Fatalf("warn: %d %s", code, e)
	}
	if code, _, e := p.dcloud(true, "", "credits", "warn", "off"); code != 0 || !strings.Contains(e, "off") {
		t.Fatalf("off: %d %s", code, e)
	}
	if a, b := f.body(t, put, 0), f.body(t, put, 1); a["amount_minor"] != 100000.0 || b["amount_minor"] != 0.0 {
		t.Fatalf("bodies %v %v", a, b)
	}
	for _, args := range [][]string{{"credits", "warn"}, {"credits", "warn", "lots"}, {"credits", "warn", "NaN"}, {"credits", "buy", "500"}} {
		if code, _, _ := p.dcloud(true, "", args...); code == 0 || len(f.called(put)) != 2 {
			t.Fatalf("%v went through", args)
		}
	}
}

func TestRupees(t *testing.T) {
	for minor, want := range map[int64]string{0: "₹0", 5: "₹0.05", 10000: "₹100", 137750: "₹1,377.50", 50000000: "₹5,00,000", 1234567890: "₹1,23,45,678.90", -2500: "-₹25"} {
		if got := rupees(minor); got != want {
			t.Errorf("rupees(%d) = %s, want %s", minor, got, want)
		}
	}
}
