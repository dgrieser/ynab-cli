package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mittwald/cli-kit/notice"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// keyedSpend is what a booking spends, with the id of the booking.
type keyedSpend struct {
	Key   string `json:"key"`
	Spend spend  `json:"spend"`
}

func plainSpends(ks []keyedSpend) []spend {
	out := make([]spend, 0, len(ks))
	for _, k := range ks {
		out = append(out, k.Spend)
	}
	return out
}

// spendCategory is the category a new booking spends in, as worked out for
// the estimates; "" for none.
func spendCategory(spends []keyedSpend, tx ynab.SaveTransaction) string {
	imp, _ := tx.ImportID.Get()
	for _, k := range spends {
		if k.Key == imp {
			return k.Spend.CategoryID
		}
	}
	return ""
}

// schedDue is the occurrence of a schedule a booking stands for: the next
// one, which YNAB has not entered yet.
type schedDue struct {
	s *ynab.ScheduledTransactionDetail
	// date is the date of the occurrence: a schedule stands for one
	// booking after another, each the next occurrence of the one before.
	date string
	// inbound is set for the schedule of another account that pays into
	// the card the booking is of: the booking is its other side.
	inbound bool
}

// amount is what the occurrence of d moves on the account of its schedule,
// for a booking of amount on the account synced.
func (d *schedDue) amount(amount int64) int64 {
	if d.inbound {
		return -amount
	}
	return amount
}

// nextOccurrence is the occurrence of s after the one of date; "" for none.
func nextOccurrence(s ynab.ScheduledTransactionDetail, date string) string {
	s.DateNext = date
	if occ := occurrences(s, addDays(date, 800)); len(occ) > 1 {
		return occ[1]
	}
	return ""
}

// loadScheduled reads the scheduled transactions of the plan once.
func (r *syncRun) loadScheduled() error {
	if r.schedOK {
		return nil
	}
	res, err := r.c.GetScheduledTransactions(r.a.ctx, r.plan, 0)
	if err != nil {
		return err
	}
	r.sched, r.schedOK = res.ScheduledTransactions, true
	return nil
}

// pairScheduled finds for the bookings that pair with no open transaction
// the schedule whose next occurrence they stand for: of the account, due
// within match_days of the booking, of its payee or picked out by the memo
// key, of its amount or within planned.tolerance. The payments of a card
// statement are left to the settling of the payments. Split schedules are
// left out: their parts cannot follow another amount.
//
// On a card, a booking into it may also stand for a payment another account
// has scheduled into the card, within planned.payment_tolerance, as open
// transfers into a card do: the bank of the card often books the payment
// before the paying account, and before the day it is scheduled for. Entered
// from the schedule, YNAB enters the paying side with it, which the booking
// of the paying account then books.
func (r *syncRun) pairScheduled(acc ynab.Account, bookings []ynab.SaveTransaction, names [][]string,
	adjusted map[int]adjustment, card bool) map[int]*schedDue {
	m, o := r.m, r.o
	out := map[int]*schedDue{}
	order := make([]int, 0, len(bookings))
	for i := range bookings {
		if _, ok := adjusted[i]; !ok {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(x, y int) bool { return *bookings[order[x]].Date < *bookings[order[y]].Date })
	// cur is the next occurrence of each schedule not taken yet; "" where
	// none is left.
	cur := map[string]string{}
	for k := range r.sched {
		cur[r.sched[k].ID] = r.sched[k].DateNext
	}
	for _, i := range order {
		b := bookings[i]
		text := bookingText(names[i], b)
		var pick *ynab.ScheduledTransactionDetail
		inbound := false
		for k := range r.sched {
			s := &r.sched[k]
			date := cur[s.ID]
			if card && *b.Amount > 0 && !s.Deleted && date != "" && s.AccountID != acc.ID && len(s.Subtransactions) == 0 &&
				s.TransferAccountID != nil && *s.TransferAccountID == acc.ID && s.Amount < 0 &&
				r.transferPayee(s.AccountID) != "" && dayGap(date, *b.Date) <= o.MatchDays &&
				(o.Planned.Adjust || -s.Amount == *b.Amount) && within(-s.Amount, *b.Amount, int64(m.PaymentPct)) {
				if pick == nil || dayGap(date, *b.Date) < dayGap(cur[pick.ID], *b.Date) {
					pick, inbound = s, true
				}
				continue
			}
			if s.Deleted || date == "" || s.AccountID != acc.ID || len(s.Subtransactions) > 0 ||
				(card && s.TransferAccountID != nil && s.Amount > 0) || dayGap(date, *b.Date) > o.MatchDays ||
				(s.Amount < 0) != (*b.Amount < 0) {
				continue
			}
			e := ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{Memo: s.Memo}, PayeeName: s.PayeeName}
			key := m.memoKeyMatches(str(s.Memo), text)
			if !key && !m.samePayee(e, names[i], text) {
				continue
			}
			pct := int64(m.PlannedPct)
			if key {
				pct = int64(max(m.PlannedPct, m.MemoTolerance))
			}
			if s.Amount != *b.Amount && (!o.Planned.Adjust || !within(s.Amount, *b.Amount, pct)) {
				continue
			}
			if pick == nil || dayGap(date, *b.Date) < dayGap(cur[pick.ID], *b.Date) {
				pick, inbound = s, false
			}
		}
		if pick != nil {
			out[i] = &schedDue{s: pick, date: cur[pick.ID], inbound: inbound}
			cur[pick.ID] = nextOccurrence(*pick, cur[pick.ID])
		}
	}
	return out
}

