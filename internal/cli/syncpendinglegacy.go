package cli

import (
	"encoding/json"
	"fmt"

	"github.com/mittwald/cli-kit/notice"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// legacyPending is what a run of an earlier version left for an account.
type legacyPending struct {
	Since     string   `json:"since"`
	ImportIDs []string `json:"import_ids"`
	// Names are the payee names of each booking, by import id.
	Names map[string][]string `json:"names"`
	// Before are the ids of the transactions of the account before the
	// import: those a booking was matched to.
	Before []string `json:"before"`
	// Reserved are the reservations sync entered among those: a booking
	// matched to one is new spending all the same, in its categories.
	Reserved  map[string]reservedHold  `json:"reserved,omitempty"`
	Estimates []ynab.TransactionDetail `json:"estimates"`
	Rules     matchRules               `json:"rules"`
	Periods   pendingPeriods           `json:"periods"`
}

// reservedHold is a reservation sync entered: its category, or the parts it
// was split into.
type reservedHold struct {
	CategoryID string      `json:"category_id,omitempty"`
	Parts      []spendPart `json:"parts,omitempty"`
}

// finishLegacyPending finishes what a run of an earlier version left: it
// imported the bookings with import ids, and YNAB matched them.
func (r *syncRun) finishLegacyPending(acc ynab.Account, path string, data []byte) error {
	var pd legacyPending
	if err := json.Unmarshal(data, &pd); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	res, err := r.c.GetTransactionsByAccount(r.a.ctx, r.plan, acc.ID, ynab.TransactionFilter{SinceDate: pd.Since})
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, id := range pd.ImportIDs {
		want[id] = true
	}
	before := map[string]bool{}
	for _, id := range pd.Before {
		before[id] = true
	}
	// Bookings matched to a transaction of before book it; the others are
	// new spending.
	imported, booked := false, map[string]bool{}
	var spends []spend
	for _, t := range res.Transactions {
		if t.Deleted || t.ImportID == nil || !want[*t.ImportID] {
			continue
		}
		imported = true
		// Matched to a reservation sync entered: spending in the
		// reservation's category.
		hold, reserved := pd.Reserved[t.ID]
		if !reserved && t.MatchedTransactionID != nil {
			hold, reserved = pd.Reserved[*t.MatchedTransactionID]
		}
		if reserved {
			booked[t.ID] = true
			if t.MatchedTransactionID != nil {
				booked[*t.MatchedTransactionID] = true
			}
			parts := hold.Parts
			if len(parts) == 0 {
				cat := hold.CategoryID
				if cat == "" {
					cat = str(t.CategoryID)
				}
				parts = []spendPart{{Amount: t.Amount, CategoryID: cat}}
			}
			for _, p := range parts {
				spends = append(spends, spend{Date: t.Date, Amount: p.Amount, Payees: pd.Names[*t.ImportID],
					Memo: str(t.Memo), CategoryID: p.CategoryID})
			}
			continue
		}
		if before[t.ID] || t.MatchedTransactionID != nil {
			booked[t.ID] = true
			if t.MatchedTransactionID != nil {
				booked[*t.MatchedTransactionID] = true
			}
			continue
		}
		spends = append(spends, spend{Date: t.Date, Amount: t.Amount, Payees: pd.Names[*t.ImportID], Memo: str(t.Memo),
			CategoryID: str(t.CategoryID)})
	}
	if imported {
		notice.Infof("%s: finishing the changes to estimates an earlier sync left", acc.Name)
		var est []ynab.TransactionDetail
		for _, e := range pd.Estimates {
			if !booked[e.ID] {
				est = append(est, e)
			}
		}
		pp := pd.Periods
		p := periods{statementDay: pp.StatementDay, lastStatement: pp.LastStatement,
			nextStatement: pp.NextStatement, until: pp.Until, days: pp.Days, settleDays: pp.SettleDays}
		byID := map[string]ynab.TransactionDetail{}
		for _, t := range res.Transactions {
			byID[t.ID] = t
		}
		for _, ch := range pd.Rules.useEstimates(spends, est, p) {
			t, ok := byID[ch.Tx.ID]
			if !ok {
				got, err := r.c.GetTransaction(r.a.ctx, r.plan, ch.Tx.ID)
				if ynab.IsNotFound(err) {
					continue
				}
				if err != nil {
					return err
				}
				t = got.Transaction
			}
			if t.Deleted || t.Amount != ch.Tx.Amount || t.Date != ch.Tx.Date || str(t.PayeeName) != str(ch.Tx.PayeeName) ||
				str(t.CategoryID) != str(ch.Tx.CategoryID) || !pd.Rules.isEstimate(t) || t.TransferAccountID != nil {
				continue // changed since: leave it
			}
			if err := r.applyEstimate(acc.Name, t, ch.Amount, "estimate "+ch.Reason+", from an earlier sync"); err != nil {
				return err
			}
			r.changed(acc.ID, t, ch.Tx.Amount, ch.Amount)
		}
	}
	if !r.a.dryRun {
		r.clearPending(acc)
	}
	return nil
}
