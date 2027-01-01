package cli

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

func inferTx(date string, amount int64, payee, category string) ynab.TransactionDetail {
	return ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{Date: date, Amount: amount, Cleared: "cleared",
		Approved: true, PayeeID: new(payee), CategoryID: new(category)}, PayeeName: new(payee)}
}

func inferPayment(date string) ynab.TransactionDetail {
	return ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{Date: date, Amount: 1000, Cleared: "cleared", TransferAccountID: new("giro")}}
}

// TestSuggestPlanned: days and percent come from the monthly bookings of a
// schedule, around the turn of a month too, and leave out what is no booking
// of it.
func TestSuggestPlanned(t *testing.T) {
	monthly := func(payee, date string, amount int64) ynab.ScheduledTransactionDetail {
		return ynab.ScheduledTransactionDetail{AccountID: "a", Frequency: "monthly", DateNext: date, Amount: amount, PayeeID: new(payee)}
	}
	h := accountHistory{account: ynab.Account{ID: "a"}, scheduled: []ynab.ScheduledTransactionDetail{
		monthly("power", "2027-01-01", -10000), monthly("twice", "2027-01-15", -500), monthly("twice", "2027-01-20", -500)}}
	for m := 7; m <= 11; m++ {
		h.txs = append(h.txs, inferTx(fmt.Sprintf("2026-%02d-24", m), -14000, "power", "home"))
	}
	h.txs = append(h.txs, inferTx("2026-09-15", -90000, "power", "home"), inferTx("2026-09-01", -500, "twice", "home"))
	days, pct := suggestPlanned(map[string]accountHistory{"A": h})
	if !days.found || days.value != 8 || !pct.found || pct.value != 40 {
		t.Errorf("days %+v, percent %+v", days, pct)
	}
	for fresh, want := range map[bool]int{true: 8, false: 5} {
		var out bytes.Buffer
		s := &setup{w: &out, fresh: fresh}
		if got := s.suggest(days, 5); got != want || !strings.Contains(out.String(), "9 of 10") {
			t.Errorf("first setup %v: %d, %s", fresh, got, out.String())
		}
	}
	h.txs = h.txs[:4]
	if days, _ := suggestPlanned(map[string]accountHistory{"A": h}); days.found {
		t.Errorf("too few: %+v", days)
	}
}

func TestSuggestFactor(t *testing.T) {
	var h accountHistory
	for i := 0; i < 30; i++ {
		amount := int64(-1000)
		if i == 29 || i == 28 {
			amount = -4500
		}
		h.txs = append(h.txs, inferTx(fmt.Sprintf("2026-11-%02d", i+1), amount, "shop", "food"))
	}
	// one of 29 at 4.5 times is no habit
	if g := suggestFactor(map[string]accountHistory{"A": h}); !g.found || g.value != 3 {
		t.Errorf("one outlier: %+v", g)
	}
	for _, p := range []string{"b", "c", "d"} {
		h.txs = append(h.txs, inferTx("2026-11-01", -1000, p, "food"), inferTx("2026-11-02", -4500, p, "food"))
	}
	if g := suggestFactor(map[string]accountHistory{"A": h}); g.value != 5 {
		t.Errorf("a habit: %+v", g)
	}
}

func TestSuggestOffset(t *testing.T) {
	for _, c := range []struct {
		dates []string
		day   int
		want  suggestion
	}{
		{[]string{"2026-11-18", "2026-12-17"}, 10, suggestion{found: true, value: 7}},
		{[]string{"2026-12-05", "2027-01-04"}, 28, suggestion{found: true, value: 7}},
		{[]string{"2026-11-18", "2026-12-28"}, 10, suggestion{}}, // no rhythm
		{[]string{"2026-11-18"}, 10, suggestion{}},
	} {
		if g := suggestOffset(c.dates, c.day); g.found != c.want.found || g.value != c.want.value {
			t.Errorf("%v after %d: %+v, want %+v", c.dates, c.day, g, c.want)
		}
	}
}

// TestCardMatchingSuggests: with Enter only, a card gets the payment day and
// the paying account of its past payments; what was set before stays.
func TestCardMatchingSuggests(t *testing.T) {
	h := accountHistory{account: ynab.Account{ID: "card", Name: "Card"}, txs: []ynab.TransactionDetail{inferPayment("2026-11-18"), inferPayment("2026-12-17")}}
	ask := func(cfg syncSettings, fresh bool) syncSettings {
		var out bytes.Buffer
		a := &app{}
		a.cache.accounts = []ynab.Account{{ID: "card", Name: "Card"}, {ID: "giro", Name: "Giro"}, {ID: "cash", Name: "Cash"}}
		s := &setup{a: a, w: &out, fresh: fresh, q: newLineAsker(strings.NewReader(strings.Repeat("\n", 10)), &out)}
		if err := s.cardMatching(&cfg, h); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		return cfg
	}
	if c := ask(defaultSyncSettings(), true).Cards; c.PaymentOffsetDays != 7 || !c.CreatePayments || c.PaymentAccount != "Giro" {
		t.Errorf("cards = %+v", c)
	}
	cfg := defaultSyncSettings()
	cfg.Cards.PaymentOffsetDays, cfg.Cards.PaymentAccount = 3, "Cash"
	if c := ask(cfg, false).Cards; c.PaymentOffsetDays != 3 || c.PaymentAccount != "Cash" {
		t.Errorf("set before: %+v", c)
	}
	// No planned payments, and the account that paid last, are choices too.
	if c := ask(defaultSyncSettings(), false).Cards; c != defaultSyncSettings().Cards {
		t.Errorf("Enter changed %+v", c)
	}
	cfg = defaultSyncSettings()
	cfg.Cards.CreatePayments = true
	if c := ask(cfg, false).Cards; c != cfg.Cards {
		t.Errorf("Enter changed %+v", c)
	}
}

func TestPayPalHistory(t *testing.T) {
	named := inferTx("2026-12-22", -7190, "Nintendo", "fun")
	named.Memo = new("1055 . Nintendo, Ihr Einkauf bei Nintendo")
	hs := map[string]accountHistory{"A": {txs: []ynab.TransactionDetail{named, inferTx("2026-12-30", 100000, "PayPal", "x"), inferTx("2026-12-30", -1, "Lidl", "x")}}}
	if n, shop := paypalHistory(hs); n != 2 || shop != "Nintendo" {
		t.Errorf("%d, %q", n, shop)
	}
}