// advanceScheduled moves schedule s past the occurrences bookings stand
// for, of the dates and amounts given, one after another from its next one:
// to the occurrence after the last of them, in the future, as YNAB takes
// none other; it deletes s where none follows.
func (r *syncRun) advanceScheduled(acc ynab.Account, s *ynab.ScheduledTransactionDetail, dates []string, amounts []int64) error {
	if len(dates) == 0 {
		return nil
	}
	next := nextOccurrence(*s, dates[len(dates)-1])
	today := now().Format(time.DateOnly)
	for next != "" && next <= today {
		next = nextOccurrence(*s, next)
	}
	what := "scheduled, booked"
	if next == "" {
		if _, err := r.write(func() error { _, err := r.c.DeleteScheduledTransaction(r.a.ctx, r.plan, s.ID); return err }); err != nil {
			return err
		}
		s.Deleted = true
	} else {
		body := ynab.ScheduledTransactionWrapper{ScheduledTransaction: ynab.SaveScheduledTransaction{
			AccountID:  s.AccountID,
			Date:       next,
			Amount:     new(s.Amount),
			PayeeID:    ynab.FromPtr(s.PayeeID),
			CategoryID: ynab.FromPtr(s.CategoryID),
			Memo:       ynab.FromPtr(s.Memo),
			FlagColor:  ynab.FromPtr(s.FlagColor),
			Frequency:  new(s.Frequency),
		}}
		if _, err := r.write(func() error {
			_, err := r.c.UpdateScheduledTransaction(r.a.ctx, r.plan, s.ID, body)
			return err
		}); err != nil {
			return err
		}
		what += "; next " + next
		s.DateNext = next
	}
	for k, date := range dates {
		r.note(acc.Name, date, str(s.PayeeName), what, s.Amount, amounts[k])
	}
	return nil
}

// createdIDs gives for each transaction sent the id of the one YNAB
// created for it, "" where the answer holds none: by the order of the
// answer where it agrees, else by date, amount, memo and payee.
func createdIDs(sent []ynab.SaveTransaction, got []ynab.TransactionDetail) []string {
	ids := make([]string, len(sent))
	same := func(tx ynab.SaveTransaction, t ynab.TransactionDetail) bool {
		memo, _ := tx.Memo.Get()
		if t.Date != *tx.Date || t.Amount != *tx.Amount || str(t.Memo) != memo {
			return false
		}
		if id, ok := tx.PayeeID.Get(); ok {
			return str(t.PayeeID) == id
		}
		if name, ok := tx.PayeeName.Get(); ok {
			return strings.EqualFold(str(t.PayeeName), name)
		}
		return true
	}
	taken := map[string]bool{}
	if len(got) == len(sent) {
		ok := true
		for i := range sent {
			ok = ok && same(sent[i], got[i])
		}
		if ok {
			for i := range sent {
				ids[i] = got[i].ID
			}
			return ids
		}
	}
	for i, tx := range sent {
		for _, t := range got {
			if !taken[t.ID] && same(tx, t) {
				ids[i], taken[t.ID] = t.ID, true
				break
			}
		}
	}
	return ids
}

