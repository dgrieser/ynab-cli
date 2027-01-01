package cli

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// historyDays is how far back setup reads the transactions it takes its
// suggestions from.
const historyDays = 180

// accountHistory is what YNAB holds of one synced account.
type accountHistory struct {
	account   ynab.Account
	txs       []ynab.TransactionDetail
	scheduled []ynab.ScheduledTransactionDetail
}

// suggestion is a value for a setting and what in the transactions speaks
// for it; found is false where they tell too little.
type suggestion struct {
	value int
	why   string
	found bool
}

// suggest shows what the transactions say, and returns the value to offer:
// the suggestion on the first setup, later what is set, as Enter must change
// no choice made before.
func (s *setup) suggest(g suggestion, current int) int {
	switch {
	case !g.found:
		return current
	case s.fresh || g.value == current:
		s.hint("%s", g.why)
		return g.value
	}
	s.hint("%s That suggests %d.", g.why, g.value)
	return current
}

// histories reads the synced accounts. The suggestions are a help only: what
// cannot be read is left out, and setup goes on with the built-in values.
// They are read once.
func (s *setup) histories() map[string]accountHistory {
	if s.history != nil {
		return s.history
	}
	out := map[string]accountHistory{}
	s.history = out
	if len(s.synced) == 0 {
		return out
	}
	accs, err := s.a.accounts()
	if err != nil {
		return out
	}
	plan, err := s.a.planRef()
	if err != nil {
		return out
	}
	stop := s.wait("Reading the past transactions")
	defer stop()
	sched, err := s.a.client.GetScheduledTransactions(s.a.ctx, plan, 0)
	if err != nil {
		stop()
		s.say("The past transactions cannot be read, the suggestions are general ones: %v", err)
		return out
	}
	since := now().AddDate(0, 0, -historyDays).Format(time.DateOnly)
	for _, sy := range s.synced {
		for _, acc := range accs {
			if acc.Name != sy.name || acc.Deleted || acc.Closed {
				continue
			}
			res, err := s.a.client.GetTransactionsByAccount(s.a.ctx, plan, acc.ID, ynab.TransactionFilter{SinceDate: since})
			if err != nil {
				stop()
				s.say("The past transactions of %s cannot be read: %v", acc.Name, err)
				break
			}
			out[sy.name] = accountHistory{account: acc, txs: res.Transactions, scheduled: sched.ScheduledTransactions}
			break
		}
	}
	return out
}

// percentile is the least of the values that at least p percent of them do
// not exceed; values must not be empty.
func percentile(values []float64, p int) float64 {
	v := slices.Clone(values)
	sort.Float64s(v)
	return v[max(int(math.Ceil(float64(len(v)*p)/100))-1, 0)]
}

// enoughSamples is how many cases a suggestion needs.
const enoughSamples = 5

// suggestPlanned compares the monthly schedules with what was booked for
// them: how many days apart, and how many percent.
func suggestPlanned(hs map[string]accountHistory) (days, pct suggestion) {
	var gaps, diffs []float64
	for _, h := range hs {
		perPayee := map[string]int{}
		usable := func(sc ynab.ScheduledTransactionDetail) bool {
			return !sc.Deleted && sc.AccountID == h.account.ID && sc.Frequency == "monthly" && sc.PayeeID != nil && sc.TransferAccountID == nil &&
				len(sc.Subtransactions) == 0 && sc.Amount != 0
		}
		for _, sc := range h.scheduled {
			if usable(sc) {
				perPayee[*sc.PayeeID]++
			}
		}
		for _, sc := range h.scheduled {
			// several of one payee cannot be told apart
			if !usable(sc) || perPayee[*sc.PayeeID] != 1 {
				continue
			}
			due, err := time.Parse(time.DateOnly, sc.DateNext)
			if err != nil {
				continue
			}
			for _, t := range h.txs {
				if t.Deleted || t.Cleared == "uncleared" || t.PayeeID == nil || *t.PayeeID != *sc.PayeeID ||
					(t.Amount < 0) != (sc.Amount < 0) || !within(sc.Amount, t.Amount, 50) {
					continue // something else of the payee
				}
				booked, err := time.Parse(time.DateOnly, t.Date)
				if err != nil {
					continue
				}
				gap := math.MaxInt
				for m := -1; m <= 1; m++ {
					d := monthDay(booked.Year(), booked.Month()+time.Month(m), due.Day())
					gap = min(gap, dayGap(d.Format(time.DateOnly), t.Date))
				}
				gaps = append(gaps, float64(gap))
				diffs = append(diffs, 100*float64(abs(t.Amount-sc.Amount))/float64(abs(sc.Amount)))
			}
		}
	}
	if len(gaps) < enoughSamples {
		return days, pct
	}
	def := defaultSyncSettings()
	g, d := int(percentile(gaps, 90)), percentile(diffs, 90)
	days = suggestion{found: true, value: min(max(g, def.MatchDays), 10),
		why: fmt.Sprintf("Your last %d monthly bookings: 9 of 10 came at most %d days off the plan.", len(gaps), g)}
	pct = suggestion{found: true, value: min(max(int(math.Ceil(d/10))*10, def.Planned.Tolerance), 50),
		why: fmt.Sprintf("Your last %d monthly bookings: 9 of 10 were at most %.0f percent off the plan.", len(diffs), math.Ceil(d))}
	return days, pct
}

