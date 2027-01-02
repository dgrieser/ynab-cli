package web

import (
	"cmp"
	"maps"
	"math/big"
	"slices"
	"time"
)

// kind is what one filters the rows by.
type kind string

const (
	kindIncome    kind = "in"
	kindBill      kind = "bill"
	kindLoan      kind = "loan"
	kindDaily     kind = "daily"
	kindStatement kind = "card"
)

// row is a row of the table: what changes the balances on a day.
type row struct {
	date       string
	entry      Entry
	kind       kind
	planned    bool // from the schedule
	estimate   bool // daily spending still to come
	bank, card int64
	// The balances, and what is left for the daily spending, after it.
	bankAfter, cardAfter int64
	left                 map[string]int64
}

func (r row) amount() int64 {
	if r.entry.Card {
		return r.card
	}
	return r.bank
}

// month is a month worked out.
type month struct {
	first                time.Time
	rows                 []row
	bankStart, cardStart int64
	in, out              int64
	lowest               int64
	lowestDate           string
	// payment is the payment of the statement that closes in the month, if any.
	payment *row
	// statement is the date the card's statement closes on, "" if not known.
	statement string
	// untilStatement is what may still be spent by card up to it.
	untilStatement int64
	available      map[string]int64
}

func (s *Snapshot) find(name string) *Month {
	for i := range s.Months {
		if s.Months[i].Month == name {
			return &s.Months[i]
		}
	}
	return nil
}

func date(t time.Time) string { return t.Format(time.DateOnly) }

