package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// TestSpendingFloor: the least a running statement is planned at is the
// average or median of the statements before, without transfers, and of
// those only the account is old enough for.
func TestSpendingFloor(t *testing.T) {
	acc := ynab.Account{ID: "card"}
	tx := func(date string, amount int64) ynab.TransactionDetail {
		return ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{Date: date, Amount: amount}}
	}
	pay := tx("2026-11-20", 1_400_000)
	pay.TransferAccountID = new("checking")
	split := tx("2026-11-12", -1_000_000)
	split.Subtransactions = []ynab.SubTransaction{{Amount: -100_000}, {Amount: -900_000, TransferAccountID: new("checking")}}
	history := []ynab.TransactionDetail{
		split,
		tx("2026-09-01", -5_000),
		tx("2026-09-20", -1_350_000),
		tx("2026-10-20", -1_000_000), tx("2026-11-05", -400_000),
		tx("2026-11-11", -1_200_000), pay,
		tx("2026-12-11", -130_000), // the running statement
		{TransactionSummary: ynab.TransactionSummary{Date: "2026-11-30", Amount: -400_000, Cleared: "uncleared"}}, // an estimate
	}
	for _, c := range []struct {
		kind   string
		months int
		want   int64
		n      int
	}{
		{estimateAverage, 3, 1_350_000, 3}, // 1300 (a split's transfer left out), 1400, 1350
		{estimateMedian, 3, 1_350_000, 3},
		{estimateAverage, 2, 1_350_000, 2},
		{estimateAverage, 12, 1_350_000, 3}, // the account is younger
		{"", 3, 0, 0},
	} {
		r := &syncRun{history: map[string][]ynab.TransactionDetail{"card": history}}
		r.o.Cards.EstimateMinimum, r.o.Cards.EstimateMonths = c.kind, c.months
		got, n, err := r.spendingFloor(acc, "2026-12-10", 10, nil, "2027-01-01")
		if err != nil || got != c.want || n != c.n {
			t.Errorf("%s %d: got %d of %d, %v; want %d of %d", c.kind, c.months, got, n, err, c.want, c.n)
		}
	}
}

// TestDueDate: the payment of a statement lies so many days after it, or
// on the first day of the month day after it.
func TestDueDate(t *testing.T) {
	for _, c := range []struct {
		end         string
		offset, day int
		want        string
	}{
		{"2026-12-10", 6, 0, "2026-12-16"},
		{"2026-12-10", 0, 16, "2026-12-16"},
		{"2026-12-10", 0, 5, "2027-01-05"},
		{"2026-12-10", 0, 10, "2027-01-10"},
		{"2027-01-31", 0, 30, "2027-02-28"},
		{"2026-12-10", 0, 0, ""},
	} {
		d, ok := dueDate(c.end, c.offset, c.day)
		got := ""
		if ok {
			got = d.Format(time.DateOnly)
		}
		if got != c.want {
			t.Errorf("dueDate(%s, %d, %d) = %q, want %q", c.end, c.offset, c.day, got, c.want)
		}
	}
}

// TestStyled: a styled line keeps its parts, reads plain without them, and
// leaves out empty parts.
func TestStyled(t *testing.T) {
	s := styled("  ", pDate("2026-12-07"), pPayee(""), pPayee("Kaufland"), pAmount(-11_140))
	if got := plain(s); got != "2026-12-07  Kaufland  -11.14" {
		t.Errorf("plain = %q", got)
	}
	ps := parts(s)
	if len(ps) != 5 || ps[0].role != roleDate || ps[2].role != rolePayee || ps[4].role != roleAmount {
		t.Errorf("parts = %+v", ps)
	}
	if roleAmount.style("-1.00") == roleAmount.style("1.00") || roleAmount.style("0.00") != "" {
		t.Error("amounts are not colored by sign")
	}
	if plain("no parts") != "no parts" {
		t.Error("plain changed a line without parts")
	}
}

// TestSetupCardDates: setup asks the payment as days after the statement or
// as a day of the month, and the least an estimate is planned at.
func TestSetupCardDates(t *testing.T) {
	old := now
	now = func() time.Time { return time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = old })
	var out strings.Builder
	cfg := defaultSyncSettings()
	cfg.Cards.PaymentOffsetDays = 6
	// view 2: day of the month, the 16th (11th to 31st, then 1st to 4th); median of 4 statements
	s := &setup{q: newLineAsker(strings.NewReader("2\n6\n3\n4\n"), &out), w: &out, finer: true}
	if err := s.askPaymentDate(&cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.askEstimateMinimum(&cfg); err != nil {
		t.Fatal(err)
	}
	if c := cfg.Cards; c.PaymentDay != 16 || c.PaymentOffsetDays != 0 || c.EstimateMinimum != estimateMedian || c.EstimateMonths != 4 {
		t.Errorf("cards = %+v\n%s", c, out.String())
	}
	if !strings.Contains(out.String(), "16.: statement 10.12., payment 16.12.") {
		t.Errorf("no example:\n%s", out.String())
	}
	if err := cfg.check(); err != nil {
		t.Error(err)
	}
	// Enter keeps both.
	s.q = newLineAsker(strings.NewReader("\n\n\n\n"), &out)
	if err := s.askPaymentDate(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Cards.PaymentDay != 16 {
		t.Errorf("payment day = %d", cfg.Cards.PaymentDay)
	}
}

// TestPaymentGap: the most days from a statement to the payment day after
// it, short months included.
func TestPaymentGap(t *testing.T) {
	for _, c := range []struct{ stmt, day, want int }{
		{10, 16, 6}, {10, 4, 25}, {10, 9, 30}, {30, 31, 31}, {31, 5, 5},
	} {
		if got := paymentGap(c.stmt, c.day); got != c.want {
			t.Errorf("paymentGap(%d, %d) = %d, want %d", c.stmt, c.day, got, c.want)
		}
	}
}
