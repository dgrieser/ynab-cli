package cli

import (
	"fmt"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// ignoredLink is the entry of the links file that holds the bookings the
// user told a review to ignore: sync never enters them.
const ignoredLink = "ignored"

// reviewer asks, with --review, which of the changes sync plans to make.
type reviewer struct {
	q asker
	// asked are the answers given to changes of estimates, by change.
	asked map[string]bool
}

func money(amount int64) string { return ynab.FormatAmount(amount, nil) }

// approve tells whether to make one change; true without review.
func (r *syncRun) approve(what string) (bool, error) {
	if r.review == nil {
		return true, nil
	}
	return r.review.q.Confirm(what+styled("", pText("?")), true)
}

// checklist asks which of the changes labels names to make, all ticked at
// first; all without review.
func (r *syncRun) checklist(title string, labels []string) ([]bool, error) {
	all := make([]bool, len(labels))
	for i := range all {
		all[i] = true
	}
	if r.review == nil || len(labels) == 0 {
		return all, nil
	}
	return r.review.q.Switches(title, labels, all)
}

// bookingLabel names a booking in a review.
func bookingLabel(tx ynab.SaveTransaction, payee string) string {
	return styled("  ", pDate(*tx.Date), pPayee(payee), pAmount(*tx.Amount))
}

// txLabel names a transaction in a review.
func txLabel(e ynab.TransactionDetail) string {
	return styled("  ", pDate(e.Date), pPayee(str(e.PayeeName)), pAmount(e.Amount), pState("("+e.Cleared+")"))
}

// reviewNew asks what to do with a booking sync would enter as new: enter
// it (-1), ignore it for good (-2), or let one of candidates take it (its
// index).
func (r *syncRun) reviewNew(label string, amount int64, candidates []ynab.TransactionDetail) (int, error) {
	options := []string{"add: enter it as new", "ignore: never enter it"}
	// One of the same amount most likely is the booking entered already,
	// as from a schedule.
	initial := 0
	for i, c := range candidates {
		options = append(options, "link: "+txLabel(c))
		if initial == 0 && c.Amount == amount {
			initial = i + 2
		}
	}
	i, err := r.review.q.Choose(styled("", pText("New booking  "))+label, options, initial)
	if err != nil {
		return 0, err
	}
	switch i {
	case 0:
		return -1, nil
	case 1:
		return -2, nil
	}
	return i - 2, nil
}

// reviewEstimates keeps of changes those the user approves; each change is
// asked once a run.
func (r *syncRun) reviewEstimates(changes []estimateChange) ([]estimateChange, error) {
	if r.review == nil {
		return changes, nil
	}
	if r.review.asked == nil {
		r.review.asked = map[string]bool{}
	}
	var labels []string
	var ask []int
	for i, ch := range changes {
		if _, ok := r.review.asked[estimateKey(ch)]; !ok {
			labels = append(labels, styled("  ", pDate(ch.Tx.Date), pPayee(str(ch.Tx.PayeeName)),
				pAmount(ch.Tx.Amount), pText("→"), pAmount(ch.Amount), pMemo("("+ch.Reason+")")))
			ask = append(ask, i)
		}
	}
	got, err := r.checklist("Change these estimates?", labels)
	if err != nil {
		return nil, err
	}
	for k, i := range ask {
		r.review.asked[estimateKey(changes[i])] = got[k]
	}
	var out []estimateChange
	for _, ch := range changes {
		if r.review.asked[estimateKey(ch)] {
			out = append(out, ch)
		}
	}
	return out, nil
}

// estimateKey names a change of an estimate.
func estimateKey(ch estimateChange) string { return fmt.Sprintf("%s:%d", ch.Tx.ID, ch.Amount) }