// schedAdvance is a schedule that goes on to its next occurrence once the
// booking of key is entered from the occurrence due.
type schedAdvance struct {
	Key      string `json:"key"`
	ID       string `json:"id"`
	DateNext string `json:"date_next"`
	Amount   int64  `json:"amount"`
}

// advances is what the file of the schedules to advance holds: those, and
// the ids of the transactions before the bookings were entered.
type advances struct {
	Advances []schedAdvance `json:"advances"`
	Before   []string       `json:"before"`
}

func (r *syncRun) advancesPath(acc ynab.Account) (string, error) {
	p, err := r.pendingPath(acc)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "sync-schedules-"+unsafeName.ReplaceAllString(acc.ID, "_")+".json"), nil
}

// saveAdvances keeps the schedules to advance once the bookings are entered,
// so that a run stopped in between has the next one advance them.
func (r *syncRun) saveAdvances(acc ynab.Account, list []schedAdvance, before []string) error {
	if r.a.dryRun || len(list) == 0 {
		return nil
	}
	path, err := r.advancesPath(acc)
	if err != nil {
		return err
	}
	data, err := json.Marshal(advances{Advances: list, Before: before})
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("keep the schedules to advance: %w", err)
	}
	return nil
}

func (r *syncRun) clearAdvances(acc ynab.Account) {
	if r.a.dryRun {
		return
	}
	path, err := r.advancesPath(acc)
	if err != nil {
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		notice.Warnf("remove %s: %v", path, err)
	}
}

// finishAdvances advances the schedules an earlier run left: those whose
// booking it entered, where the schedule still stands at the occurrence the
// booking was entered from.
func (r *syncRun) finishAdvances(acc ynab.Account) error {
	path, err := r.advancesPath(acc)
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
	var adv advances
	if err := json.Unmarshal(data, &adv); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	keys := make([]keyedSpend, 0, len(adv.Advances))
	for _, a := range adv.Advances {
		keys = append(keys, keyedSpend{Key: a.Key})
	}
	entered, _, err := r.enteredBookings(acc, keys, adv.Before, nil)
	if err != nil {
		return err
	}
	if err := r.loadScheduled(); err != nil {
		return err
	}
	sort.SliceStable(adv.Advances, func(x, y int) bool { return adv.Advances[x].DateNext < adv.Advances[y].DateNext })
	for k := range r.sched {
		s := &r.sched[k]
		if s.Deleted {
			continue
		}
		// The occurrences entered, from the one the schedule stands at.
		var dates []string
		var amounts []int64
		at := s.DateNext
		for _, a := range adv.Advances {
			if _, ok := entered[a.Key]; ok && a.ID == s.ID && a.DateNext == at {
				dates, amounts = append(dates, a.DateNext), append(amounts, a.Amount)
				at = nextOccurrence(*s, at)
			}
		}
		if len(dates) > 0 {
			notice.Infof("%s: advancing a schedule an earlier sync left", acc.Name)
			if err := r.noteEntered(acc, s, dates); err != nil {
				return err
			}
			if err := r.advanceScheduled(acc, s, dates, amounts); err != nil {
				return err
			}
		}
	}
	r.clearAdvances(acc)
	return nil
}

// schedEntered is an occurrence of a schedule a booking was entered from,
// dated today or before: one YNAB, or one of its apps, may enter on its own
// as well, as it enters the occurrences due, unless the schedule moved on
// first.
type schedEntered struct {
	ID   string `json:"id"`
	Date string `json:"date"`
	// Until is the last day its copies are looked for.
	Until string `json:"until"`
}

