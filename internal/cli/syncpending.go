package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/mittwald/cli-kit/notice"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// What bookings do to the estimates of an account is decided after they are
// imported, and made then. So that a run stopped in between is finished by
// the next one, a file keeps, from before the bookings are imported until
// the estimates are changed, what that takes: the bookings, the estimates as
// they were and their periods. The next run looks for the bookings: where
// they were imported, it works out the changes from what YNAB made of them
// and makes those to estimates still as they were; where not, it drops the
// file, and does it all anew when it imports the bookings.

// pending is what a run left for an account.
type pending struct {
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

type pendingPeriods struct {
	StatementDay  int    `json:"statement_day"`
	LastStatement string `json:"last_statement"`
	NextStatement string `json:"next_statement"`
	Until         string `json:"until"`
	Days          int    `json:"days"`
	SettleDays    int    `json:"settle_days"`
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// pendingPath is the file of the pending changes of an account.
func (r *syncRun) pendingPath(acc ynab.Account) (string, error) {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".local", "state")
	}
	// The id of an account is unique in all plans, however the plan is named.
	name := "sync-pending-" + unsafeName.ReplaceAllString(acc.ID, "_") + ".json"
	return filepath.Join(dir, appName, name), nil
}

// savePending keeps what it takes to finish the changes to the estimates of
// the account after importing bookings; names are the payee names of each.
func (r *syncRun) savePending(acc ynab.Account, bookings []ynab.SaveTransaction, names [][]string,
	existing, estimates []ynab.TransactionDetail, p periods) error {
	path, err := r.pendingPath(acc)
	if err != nil {
		return err
	}
	pd := pending{Since: earliest(bookings), Names: map[string][]string{}, Estimates: estimates,
		Rules: r.m, Periods: pendingPeriods{StatementDay: p.statementDay, LastStatement: p.lastStatement,
			NextStatement: p.nextStatement, Until: p.until, Days: p.days, SettleDays: p.settleDays}}
	for i, b := range bookings {
		id, _ := b.ImportID.Get()
		pd.ImportIDs = append(pd.ImportIDs, id)
		pd.Names[id] = names[i]
	}
	for _, e := range existing {
		pd.Before = append(pd.Before, e.ID)
		if isReserved(e) {
			if pd.Reserved == nil {
				pd.Reserved = map[string]reservedHold{}
			}
			pd.Reserved[e.ID] = reservedHold{CategoryID: str(e.CategoryID), Parts: splitParts(e)}
		}
	}
	data, err := json.Marshal(pd)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// Written whole or not at all: a run stopped while writing leaves the
	// file of before.
	f, err := os.CreateTemp(filepath.Dir(path), ".sync-pending-*")
	if err != nil {
		return fmt.Errorf("keep the changes to the estimates: %w", err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("keep the changes to the estimates: %w", err)
	}
	return nil
}

func (r *syncRun) clearPending(acc ynab.Account) {
	path, err := r.pendingPath(acc)
	if err != nil {
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		notice.Warnf("remove %s: %v", path, err)
	}
}

// finishPending finishes what an earlier run left for an account, where it
// imported the bookings: the changes to the estimates, worked out from the
// bookings as YNAB holds them, to estimates that still have the amount
// they had.
func (r *syncRun) finishPending(acc ynab.Account) error {
	path, err := r.pendingPath(acc)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var pd pending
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
