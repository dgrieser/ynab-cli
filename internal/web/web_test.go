package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ptr(v int64) *int64 { return &v }

// sample is a month of which 2 January is today: pay of 1000 entered, rent and
// the card's payment scheduled, 100 left for food, 30 of it until the 10th.
func sample() *Snapshot {
	return &Snapshot{Version: Version, Today: "2027-01-02", Currency: Currency{"EUR", "€", 2}, StatementDay: 10,
		Bank:     Account{Name: "Giro", Balance: 900_000, Limit: ptr(100_000)},
		Card:     Account{Name: "Visa", Balance: -200_000},
		Spending: []string{"Food"},
		Months: []Month{{Month: "2026-12", Available: map[string]int64{"Food": 5_000}},
			{Month: "2027-01", Available: map[string]int64{"Food": 100_000}, UntilStatement: ptr(40_000)}},
		Entered: []Entry{
			{Date: "2026-12-30", Amount: -50_000, Payee: "Old"},
			{Date: "2027-01-01", Amount: 1_000_000, Payee: "Boss", Income: true},
			{Date: "2027-01-01", Card: true, Amount: -10_000, Payee: "<b>Shop</b>", Category: "Food", Spending: map[string]int64{"Food": -10_000}},
		},
		Planned: []Entry{
			{Date: "2027-01-01", Amount: -800_000, Payee: "Rent", Category: "Home", Memo: "flat; match: abc"},
			{Date: "2027-01-18", Amount: -1_000, Transfer: "Visa", Between: true, ToCard: -1_000},
			{Date: "2027-01-18", Card: true, Amount: 1_000, Transfer: "Giro", Between: true},
			{Date: "2027-01-20", Amount: -50_000, Transfer: "Klarna", Memo: "1 of 2"},
		}}
}

func TestMonth(t *testing.T) {
	s := sample()
	m, err := s.month(s.Months[1])
	if err != nil {
		t.Fatal(err)
	}
	if m.bankStart != -100_000 || m.cardStart != -190_000 {
		t.Errorf("start %d, %d", m.bankStart, m.cardStart)
	}
	if m.untilStatement != 30_000 {
		t.Errorf("until the statement %d, want 40 less the 10 spent", m.untilStatement)
	}
	// The card owes 200 and 30 more at the statement.
	if m.payment == nil || m.payment.bank != -230_000 || m.payment.card != 230_000 {
		t.Fatalf("payment %+v", m.payment)
	}
	last := m.rows[len(m.rows)-1]
	if last.date != "2027-01-31" || last.bankAfter != 900_000-800_000-230_000-50_000 || last.cardAfter != -70_000 || last.left["Food"] != 0 {
		t.Errorf("last row %+v", last)
	}
	if m.lowest != -180_000 || m.lowestDate != "2027-01-20" || m.in != 1_000_000 || m.out != 1_080_000 {
		t.Errorf("lowest %d on %s, in %d, out %d", m.lowest, m.lowestDate, m.in, m.out)
	}
	var early int64
	for _, r := range m.rows {
		if r.estimate && r.date <= "2027-01-10" {
			early -= r.card
		}
		if r.entry.Payee == "Rent" && r.date != "2027-01-02" {
			t.Errorf("overdue rent on %s", r.date)
		}
	}
	if early != 30_000 {
		t.Errorf("%d spent until the statement", early)
	}

	// A month that is over has only what was entered.
	if m, err = s.month(s.Months[0]); err != nil || len(m.rows) != 1 || m.bankStart != -50_000 || m.payment != nil {
		t.Errorf("december %+v, %v", m, err)
	}
}

// What is scheduled from the categories of the daily spending is not spent
// twice.
func TestMonthScheduledSpending(t *testing.T) {
	s := sample()
	s.Planned = append(s.Planned, Entry{Date: "2027-01-05", Card: true, Amount: -20_000, Payee: "Box", Category: "Food", Spending: map[string]int64{"Food": -20_000}})
	m, err := s.month(s.Months[1])
	if err != nil {
		t.Fatal(err)
	}
	last := m.rows[len(m.rows)-1]
	if last.left["Food"] != 0 || last.cardAfter != -70_000 || m.untilStatement != 10_000 || m.payment.bank != -230_000 {
		t.Errorf("last %+v, until %d, payment %+v", last, m.untilStatement, m.payment)
	}
}

