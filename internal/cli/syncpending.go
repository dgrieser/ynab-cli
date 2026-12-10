package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mittwald/cli-kit/notice"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// What bookings do to the estimates of an account is worked out before they
// are entered, and done after. So that a run stopped in between is finished
// by the next one, a file keeps, from before the bookings are entered until
// the estimates are changed, what that takes: what the bookings spend, the
// estimates as they were and their periods. The next run uses up the
// estimates by the bookings that were entered, as the links tell, where the
// estimates are still as they were, and drops the file.

// pending is what a run left for an account.
type pending struct {
	Spends []keyedSpend `json:"spends"`
	// Before are the ids of the transactions of the account before the
	// bookings were entered: none of them is one entered.
	Before []string `json:"before"`
	// Adjusted are the reservations the bookings book, by import id of the
	// booking: one cleared is booked.
	Adjusted map[string]string `json:"adjusted,omitempty"`
	// Approved are the amounts a review approved estimates to be changed
	// to, by id of the estimate, where Reviewed: a run that entered fewer
	// bookings may change one less far, not farther or otherwise.
	Approved  map[string]int64         `json:"approved,omitempty"`
	Reviewed  bool                     `json:"reviewed,omitempty"`
	Estimates []ynab.TransactionDetail `json:"estimates"`
	Rules     matchRules               `json:"rules"`
	Periods   pendingPeriods           `json:"periods"`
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
// the account after entering bookings.
func (r *syncRun) savePending(acc ynab.Account, pd pending, p periods) error {
	path, err := r.pendingPath(acc)
	if err != nil {
		return err
	}
	pd.Rules = r.m
	pd.Periods = pendingPeriods{StatementDay: p.statementDay, LastStatement: p.lastStatement,
		NextStatement: p.nextStatement, Until: p.until, Days: p.days, SettleDays: p.settleDays}
	data, err := json.Marshal(pd)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, data, 0o600); err != nil {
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

// finishPending finishes what an earlier run left for an account: the
// changes to the estimates by the bookings it entered, to estimates that
// still are as they were.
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
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, ok := keys["import_ids"]; ok {
		return r.finishLegacyPending(acc, path, data)
	}
	var pd pending
	if err := json.Unmarshal(data, &pd); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	entered, byID, err := r.enteredBookings(acc, pd.Spends, pd.Before, pd.Adjusted)
	if err != nil {
		return err
	}
	var spends []spend
	for _, k := range pd.Spends {
		id, ok := entered[k.Key]
		if !ok {
			continue
		}
		if t, ok := byID[id]; ok && k.Spend.CategoryID == "" && len(t.Subtransactions) == 0 {
			k.Spend.CategoryID = str(t.CategoryID)
		}
		spends = append(spends, k.Spend)
	}
	if len(spends) > 0 {
		notice.Infof("%s: finishing the changes to estimates an earlier sync left", acc.Name)
		pp := pd.Periods
		p := periods{statementDay: pp.StatementDay, lastStatement: pp.LastStatement,
			nextStatement: pp.NextStatement, until: pp.Until, days: pp.Days, settleDays: pp.SettleDays}
		for _, ch := range pd.Rules.useEstimates(spends, pd.Estimates, p) {
			if to, ok := pd.Approved[ch.Tx.ID]; pd.Reviewed && (!ok || !between(ch.Amount, ch.Tx.Amount, to)) {
				continue // not approved by the review
			}
			got, err := r.c.GetTransaction(r.a.ctx, r.plan, ch.Tx.ID)
			if ynab.IsNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			t := got.Transaction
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

// keyParts is the amount and date of the booking of an import id.
func keyParts(id string) (int64, string, bool) {
	parts := strings.Split(id, ":")
	if len(parts) < 3 || !isDate(parts[2]) {
		return 0, "", false
	}
	amount, err := strconv.ParseInt(parts[1], 10, 64)
	return amount, parts[2], err == nil
}

// enteredBookings tells which of the bookings spends stands for are in
// YNAB, by the id of the transaction that holds each: those the links name,
// and, where a run stopped before it kept the links, those a transaction
// holds that has no import id and the amount and date of the booking,
// cleared, and was not there before, or the reservation it books, cleared.
// It gives the transactions of the account read as well, by id.
func (r *syncRun) enteredBookings(acc ynab.Account, spends []keyedSpend, before []string,
	adjusted map[string]string) (map[string]string, map[string]ynab.TransactionDetail, error) {
	links, err := r.loadLinks(acc)
	if err != nil {
		return nil, nil, err
	}
	entered, linked := map[string]string{}, map[string]bool{}
	for _, id := range before {
		linked[id] = true
	}
	for id, ids := range links {
		linked[id] = true
		for _, imp := range ids {
			entered[imp] = id
		}
	}
	var open []string
	since, read := "", false
	for _, k := range spends {
		_, date, ok := keyParts(k.Key)
		if !ok {
			continue
		}
		_, done := entered[k.Key]
		if !done && !slices.Contains(open, k.Key) {
			open = append(open, k.Key)
		}
		// Of one entered without category, the category YNAB gave it.
		if !done || k.Spend.CategoryID == "" && k.Spend.Amount != 0 {
			read = true
		}
		if since == "" || date < since {
			since = date
		}
	}
	byID := map[string]ynab.TransactionDetail{}
	if !read {
		return entered, byID, nil
	}
	res, err := r.c.GetTransactionsByAccount(r.a.ctx, r.plan, acc.ID, ynab.TransactionFilter{SinceDate: since})
	if err != nil {
		return nil, nil, err
	}
	for _, t := range res.Transactions {
		byID[t.ID] = t
	}
	used := map[string]bool{}
	recovered := false
	for _, key := range open {
		amount, date, _ := keyParts(key)
		for _, t := range res.Transactions {
			if id := adjusted[key]; id != "" && t.ID == id && !t.Deleted && t.Cleared != "uncleared" {
				used[t.ID], entered[key] = true, t.ID
				break
			}
			if t.Deleted || used[t.ID] || linked[t.ID] {
				continue
			}
			if t.ImportID == nil && t.Cleared != "uncleared" && t.Amount == amount && t.Date == date {
				used[t.ID], entered[key] = true, t.ID
				break
			}
		}
		if id, ok := entered[key]; ok {
			links[id], recovered = withHeld(links[id], key), true
		}
	}
	// What was found is kept: the booking may not be fetched again.
	if recovered {
		if err := r.saveLinks(acc, links); err != nil {
			return nil, nil, err
		}
	}
	return entered, byID, nil
}

// between tells whether v lies between a and b, both included.
func between(v, a, b int64) bool {
	return min(a, b) <= v && v <= max(a, b)
}