// month works out month m: what was entered, then, from the day of the
// snapshot on, the schedule and the daily spending still to come.
func (s *Snapshot) month(m Month) (month, error) {
	first, err := time.Parse("2006-01", m.Month)
	if err != nil {
		return month{}, err
	}
	out := month{first: first, available: map[string]int64{}}
	from, last := date(first), date(first.AddDate(0, 1, -1))
	running := s.Today >= from && s.Today <= last
	if s.StatementDay > 0 {
		out.statement = date(first.AddDate(0, 0, min(s.StatementDay, first.AddDate(0, 1, -1).Day())-1))
	}
	left := map[string]int64{}
	for _, c := range s.Spending {
		out.available[c] = m.Available[c]
		left[c] = out.available[c]
	}

	out.bankStart, out.cardStart = s.Bank.Balance, s.Card.Balance
	var spent int64
	for _, e := range s.Entered {
		r, ok := s.row(e)
		if !ok || e.Date < from {
			continue
		}
		out.bankStart -= r.bank
		out.cardStart -= r.card
		if e.Date > last {
			continue
		}
		for c, v := range e.Spending {
			left[c] -= v
			if e.Card && e.Date <= out.statement {
				spent -= v
			}
		}
		out.rows = append(out.rows, r)
	}
	if running {
		// The schedule takes its part of the daily spending first.
		budget := maps.Clone(out.available)
		for _, e := range s.Planned {
			if e.Date > last {
				continue
			}
			e.Date = max(e.Date, s.Today) // overdue: still to come
			r, ok := s.row(e)
			if !ok {
				continue
			}
			for c, v := range e.Spending {
				budget[c] += v
				if e.Card && e.Date <= out.statement {
					spent -= v
				}
			}
			r.planned = true
			out.rows = append(out.rows, r)
		}
		for _, e := range s.Elsewhere {
			if e.Date <= last {
				for c, v := range e.Spending {
					budget[c] += v
				}
			}
		}
		for c, v := range budget {
			budget[c] = max(v, 0)
		}
		out.spread(s, m, budget, last, spent)
	}

	// A day starts with what comes in, then what leaves the account, then
	// the card, and ends with the daily spending.
	order := func(r row) int {
		switch {
		case r.estimate:
			return 3
		case r.bank > 0:
			return 0
		case !r.entry.Card:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(out.rows, func(a, b row) int {
		return cmp.Or(cmp.Compare(a.date, b.date), cmp.Compare(order(a), order(b)), cmp.Compare(b.amount(), a.amount()),
			cmp.Compare(a.entry.Payee, b.entry.Payee), cmp.Compare(a.entry.Memo, b.entry.Memo))
	})
	out.settle(s)

	bank, card := out.bankStart, out.cardStart
	out.lowest, out.lowestDate = bank, from
	for i := range out.rows {
		r := &out.rows[i]
		bank += r.bank
		card += r.card
		for c, v := range r.entry.Spending {
			left[c] += v
		}
		r.bankAfter, r.cardAfter, r.left = bank, card, maps.Clone(left)
		if r.bank > 0 {
			out.in += r.bank
		} else {
			out.out -= r.bank
		}
		if bank < out.lowest {
			out.lowest, out.lowestDate = bank, r.date
		}
	}
	return out, nil
}

// row makes a row of an entry. What moves between the two accounts is one
// row, that of the account, which changes both balances: false for its other
// side.
func (s *Snapshot) row(e Entry) (row, bool) {
	r := row{date: e.Date, entry: e}
	if e.Card {
		if e.Between {
			return r, false
		}
		r.card = e.Amount
	} else {
		r.bank, r.card = e.Amount, -e.ToCard
	}
	switch {
	case e.Amount > 0:
		r.kind = kindIncome
	case len(e.Spending) > 0:
		r.kind = kindDaily
	case e.Between:
		r.kind = kindStatement
	case e.Transfer != "" || e.Loan:
		r.kind = kindLoan
	default:
		r.kind = kindBill
	}
	return r, true
}

// spread spends budget, what the categories hold, evenly, by card, up to last. Where
// the month has a limit up to the statement, no more than that is spent
// until then, and the rest in the days of the month after it, if any.
func (m *month) spread(s *Snapshot, mon Month, budget map[string]int64, last string, spent int64) {
	var total int64
	for _, v := range budget {
		total += v
	}
	if mon.UntilStatement == nil || s.Today > m.statement || total == 0 {
		m.daily(s, budget, s.Today, last)
		return
	}
	m.untilStatement = min(total, max(*mon.UntilStatement-spent, 0))
	early, late := map[string]int64{}, map[string]int64{}
	// Each category takes its share of what the ones before it left, so that
	// rounding does not add up to more than the limit.
	rest := m.untilStatement
	for _, c := range s.Spending {
		v := budget[c]
		if total > 0 {
			early[c] = min(s.Currency.share(v, rest, total), rest)
		}
		late[c] = v - early[c]
		rest -= early[c]
		total -= v
	}
	m.daily(s, early, s.Today, m.statement)
	day, _ := time.Parse(time.DateOnly, m.statement)
	m.daily(s, late, date(day.AddDate(0, 0, 1)), last)
}

// share is v*a/b rounded to what the currency is counted in, such as cents, and
// no more than v; for v and a not below 0 and b above. The product may be
// larger than an int64.
func (c Currency) share(v, a, b int64) int64 {
	unit := c.unit()
	n := new(big.Int).Mul(big.NewInt(v), big.NewInt(a))
	d := new(big.Int).Mul(big.NewInt(b), big.NewInt(unit))
	n.Add(n, new(big.Int).Rsh(d, 1)).Quo(n, d)
	return min(n.Int64()*unit, v)
}

func (m *month) daily(s *Snapshot, budget map[string]int64, from, to string) {
	var total int64
	for _, v := range budget {
		total += v
	}
	a, err := time.Parse(time.DateOnly, from)
	b, err2 := time.Parse(time.DateOnly, to)
	if err != nil || err2 != nil || total == 0 || b.Before(a) {
		return
	}
	days := int64(b.Sub(a).Hours()/24) + 1
	done := map[string]int64{}
	for i := range days {
		e := Entry{Date: date(a.AddDate(0, 0, int(i))), Card: true, Spending: map[string]int64{}}
		for c, v := range budget {
			upto := v
			if i < days-1 {
				upto = s.Currency.share(v, i+1, days)
			}
			if d := done[c] - upto; d != 0 {
				e.Spending[c] = d
				e.Amount += d
			}
			done[c] = upto
		}
		if e.Amount != 0 {
			r, _ := s.row(e)
			r.estimate = true
			m.rows = append(m.rows, r)
		}
	}
}

// settle finds the payment of the statement that closes in the month. While the
// statement is open and the bank has not booked the payment, it is set to what
// the card will owe then.
func (m *month) settle(s *Snapshot) {
	for i := range m.rows {
		r := &m.rows[i]
		if r.kind != kindStatement || r.date < m.statement {
			continue
		}
		if m.statement != "" && s.Today <= m.statement && (r.planned || r.entry.Uncleared) {
			owed := m.cardStart
			for n, o := range m.rows {
				if n != i && o.date <= m.statement {
					owed += o.card
				}
			}
			if owed >= 0 { // nothing to pay
				m.rows = slices.Delete(m.rows, i, i+1)
				return
			}
			r.bank, r.card = owed, -owed
		}
		m.payment = r
		return
	}
}