// The order of the schedule does not matter for what is left to spend.
func TestMonthScheduledRefund(t *testing.T) {
	s := sample()
	for _, v := range []int64{-200_000, 100_000} {
		s.Planned = append(s.Planned, Entry{Date: "2027-01-15", Card: true, Amount: v, Payee: "Box", Category: "Food", Spending: map[string]int64{"Food": v}})
	}
	m, err := s.month(s.Months[1])
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range m.rows {
		if r.estimate {
			t.Errorf("spends %+v", r)
		}
	}
}

// Rounding the shares of the categories keeps to the limit.
func TestMonthLimitShares(t *testing.T) {
	s := sample()
	s.Spending = []string{"Food", "Fuel", "Fun"}
	s.Months[1].Available = map[string]int64{"Food": 100_000, "Fuel": 100_000, "Fun": 0}
	s.Months[1].UntilStatement = ptr(20_010) // 10 are spent
	m, err := s.month(s.Months[1])
	if err != nil {
		t.Fatal(err)
	}
	var early int64
	for _, r := range m.rows {
		if r.estimate && r.date <= m.statement {
			early -= r.card
		}
	}
	if last := m.rows[len(m.rows)-1]; early != 10_010 || last.left["Food"] != 0 || last.left["Fuel"] != 0 {
		t.Errorf("%d until the statement, left %v", early, last.left)
	}
}

// The limit holds where no day follows the statement.
func TestMonthStatementAtItsEnd(t *testing.T) {
	s := sample()
	s.StatementDay = 31
	m, err := s.month(s.Months[1])
	if err != nil {
		t.Fatal(err)
	}
	if last := m.rows[len(m.rows)-1]; last.left["Food"] != 70_000 {
		t.Errorf("left %v, want 100 less the 30 up to the statement", last.left)
	}
}

// What is overspent comes off a refund first.
func TestMonthOverspent(t *testing.T) {
	s := sample()
	s.Months[1].Available["Food"] = -50_000
	s.Planned = append(s.Planned, Entry{Date: "2027-01-15", Card: true, Amount: 100_000, Payee: "Box", Category: "Food", Spending: map[string]int64{"Food": 100_000}})
	m, err := s.month(s.Months[1])
	if err != nil {
		t.Fatal(err)
	}
	var spent int64
	for _, r := range m.rows {
		if r.estimate {
			spent -= r.card
		}
	}
	if spent != 50_000 || m.available["Food"] != -50_000 {
		t.Errorf("spends %d of %v", spent, m.available)
	}
}

// Another account may be named like one of the two.
func TestMonthSameName(t *testing.T) {
	s := sample()
	s.Entered = append(s.Entered, Entry{Date: "2027-01-02", Card: true, Amount: 7_000, Transfer: "Giro"})
	m, err := s.month(s.Months[1])
	if err != nil {
		t.Fatal(err)
	}
	if m.cardStart != -197_000 {
		t.Errorf("start %d", m.cardStart)
	}
}