// copiesDays is how many days after an occurrence was entered from its
// schedule the copies YNAB entered of it are looked for.
const copiesDays = 7

func (r *syncRun) enteredPath(acc ynab.Account) (string, error) {
	p, err := r.pendingPath(acc)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "sync-entered-"+unsafeName.ReplaceAllString(acc.ID, "_")+".json"), nil
}

func (r *syncRun) loadEntered(acc ynab.Account) ([]schedEntered, error) {
	path, err := r.enteredPath(acc)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []schedEntered
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return list, nil
}

func (r *syncRun) saveEntered(acc ynab.Account, list []schedEntered) error {
	if r.a.dryRun {
		return nil
	}
	path, err := r.enteredPath(acc)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("keep the occurrences entered from schedules: %w", err)
	}
	return nil
}

// noteEntered keeps the occurrences of schedule s, of the dates given, that
// bookings were entered from, where YNAB may enter them too: those dated
// today or before.
func (r *syncRun) noteEntered(acc ynab.Account, s *ynab.ScheduledTransactionDetail, dates []string) error {
	today := now().Format(time.DateOnly)
	var add []schedEntered
	for _, d := range dates {
		if d <= today {
			add = append(add, schedEntered{ID: s.ID, Date: d, Until: addDays(today, copiesDays)})
		}
	}
	if len(add) == 0 || r.a.dryRun {
		return nil
	}
	list, err := r.loadEntered(acc)
	if err != nil {
		return err
	}
	return r.saveEntered(acc, append(list, add...))
}

// dropScheduledCopies deletes the transactions YNAB entered on its own from
// an occurrence a booking was entered from already: by the ids YNAB gives
// the transactions it enters from a schedule, the schedule's id and the
// date, with "_t_" for the other side of a transfer. Only those still
// uncleared, without import, and not matched go; a copy may be only one side
// of the transfer, its other side gone with the schedule.
func (r *syncRun) dropScheduledCopies(acc ynab.Account) error {
	list, err := r.loadEntered(acc)
	if err != nil || len(list) == 0 {
		return err
	}
	today := now().Format(time.DateOnly)
	var keep []schedEntered
	for _, e := range list {
		if e.Until < today {
			continue // looked for long enough
		}
		keep = append(keep, e)
		for _, id := range []string{e.ID + "_" + e.Date, e.ID + "_t_" + e.Date} {
			got, err := r.c.GetTransaction(r.a.ctx, r.plan, id)
			if ynab.IsNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			t := got.Transaction
			if mv, ok := r.moved[t.ID]; !copyGoes(t) || r.bookedNow[t.ID] || ok && mv.deleted {
				continue // kept, or gone with its other side already
			}
			// Deleting one side of a transfer deletes the other too: it has
			// to go as well.
			if o := t.TransferTransactionID; o != nil {
				other, err := r.c.GetTransaction(r.a.ctx, r.plan, *o)
				if err != nil && !ynab.IsNotFound(err) {
					return err
				}
				if err == nil && !other.Transaction.Deleted && (!copyGoes(other.Transaction) || r.bookedNow[*o]) {
					continue
				}
			}
			ok, err := r.write(func() error { _, err := r.c.DeleteTransaction(r.a.ctx, r.plan, id); return err })
			if err != nil {
				return err
			}
			// The balances as the rest of the run reads them.
			r.changed(t.AccountID, t, t.Amount, 0)
			r.moveTransfer(t, t.Amount, nil, "")
			what := "deleted"
			if !ok {
				what = "would delete"
			}
			notice.Infof("%s: %s the copy YNAB entered of the scheduled %s of %s, entered from a booking already",
				acc.Name, what, ynab.FormatAmount(t.Amount, nil), e.Date)
		}
	}
	return r.saveEntered(acc, keep)
}

// copyGoes tells whether a copy YNAB entered of a scheduled occurrence may
// be deleted: only one nothing booked yet.
func copyGoes(t ynab.TransactionDetail) bool {
	return !t.Deleted && t.Cleared == "uncleared" && t.ImportID == nil && t.MatchedTransactionID == nil
}
