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
