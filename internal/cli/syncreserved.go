package cli

import (
	"sort"
	"strconv"
	"strings"

	"github.com/dgrieser/ynab-cli/internal/bankcsv"
	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// reservedMemo starts the memo of a transaction sync entered for a card
// booking the bank has only reserved so far (vorgemerkt); "" where
// reservations are left out.
func (r *syncRun) reservedMemo() string { return r.m.ReservedMemo }

// isReserved tells whether sync entered e for a reservation of the bank, its
// memo starting with memo, and it is not booked yet; split into categories or
// not.
func isReserved(e ynab.TransactionDetail, memo string) bool {
	return memo != "" && !e.Deleted && e.ImportID == nil && e.MatchedTransactionID == nil &&
		e.Cleared == "uncleared" && strings.HasPrefix(str(e.Memo), memo)
}

// reservedResult is what syncReserved did: the transactions it entered,
// those that hold a reservation already, and those it deleted.
type reservedResult struct {
	added, kept, dropped []ynab.TransactionDetail
}

// syncReserved enters what the bank has only reserved as uncleared
// transactions without import id: once the bank books it, YNAB matches the
// booking to it, and the category given to it stays. A reservation the user
// entered already is left to that transaction. Where the fetch lists every
// reservation of the account (complete), it deletes those sync entered that
// the bank no longer lists and no booking took (taken): the bank dropped the
// reservation. Only those dated within the fetch are deleted, as the bank may
// list no older ones.
func (r *syncRun) syncReserved(acc ynab.Account, reserved []bankcsv.Booking, complete bool,
	existing []ynab.TransactionDetail, rules []aliasRule, taken func(string) bool) (reservedResult, error) {
	var res reservedResult
	o, m := r.o, r.m
	memo := r.reservedMemo()
	reservedBy := func(e ynab.TransactionDetail) bool { return isReserved(e, memo) }
	sort.SliceStable(reserved, func(i, j int) bool { return reserved[i].Date < reserved[j].Date })
	used := map[string]bool{}
	find := func(b bankcsv.Booking, ok func(ynab.TransactionDetail) bool, days int) *ynab.TransactionDetail {
		for i, e := range existing {
			if ok(e) && !used[e.ID] && !taken(e.ID) && e.Amount == b.Amount && dayGap(e.Date, b.Date) <= days {
				return &existing[i]
			}
		}
		return nil
	}
	var create []ynab.SaveTransaction
	for _, b := range reserved {
		if e := find(b, reservedBy, o.MatchDays); e != nil {
			used[e.ID] = true
			res.kept = append(res.kept, *e)
			continue
		}
		// Entered by hand, split or not: YNAB matches the booking to that
		// where it is uncleared, and sync pairs it where it is cleared. An
		// estimate stands for spending to come, not for this purchase.
		held := func(e ynab.TransactionDetail) bool {
			return !e.Deleted && e.ImportID == nil && e.MatchedTransactionID == nil && e.Cleared == "uncleared" &&
				!m.isEstimate(e)
		}
		e := find(b, held, o.Planned.ExactDays)
		if e == nil {
			e = find(b, handCleared, o.MatchDays)
		}
		if e != nil {
			used[e.ID] = true
			res.kept = append(res.kept, *e)
			continue
		}
		if r.from != "" && b.Date < r.from {
			continue // before --since: matched above, not entered
		}
		tx := importTransaction(acc.ID, "", b, o.Approved, r.payees)
		tx.ImportID = ynab.Nullable[string]{}
		tx.Cleared = new("uncleared")
		tx.Memo = ynab.Value(bankcsv.Truncate(memo+b.Memo, maxMemo))
		if payee := aliasFor(rules, b.Payee); payee != "" {
			tx = withPayee(tx, payee, r.payees)
		}
		if cat, tooFar := m.lastCategory(m.aliases(existing, b.Payee, r.payeeName(tx)), b.Amount, existing); cat != "" {
			tx.CategoryID = ynab.Value(cat)
		} else if tooFar {
			tx.CategoryID = ynab.Null[string]()
		}
		create = append(create, tx)
	}
	{
		labels := make([]string, len(create))
		for i, tx := range create {
			labels[i] = bookingLabel(tx, r.payeeName(tx))
		}
		ok, err := r.checklist("Enter these reservations of the bank, uncleared?", labels)
		if err != nil {
			return res, err
		}
		kept := create[:0]
		for i, tx := range create {
			if ok[i] {
				kept = append(kept, tx)
			}
		}
		create = kept
	}
	if len(create) > 0 {
		var created ynab.SaveTransactionsResult
		ok, err := r.write(func() error {
			var err error
			created, err = r.c.CreateTransactions(r.a.ctx, r.plan, ynab.PostTransactionsWrapper{Transactions: create})
			return err
		})
		if err != nil {
			return res, err
		}
		if ok {
			var clear []string
			for i, id := range createdIDs(create, created.Transactions) {
				if create[i].CategoryID.IsNull() && id != "" {
					clear = append(clear, id)
				}
			}
			r.clearCategories(created.Transactions, clear)
			res.added = created.Transactions
		} else {
			for i, tx := range create {
				res.added = append(res.added, ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{
					ID: "reserved:" + strconv.Itoa(i), Date: *tx.Date, Amount: *tx.Amount, Cleared: "uncleared"}})
			}
		}
		for _, tx := range create {
			r.note(acc.Name, *tx.Date, r.payeeName(tx), "reserved by the bank, entered uncleared", 0, *tx.Amount)
		}
	}
	for _, e := range existing {
		if !complete || !isReserved(e, memo) || used[e.ID] || taken(e.ID) || e.Date < max(r.f.Since, r.from) ||
			(r.f.Until != "" && e.Date > r.f.Until) {
			continue
		}
		if ok, err := r.approve(styled("", pText("Delete the reservation the bank dropped:  ")) + txLabel(e)); err != nil {
			return res, err
		} else if !ok {
			continue
		}
		if _, err := r.write(func() error { _, err := r.c.DeleteTransaction(r.a.ctx, r.plan, e.ID); return err }); err != nil {
			return res, err
		}
		r.note(acc.Name, e.Date, str(e.PayeeName), "reservation the bank dropped", e.Amount, 0)
		res.dropped = append(res.dropped, e)
	}
	return res, nil
}

// spendPart is a part of a split transaction: what it spends in a category.
type spendPart struct {
	Amount     int64  `json:"amount"`
	CategoryID string `json:"category_id"`
}

// splitParts are the parts of a split transaction; none for one not split.
func splitParts(e ynab.TransactionDetail) []spendPart {
	var ps []spendPart
	for _, st := range e.Subtransactions {
		if !st.Deleted {
			ps = append(ps, spendPart{Amount: st.Amount, CategoryID: str(st.CategoryID)})
		}
	}
	return ps
}
