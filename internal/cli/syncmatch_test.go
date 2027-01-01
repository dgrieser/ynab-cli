package cli

import (
	"testing"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// TestPairScheduledSuccessive: bookings of one schedule take one occurrence
// after another.
func TestPairScheduledSuccessive(t *testing.T) {
	acc := ynab.Account{ID: "a"}
	r := &syncRun{o: defaultSyncSettings(), m: defaultSyncSettings().rules(), sched: []ynab.ScheduledTransactionDetail{{
		ID: "s", DateFirst: "2026-12-01", DateNext: "2026-12-01", Frequency: "weekly", Amount: -500, AccountID: "a",
		PayeeName: new("Kiosk")}}, schedOK: true}
	bookings := []ynab.SaveTransaction{booking("2026-12-08", -500), booking("2026-12-01", -500), booking("2026-12-15", -500)}
	names := [][]string{{"Kiosk"}, {"Kiosk"}, {"Kiosk"}}
	due := r.pairScheduled(acc, bookings, names, nil, false)
	want := map[int]string{1: "2026-12-01", 0: "2026-12-08", 2: "2026-12-15"}
	for i, date := range want {
		if due[i] == nil || due[i].date != date {
			t.Errorf("booking %d: %+v, want %s", i, due[i], date)
		}
	}
	// A schedule of one occurrence takes one booking.
	r.sched[0].Frequency = "never"
	if due := r.pairScheduled(acc, bookings, names, nil, false); len(due) != 1 || due[1] == nil {
		t.Errorf("once: %+v", due)
	}
}

// TestPairScheduledInboundPayment: on a card, a booking into it stands for
// the payment another account scheduled into the card, of another amount
// within planned.payment_tolerance; elsewhere, or too far off, it does not.
func TestPairScheduledInboundPayment(t *testing.T) {
	card := ynab.Account{ID: "card"}
	r := &syncRun{o: defaultSyncSettings(), m: defaultSyncSettings().rules(), sched: []ynab.ScheduledTransactionDetail{{
		ID: "pay", DateFirst: "2026-12-17", DateNext: "2026-12-17", Frequency: "never", Amount: -1421400, AccountID: "giro",
		TransferAccountID: new("card"), PayeeName: new("Transfer : Card")}}, schedOK: true,
		payees: []ynab.Payee{{ID: "to-giro", Name: "Transfer : Giro", TransferAccountID: new("giro")}}}
	bookings := []ynab.SaveTransaction{booking("2026-12-16", 1490340)}
	names := [][]string{{"LASTSCHRIFT"}}
	due := r.pairScheduled(card, bookings, names, nil, true)
	if due[0] == nil || !due[0].inbound || due[0].s.ID != "pay" || due[0].amount(1490340) != -1490340 {
		t.Fatalf("card: %+v", due[0])
	}
	if due := r.pairScheduled(card, bookings, names, nil, false); len(due) != 0 {
		t.Errorf("not a card: %+v", due)
	}
	if due := r.pairScheduled(card, []ynab.SaveTransaction{booking("2026-12-16", 3000000)}, names, nil, true); len(due) != 0 {
		t.Errorf("beyond the tolerance: %+v", due)
	}
	if due := r.pairScheduled(card, []ynab.SaveTransaction{booking("2026-12-16", -1490340)}, names, nil, true); len(due) != 0 {
		t.Errorf("a spend: %+v", due)
	}
	r.payees = nil
	if due := r.pairScheduled(card, bookings, names, nil, true); len(due) != 0 {
		t.Errorf("no transfer payee: %+v", due)
	}
}

// TestPairPlannedChronological: bookings of one amount take the open
// transactions of it in the order of their dates.
func TestPairPlannedChronological(t *testing.T) {
	existing := []ynab.TransactionDetail{planned("dec5", "2026-12-05", "A", -1000, "", ""), planned("nov25", "2026-11-25", "B", -1000, "", "")}
	got := testRules.pairPlanned([]ynab.SaveTransaction{booking("2026-12-10", -1000), booking("2026-12-01", -1000)},
		[][]string{{"X"}, {"Y"}}, existing, 5, false, false)
	pairs := map[int]string{}
	for _, adj := range got {
		pairs[adj.Booking] = adj.Tx.ID
	}
	if pairs[1] != "nov25" || pairs[0] != "dec5" {
		t.Errorf("pairs = %v", pairs)
	}
}

// TestLastCategory: a new transaction takes the category of the payee's
// latest one, unless its amount is far off those of the payee there.
func TestLastCategory(t *testing.T) {
	m := defaultSyncSettings().rules()
	tx := func(date string, amount int64, payee, cat string) ynab.TransactionDetail {
		return ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{Date: date, Amount: amount, CategoryID: new(cat)},
			PayeeName: new(payee)}
	}
	existing := []ynab.TransactionDetail{
		tx("2026-12-01", -90000, "PayPal (Europe)", "food"),
		tx("2026-12-28", -6990, "PayPal (Europe)", "ink"),
		tx("2026-12-10", -90000, "Kaufland", "food"),
		tx("2026-12-20", -80, "Kaufland", "food"),
	}
	for _, c := range []struct {
		payee  string
		amount int64
		cat    string
		tooFar bool
	}{
		{"PayPal", 100000, "", true}, // a present, not a refund of ink
		{"PayPal", -90000, "", true},
		{"PayPal", -7190, "ink", false},
		{"PayPal", -20970, "ink", false},
		{"PayPal", 6990, "ink", false}, // a refund
		{"PayPal", 7000, "", true},
		{"Kaufland", -150000, "food", false}, // the largest counts, not the latest
		{"Kaufland", -80, "food", false},
		{"Unknown", -5000, "", false},
	} {
		if cat, tooFar := m.lastCategory([]string{c.payee}, c.amount, existing); cat != c.cat || tooFar != c.tooFar {
			t.Errorf("%s %d: %q, %v, want %q, %v", c.payee, c.amount, cat, tooFar, c.cat, c.tooFar)
		}
	}
	// 0 is no limit, for each of the two.
	m.MaxFactor = 0
	if cat, tooFar := m.lastCategory([]string{"PayPal"}, -900000, existing); cat != "ink" || tooFar {
		t.Errorf("no limit: %q, %v", cat, tooFar)
	}
	if _, tooFar := m.lastCategory([]string{"PayPal"}, 100000, existing); !tooFar {
		t.Error("a refund is not limited")
	}
	m.RefundFactor = 0
	if cat, tooFar := m.lastCategory([]string{"PayPal"}, 100000, existing); cat != "ink" || tooFar {
		t.Errorf("no limit of refunds: %q, %v", cat, tooFar)
	}
}