func TestHosts(t *testing.T) {
	s := &server{hosts: []string{"home.example.com"}}
	for host, want := range map[string]bool{"localhost": true, "localhost:8347": true, "127.0.0.1:8347": true, "[::1]:8347": true, "[::1]": true,
		"Home.Example.com": true, "home.example.com:443": true, "evil.example": false, "evil.example:8347": false, "": false} {
		if s.knows(host) != want {
			t.Errorf("%q: %v", host, !want)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "http://evil.example/", nil)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusMisdirectedRequest {
		t.Errorf("status %d", w.Code)
	}
}

// A split whose parts cancel out stays with its account.
func TestRowOfNothing(t *testing.T) {
	s := sample()
	r, _ := s.row(Entry{Date: "2027-01-02", Payee: "Swap"})
	p := page{words: words{"en", s.Currency}}
	if v := p.row(s, month{}, r); v.Via != "Giro" || v.Accounts != "b" {
		t.Errorf("%+v", v)
	}
}

// What another account is to spend of a category is not spent by card.
func TestMonthElsewhere(t *testing.T) {
	s := sample()
	s.Elsewhere = []Entry{{Date: "2027-01-20", Amount: -80_000, Spending: map[string]int64{"Food": -80_000}},
		{Date: "2027-02-20", Amount: -80_000, Spending: map[string]int64{"Food": -80_000}}}
	m, err := s.month(s.Months[1])
	if err != nil {
		t.Fatal(err)
	}
	var spent int64
	for _, r := range m.rows {
		if r.estimate {
			spent -= r.card
		}
	}
	if spent != 20_000 {
		t.Errorf("spends %d", spent)
	}
}

// A part of a split may pay the card.
func TestMonthSplitPayment(t *testing.T) {
	s := sample()
	s.Entered = append(s.Entered, Entry{Date: "2027-01-02", Amount: -30_000, Payee: "Bank", Loan: true, ToCard: -25_000},
		Entry{Date: "2027-01-02", Card: true, Amount: 25_000, Transfer: "Giro", Between: true})
	m, err := s.month(s.Months[1])
	if err != nil {
		t.Fatal(err)
	}
	if m.bankStart != -70_000 || m.cardStart != -215_000 {
		t.Errorf("start %d, %d", m.bankStart, m.cardStart)
	}
}

func TestMonthPayment(t *testing.T) {
	// On the day of the statement, the payment does not lower what is owed.
	s := sample()
	s.Planned[1].Date, s.Planned[1].Amount, s.Planned[1].ToCard = "2027-01-10", -50_000, -50_000
	m, err := s.month(s.Months[1])
	if err != nil {
		t.Fatal(err)
	}
	if m.payment == nil || m.payment.bank != -230_000 {
		t.Errorf("payment %+v", m.payment)
	}
	// A payment entered but not booked follows what is owed, a booked one does not.
	for _, uncleared := range []bool{true, false} {
		s = sample()
		s.Today = "2027-01-10"
		s.Entered = append(s.Entered, Entry{Date: "2027-01-10", Amount: -50_000, Transfer: "Visa", Between: true, ToCard: -50_000, Uncleared: uncleared})
		if m, err = s.month(s.Months[1]); err != nil {
			t.Fatal(err)
		}
		want := int64(-50_000)
		if uncleared {
			want = -280_000 // 250 before it, and 30 of the 100 for food
		}
		if m.payment == nil || m.payment.bank != want {
			t.Errorf("uncleared %v: payment %+v", uncleared, m.payment)
		}
	}
	// Nothing owed, nothing paid.
	s = sample()
	s.Card.Balance = 500_000
	if m, err = s.month(s.Months[1]); err != nil {
		t.Fatal(err)
	}
	if m.payment != nil {
		t.Errorf("payment %+v", m.payment)
	}
	for _, r := range m.rows {
		if r.kind == kindStatement {
			t.Errorf("row %+v", r)
		}
	}
}

func TestMonthWithoutLimit(t *testing.T) {
	s := sample()
	s.StatementDay, s.Months[1].UntilStatement = 0, nil
	m, err := s.month(s.Months[1])
	if err != nil {
		t.Fatal(err)
	}
	if m.untilStatement != 0 || m.payment == nil || m.payment.bank != -1_000 {
		t.Errorf("%d, %+v", m.untilStatement, m.payment)
	}
	if last := m.rows[len(m.rows)-1]; last.left["Food"] != 0 {
		t.Errorf("left %v", last.left)
	}
}

func TestShare(t *testing.T) {
	for _, c := range []struct {
		digits        int
		v, a, b, want int64
	}{
		{2, 100, 1, 3, 30}, {2, 100, 2, 3, 70}, {2, 150, 1, 10, 20}, {2, 0, 1, 3, 0}, {2, 8, 2, 3, 8},
		{2, 5_000_000_000, 2_000_000_000, 5_000_000_000, 2_000_000_000},
		{3, 8, 1, 3, 3}, {0, 10_000, 1, 3, 3_000},
	} {
		if got := (Currency{Digits: c.digits}).share(c.v, c.a, c.b); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
}

func TestMoney(t *testing.T) {
	for _, c := range []struct {
		w    words
		v    int64
		plus bool
		want string
	}{
		{words{"de", Currency{"EUR", "€", 2}}, -1_234_567_890, false, "−1.234.567,89 €"},
		{words{"en", Currency{"EUR", "€", 2}}, 1_234_500, true, "+€1,234.50"},
		{words{"en", Currency{"JPY", "¥", 0}}, 999_000, false, "¥999"},
		{words{"de", Currency{"KWD", "", 3}}, 5, false, "0,005 KWD"},
	} {
		got := strings.NewReplacer(`<span class="cur">`, "", "</span>", "", "\u00a0", " ").Replace(string(c.w.money(c.v, c.plus)))
		if got != c.want {
			t.Errorf("%d: %q, want %q", c.v, got, c.want)
		}
	}
}

func TestTexts(t *testing.T) {
	for key := range text["en"] {
		if _, ok := text["de"][key]; !ok {
			t.Errorf("no German %q", key)
		}
	}
	if len(text["en"]) != len(text["de"]) {
		t.Error("German has other texts than English")
	}
}

func get(h http.Handler, path string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Host = "localhost:8347"
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestHandler(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web.json")
	h := Handler(path, "/ynab/", "home.example.com")
	if w := get(h, "/ynab/"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "No data yet") {
		t.Errorf("without data: %d %s", w.Code, w.Body)
	}
	save := func(s *Snapshot) {
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	save(sample())

	for _, c := range []struct {
		path, language, cookie string
		status                 int
		want                   string
	}{
		{"/ynab/", "de-DE,de;q=0.9,en;q=0.8", "", 200, `<html lang="de">`},
		{"/ynab/", "fr, de;q=0.3, en;q=0.7", "", 200, `<html lang="en">`},
		{"/ynab/", "fr", "", 200, `<html lang="en">`},
		{"/ynab/", "de", "ynab_lang=en; ynab_theme=dark", 200, `<html lang="en" data-theme="dark">`},
		{"/ynab/", "de", "ynab_lang=xx; ynab_theme=x", 200, `<html lang="de">`},
		{"/ynab/2027-01/", "de", "", 200, "<h1>Januar 2027</h1>"},
		{"/ynab/2027-01/", "en", "", 200, "&lt;b&gt;Shop&lt;/b&gt;"},
		{"/ynab/2027-01/", "en", "", 200, "Visa statement"},
		{"/ynab/2027-01/", "en", "", 200, `data-a="card" data-k="bc"`},
		{"/ynab/2026-12/", "en", "", 200, "<h1>December 2026</h1>"},
		{"/ynab/2027-02/", "de", "", 404, "Diese Seite gibt es nicht."},
		{"/", "en", "", 404, ""},
		{"/ynabx/", "en", "", 404, ""},
		{"/ynab/style.css", "", "", 200, "color-scheme"},
		{"/ynab/page.html", "", "", 404, ""},
	} {
		w := get(h, c.path, "Accept-Language", c.language, "Cookie", c.cookie)
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s %q %q: %d, want %d with %q", c.path, c.language, c.cookie, w.Code, c.status, c.want)
		}
		if strings.Contains(w.Body.String(), "match:") {
			t.Errorf("%s shows the words for the sync", c.path)
		}
	}
	for p, want := range map[string]string{"/ynab": "/ynab/", "/ynab/2027-01": "/ynab/2027-01/",
		"/ynab/2027-01/?lang=de": "/ynab/2027-01/", "/ynab/?theme=light": "/ynab/"} {
		w := get(h, p)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Errorf("%s: %d %s", p, w.Code, w.Header().Get("Location"))
		}
		if strings.Contains(p, "?") != (w.Header().Get("Set-Cookie") != "") {
			t.Errorf("%s: cookie %q", p, w.Header().Get("Set-Cookie"))
		}
	}

	// A snapshot written anew shows at once; a broken one tells.
	s := sample()
	s.Months = s.Months[:1]
	save(s)
	if w := get(h, "/ynab/2027-01/"); w.Code != http.StatusNotFound {
		t.Errorf("old data: %d", w.Code)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := get(h, "/ynab/"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("broken data: %d", w.Code)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/ynab/", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", w.Code)
	}
}
