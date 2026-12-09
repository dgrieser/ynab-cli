package cli

import (
	"strings"

	"github.com/mittwald/cli-kit/notice"

	"github.com/dgrieser/ynab-cli/internal/bankcsv"
	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// syncPlain imports the bookings of one account as an import of a file
// does, and leaves all the rest to YNAB: matching them to what was entered,
// the payees by their rename rules, the categories. Reservations are left
// out. Bookings up to the newest one YNAB holds from elsewhere, YNAB's bank
// link or an earlier sync by rules, are left out as well: YNAB would take
// them for new ones.
func (r *syncRun) syncPlain(acc ynab.Account, fa fetchedAccount) ([]ynab.TransactionDetail, error) {
	a := r.a
	var bookings []bankcsv.Booking
	for _, b := range fa.Bookings {
		if !b.Reserved {
			bookings = append(bookings, b)
		}
	}
	if len(bookings) == 0 {
		notice.Infof("%s: no bookings", acc.Name)
		return nil, nil
	}
	first := bookings[0].Date
	for _, b := range bookings {
		first = min(first, b.Date)
	}
	res, err := r.c.GetTransactionsByAccount(a.ctx, r.plan, acc.ID, ynab.TransactionFilter{SinceDate: first})
	if err != nil {
		return nil, err
	}
	// An import from elsewhere: one with an import id not of this sync, or
	// a transaction matched to one. A transaction matched to an import of
	// this sync is not from elsewhere.
	byID := map[string]ynab.TransactionDetail{}
	for _, e := range res.Transactions {
		byID[e.ID] = e
	}
	foreign := func(id *string) bool { return id != nil && !strings.HasPrefix(*id, r.prefix+":") }
	newest := ""
	for _, e := range res.Transactions {
		if e.Deleted {
			continue
		}
		from := foreign(e.ImportID)
		if e.ImportID == nil && e.MatchedTransactionID != nil {
			o, ok := byID[*e.MatchedTransactionID]
			if !ok {
				// The import side may be left out of the list.
				got, err := r.c.GetTransaction(a.ctx, r.plan, *e.MatchedTransactionID)
				switch {
				case ynab.IsNotFound(err):
				case err != nil:
					return nil, err
				default:
					o, ok = got.Transaction, true
				}
			}
			// Unknown: taken for an import from elsewhere, rather than
			// imported twice.
			from = !ok || o.ImportID == nil || foreign(o.ImportID)
		}
		if from {
			newest = max(newest, e.Date)
		}
	}
	links, err := r.loadLinks(acc)
	if err != nil {
		return nil, err
	}
	for _, ids := range links {
		for _, id := range ids {
			if parts := strings.Split(id, ":"); len(parts) > 2 && isDate(parts[2]) {
				newest = max(newest, parts[2])
			}
		}
	}
	from := r.from
	if newest != "" && addDays(newest, 1) > from {
		from = addDays(newest, 1)
		notice.Infof("%s: bookings from %s on: YNAB holds those before from elsewhere", acc.Name, from)
	}
	// No payees of YNAB are looked up: YNAB applies its rename rules to
	// the bank's names.
	txs := importTransactions(r.prefix, acc.ID, [][]bankcsv.Booking{bookings}, from, r.o.Approved, nil)
	if len(txs) == 0 {
		notice.Infof("%s: nothing new", acc.Name)
		return nil, nil
	}
	var created ynab.SaveTransactionsResult
	ok, err := r.write(func() error {
		var err error
		created, err = r.c.CreateTransactions(a.ctx, r.plan, ynab.PostTransactionsWrapper{Transactions: txs})
		return err
	})
	if err != nil || !ok {
		return nil, err
	}
	n, matched, shown := importSummary(txs, created.Transactions)
	notice.Infof("%s: %d new, %d of them matched by YNAB, %d already imported", acc.Name, n, matched,
		len(created.DuplicateImportIDs))
	return shown, nil
}
