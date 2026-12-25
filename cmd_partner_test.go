package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPartner(t *testing.T) {
	f := newFakeAPI(t)
	p := newPerson(t, f)
	dir := t.TempDir()
	t.Chdir(dir)
	want := func(code int, o string, words ...string) {
		t.Helper()
		for _, w := range words {
			if code != 0 || !strings.Contains(o, w) {
				t.Fatalf("%d, no %q in %s", code, w, o)
			}
		}
	}
	f.on("GET /v1/partner/summary", map[string]any{"partner": map[string]any{"name": "Byte Studio", "code": "BYTE20", "code_active": true, "link": "https://dispralabs.com/r/BYTE20",
		"accumulated_minor": 100000, "sent_out_minor": 710000, "earned_minor": 810000, "customers": 6, "has_payout_details": false, "next_payout_at": "2027-02-11T20:00:00Z"}})
	code, o, e := p.dcloud(true, "", "partner")
	want(code, o+e, "₹1,000", "₹7,100", "₹8,100", "12 Feb 2027", "BYTE20", "No bank account yet")
	code, o, _ = p.dcloud(false, "", "--json", "partner", "summary")
	want(code, o, "810000")

	f.on("GET /v1/partner/customers", map[string]any{"customers": []any{map[string]any{"name": "Tala Foods", "joined_at": "2027-01-08T06:30:00Z", "paid_minor": 150000, "share_minor": 30000}},
		"pagination": map[string]any{"total": 3, "current_page": 1, "total_pages": 3, "has_more": true, "next_cursor": "2"}})
	code, o, e = p.dcloud(true, "", "partner", "customers", "--search", "tala", "--limit", "1")
	want(code, o+e, "Tala Foods", "8 Jan 2027", "₹1,500", "₹300", "--page 2")
	if c := f.called("GET /v1/partner/customers")[0]; !strings.Contains(c, "q=tala") || !strings.Contains(c, "limit=1") {
		t.Fatalf("asked %s", c)
	}

	payout := map[string]any{"id": "y1", "period_from": "2027-01-28T18:30:00Z", "period_to": "2027-02-11T18:30:00Z", "pay_at": "2027-02-12T04:30:00Z", "amount_minor": 100000, "status": "scheduled", "paid_to": "HDFC Bank ending 4821"}
	f.on("GET /v1/partner/payouts", map[string]any{"payouts": []any{payout}})
	code, o, e = p.dcloud(true, "", "partner", "payouts")
	want(code, o+e, "29 Jan 2027 to 11 Feb 2027", "scheduled", "ending 4821", "y1")
	f.on("GET /v1/partner/payouts/y1", map[string]any{"payout": payout, "entries": []any{map[string]any{"label": "Refund", "customer": "Tala Foods", "amount_minor": -10000, "base_minor": -50000, "at": "2027-02-04T06:30:00Z"}}})
	code, o, e = p.dcloud(true, "", "partner", "payout", "y1")
	want(code, o+e, "Payout of 12 Feb 2027", "Refund", "-₹500", "-₹100")

	const save = "PUT /v1/partner/listing"
	page := map[string]any{"listing": map[string]any{"slug": "byte", "status": "published", "has_changes": true,
		"draft": map[string]any{"name": "Byte", "logo_url": "x", "tagline": "Old", "about": "## Us & you", "services": []any{}}}}
	f.on("GET /v1/partner/listing", page)
	f.on(save, page)
	f.on("POST /v1/partner/listing/publish", page)
	code, o, e = p.dcloud(true, "", "partner", "page")
	want(code, o+e, "dispralabs.com/partners/byte", "changes that aren't on the site yet", "## Us & you")
	code, o, e = p.dcloud(true, "", "partner", "page", "export", "page.json")
	want(code, o+e, "page.json")
	b, _ := os.ReadFile(filepath.Join(dir, "page.json"))
	if s := string(b); !strings.Contains(s, "## Us & you") || strings.Contains(s, "logo_url") {
		t.Fatalf("exported %s", s)
	}
	if code, _, _ := p.dcloud(true, "", "partner", "page", "export", "page.json"); code == 0 {
		t.Fatal("wrote over a file")
	}
	_ = os.WriteFile("page.json", []byte(`{"tagline": "New"}`), 0o600)
	_ = os.WriteFile("about.md", []byte("# New about"), 0o600)
	code, o, e = p.dcloud(true, "", "partner", "page", "edit", "page.json", "--about", "about.md")
	want(code, o+e, "Draft saved")
	d := f.body(t, save, 0)["draft"].(map[string]any)
	if d["tagline"] != "New" || d["about"] != "# New about" || d["name"] != "Byte" || d["logo_url"] != "x" {
		t.Fatalf("saved %v", d)
	}
	_ = os.WriteFile("page.json", []byte(`{"tag_line": "New"}`), 0o600)
	if code, _, e := p.dcloud(true, "", "partner", "page", "edit", "page.json"); code == 0 || !strings.Contains(e, "tag_line") {
		t.Fatalf("an unknown field: %d %s", code, e)
	}
	if code, _, _ := p.dcloud(true, "n\n", "partner", "page", "publish"); code == 0 || len(f.called("POST /v1/partner/listing/publish")) != 0 {
		t.Fatal("published without a yes")
	}
	code, o, e = p.dcloud(true, "y\n", "partner", "page", "publish")
	want(code, o+e, "Published")

	for _, args := range [][]string{{"partner", "code"}, {"partner", "page", "edit"}, {"partner", "payout"}} {
		if code, _, _ := p.dcloud(true, "", args...); code == 0 {
			t.Fatalf("%v went through", args)
		}
	}
	p.env["DCLOUD_TOKEN"] = "dsp_test"
	if code, _, e := p.dcloud(true, "", "partner"); code == 0 || !strings.Contains(e, "dcloud login") {
		t.Fatalf("a developer key: %d %s", code, e)
	}
}