// suggestFactor looks at the bookings that stayed in the category of the
// payee's booking before: how many times the largest so far they were.
func suggestFactor(hs map[string]accountHistory) suggestion {
	var ratios []float64
	for _, h := range hs {
		txs := slices.Clone(h.txs)
		sort.SliceStable(txs, func(i, j int) bool { return txs[i].Date < txs[j].Date })
		last, largest := map[string]string{}, map[string]int64{}
		for _, t := range txs {
			if t.Deleted || !t.Approved || t.Amount >= 0 || t.PayeeID == nil || t.CategoryID == nil || t.TransferAccountID != nil || len(t.Subtransactions) > 0 {
				continue
			}
			key := *t.PayeeID + "\x00" + *t.CategoryID
			if most := largest[key]; most > 0 && last[*t.PayeeID] == *t.CategoryID {
				ratios = append(ratios, float64(abs(t.Amount))/float64(most))
			}
			last[*t.PayeeID] = *t.CategoryID
			largest[key] = max(largest[key], abs(t.Amount))
		}
	}
	if len(ratios) < 4*enoughSamples {
		return suggestion{}
	}
	r := percentile(ratios, 95)
	return suggestion{found: true, value: min(max(int(math.Ceil(r)), defaultSyncSettings().Categories.MaxFactor), 10),
		why: fmt.Sprintf("Of your last %d repeat purchases, 95 of 100 were at most %.1f times the largest before at that shop.", len(ratios), r)}
}

// paypalHistory is how many transactions were paid with PayPal, and a shop
// one of them names.
func paypalHistory(hs map[string]accountHistory) (count int, shop string) {
	r, err := paypalService.rule()
	if err != nil {
		return 0, ""
	}
	for _, h := range hs {
		for _, t := range h.txs {
			if t.Deleted || t.TransferAccountID != nil {
				continue
			}
			g := r.shop.FindStringSubmatch(str(t.Memo))
			if g == nil && !r.bankName.MatchString(str(t.PayeeName)) && !r.bankName.MatchString(str(t.ImportPayeeNameOriginal)) {
				continue
			}
			count++
			if g != nil {
				shop = strings.TrimSpace(g[1])
			}
		}
	}
	return count, shop
}

// cardPayments are the payments booked into a card, latest last: their
// dates, and the account that paid the last.
func cardPayments(h accountHistory) (dates []string, payer string) {
	for _, t := range h.txs {
		if !t.Deleted && t.Cleared != "uncleared" && t.TransferAccountID != nil && t.Amount > 0 {
			dates = append(dates, t.Date)
		}
	}
	sort.Strings(dates)
	for _, t := range h.txs {
		if len(dates) > 0 && !t.Deleted && t.Cleared != "uncleared" && t.TransferAccountID != nil && t.Amount > 0 && t.Date == dates[len(dates)-1] {
			payer = *t.TransferAccountID
		}
	}
	return dates, payer
}

// suggestOffset is how many days after a statement closing on statementDay
// the card was paid: the least seen, as weekends only delay a payment. None
// where the payments lie too far apart to follow the statement.
func suggestOffset(dates []string, statementDay int) suggestion {
	if len(dates) < 2 {
		return suggestion{}
	}
	least, most := math.MaxInt, 0
	for _, date := range dates {
		d, err := time.Parse(time.DateOnly, date)
		if err != nil {
			return suggestion{}
		}
		end := monthDay(d.Year(), d.Month(), statementDay)
		if !end.Before(d) {
			end = monthDay(d.Year(), d.Month()-1, statementDay)
		}
		gap := dayGap(end.Format(time.DateOnly), date)
		least, most = min(least, gap), max(most, gap)
	}
	if most-least > 4 {
		return suggestion{}
	}
	return suggestion{found: true, value: least,
		why: fmt.Sprintf("Your last %d payments came %d to %d days after the statement.", len(dates), least, most)}
}
