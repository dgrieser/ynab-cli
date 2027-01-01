package cli

import (
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/dgrieser/ynab-cli/internal/bankcsv"
	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// This file holds the rules by which 'transactions sync' brings what was
// planned in YNAB in line with what the bank booked:
//
//   - A planned transaction, entered by hand or from a schedule and not yet
//     cleared, takes the amount and the date of the booking it stands for,
//     where the bank booked a different amount. YNAB then matches the import
//     to it.
//   - An estimate is a planned outflow marked as such: by its flag (orange by
//     default) or by a word such as "Schätzung" or "Platzhalter" in its memo.
//     It stands for spending still to come up to the end of its period: on a
//     credit card the next statement, elsewhere some days after its date. Bookings of
//     its payee or category in its period use it up; what is left goes when
//     the period is over.
//   - The payment of a credit card statement, planned as a transfer into the
//     card, takes the balance of the card at the end of the statement period:
//     an estimate while the period runs, the amount owed once it is over.

// open tells whether a transaction was planned and not booked yet: entered by
// hand or from a schedule, not imported, matched or cleared. A split is left
// alone: its parts cannot follow a new amount.
func open(e ynab.TransactionDetail) bool {
	return !e.Deleted && e.ImportID == nil && e.MatchedTransactionID == nil &&
		e.Cleared == "uncleared" && len(e.Subtransactions) == 0
}

// isEstimate tells whether an open transaction is marked as an estimate.
func (m matchRules) isEstimate(e ynab.TransactionDetail) bool {
	if !open(e) {
		return false
	}
	if m.Flag != "" && e.FlagColor != nil && strings.EqualFold(*e.FlagColor, m.Flag) {
		return true
	}
	memo := strings.ToLower(str(e.Memo))
	for _, w := range m.MemoWords {
		if w = strings.ToLower(w); w != "" && strings.Contains(memo, w) {
			return true
		}
	}
	return false
}

// words splits a name into its lowercase words of letters and digits.
func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// sameName tells whether two payee names name the same one, as "Stadtwerke"
// and "Stadtwerke Luebbecke GmbH": the first word of at least MinWordLength
// letters of one is a word of the other.
func (m matchRules) sameName(a, b string) bool {
	wa, wb := words(a), words(b)
	if len(wa) == 0 || len(wb) == 0 {
		return false
	}
	has := func(ws []string, w string) bool {
		for _, x := range ws {
			if x == w {
				return true
			}
		}
		return false
	}
	first := func(ws []string) string {
		for _, w := range ws {
			if len([]rune(w)) >= max(m.MinWordLength, 1) {
				return w
			}
		}
		return ""
	}
	if w := first(wa); w != "" && has(wb, w) {
		return true
	}
	w := first(wb)
	return w != "" && has(wa, w)
}

// adjustment gives a planned transaction the amount and date of a booking:
// the transaction stands for the booking from then on.
type adjustment struct {
	Booking int // index in the bookings
	Tx      ynab.TransactionDetail
	Amount  int64
	Date    string
	// Exact tells that the transaction had the amount of the booking.
	Exact bool
}

// within tells whether b differs from a by at most pct percent of a.
func within(a, b int64, pct int64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	if a < 0 {
		a = -a
	}
	return d*100 <= a*pct
}

// pairPlanned finds the open transactions the new bookings stand for. names
// holds for each booking the names its payee goes by: the bank's and the
// YNAB payees earlier bookings of that bank name got. A booking pairs first
// with an open transaction of the same amount within ExactDays, whatever its
// payee, a reservation sync entered included, split or not. Otherwise it
// pairs, in this order, with an open transaction within days of it:
//
//   - one of the same payee, not an estimate, within PlannedPct percent of
//     the amount;
//   - a planned payment within PaymentPct percent of the amount: a transfer
//     marked as an estimate, or on a card any transfer into it.
//
// Estimates of spending are paired only by amount: bookings use them up
// instead. With adjust false, only those of the same amount pair.
func (m matchRules) pairPlanned(bookings []ynab.SaveTransaction, names [][]string, existing []ynab.TransactionDetail,
	days int, card, adjust bool) []adjustment {
	used := map[string]bool{}
	var out []adjustment
	exact := make([]bool, len(bookings))
	// In the order of their dates, each booking takes the earliest
	// transaction of its amount: so bookings and transactions of one amount
	// pair in order, and none takes the one a later booking needs.
	order := make([]int, len(bookings))
	for n := range order {
		order[n] = n
	}
	sort.SliceStable(order, func(x, y int) bool { return *bookings[order[x]].Date < *bookings[order[y]].Date })
	for _, n := range order {
		b := bookings[n]
		var pick *ynab.TransactionDetail
		for k := range existing {
			e := &existing[k]
			// A split of the amount is booked as it is: its parts stay.
			whole := !e.Deleted && e.ImportID == nil && e.MatchedTransactionID == nil && e.Cleared == "uncleared"
			if (whole || isReserved(*e, m.ReservedMemo)) && !used[e.ID] && e.Amount == *b.Amount &&
				dayGap(e.Date, *b.Date) <= m.ExactDays && (pick == nil || e.Date < pick.Date) {
				pick = e
			}
		}
		if pick != nil {
			used[pick.ID], exact[n] = true, true
			out = append(out, adjustment{Booking: n, Tx: *pick, Amount: *b.Amount, Date: *b.Date, Exact: true})
		}
	}
	if !adjust {
		return out
	}
	for n, b := range bookings {
		if exact[n] {
			continue
		}
		amount, date := *b.Amount, *b.Date
		var cands []ynab.TransactionDetail
		for _, e := range existing {
			if open(e) && !used[e.ID] && (e.Amount < 0) == (amount < 0) && dayGap(e.Date, date) <= days {
				cands = append(cands, e)
			}
		}
		if len(cands) == 0 {
			continue
		}
		// nearest first, then the closest amount
		sort.SliceStable(cands, func(i, j int) bool {
			gi, gj := dayGap(cands[i].Date, date), dayGap(cands[j].Date, date)
			if gi != gj {
				return gi < gj
			}
			return abs(cands[i].Amount-amount) < abs(cands[j].Amount-amount)
		})
		text := bookingText(names[n], b)
		// what follows MemoKey picks a booking out by itself: it may be
		// farther off
		pct := func(e ynab.TransactionDetail, base int) int64 {
			if m.memoKeyMatches(str(e.Memo), text) {
				return int64(max(base, m.MemoTolerance))
			}
			return int64(base)
		}
		var pick *ynab.TransactionDetail
		for i, e := range cands {
			if !m.isEstimate(e) && m.samePayee(e, names[n], text) &&
				within(e.Amount, amount, pct(e, m.PlannedPct)) {
				pick = &cands[i]
				break
			}
		}
		if pick == nil {
			for i, e := range cands {
				payment := e.TransferAccountID != nil && (m.isEstimate(e) || (card && e.Amount > 0) ||
					m.memoMatches(str(e.Memo), text))
				if payment && within(e.Amount, amount, pct(e, m.PaymentPct)) {
					pick = &cands[i]
					break
				}
			}
		}
		if pick == nil {
			continue
		}
		used[pick.ID] = true
		out = append(out, adjustment{Booking: n, Tx: *pick, Amount: amount, Date: date})
	}
	return out
}

// samePayee tells whether planned transaction e is of the payee of a
// booking: by one of the names it goes by, or by its memo, which text, the
// bank name and memo of the booking, matches.
func (m matchRules) samePayee(e ynab.TransactionDetail, names []string, text string) bool {
	return m.anySameName(str(e.PayeeName), names) || m.memoMatches(str(e.Memo), text)
}

// bookingText is the names and the memo of a booking, for memoMatches.
func bookingText(names []string, b ynab.SaveTransaction) string {
	memo, _ := b.Memo.Get()
	return strings.Join(names, " ") + " " + memo
}

// memoWithPurpose is the memo of a planned transaction with the purpose of
// the booking b it stands for after it, unless it holds that already. The ";"
// ends what follows MemoKey. The purpose is cut where both are too long.
func memoWithPurpose(memo string, b ynab.SaveTransaction) string {
	purpose, _ := b.Memo.Get()
	purpose = strings.TrimSpace(purpose)
	switch {
	case purpose == "" || strings.Contains(strings.ToLower(memo), strings.ToLower(purpose)):
		return memo
	case strings.TrimSpace(memo) == "":
		return purpose
	}
	const sep = "; "
	room := maxMemo - len([]rune(memo+sep))
	if room <= 0 {
		return memo
	}
	return memo + sep + bankcsv.Truncate(purpose, room)
}

// memoMatches tells whether the memo of a planned transaction picks out a
// booking by text, its bank name and memo: by what follows MemoKey in the
// memo, a regular expression matched without regard to case (literal text
// where it is none), up to a ";" or the end; or, with MemoReferences, by a
// reference both hold, a word of at least MemoReferenceLength letters and
// digits with a digit in it, such as a customer or contract number.
func (m matchRules) memoMatches(memo, text string) bool {
	if m.memoKeyMatches(memo, text) {
		return true
	}
	if memo == "" || text == "" || !m.MemoReferences {
		return false
	}
	refs := map[string]bool{}
	for _, w := range words(memo) {
		if m.isReference(w) {
			refs[w] = true
		}
	}
	for _, w := range words(text) {
		if refs[w] {
			return true
		}
	}
	return false
}

// memoKeyMatches tells whether what follows MemoKey in memo, up to a ";" or
// the end, matches text.
func (m matchRules) memoKeyMatches(memo, text string) bool {
	if memo == "" || text == "" || m.MemoKey == "" {
		return false
	}
	loc := regexp.MustCompile("(?i)" + regexp.QuoteMeta(m.MemoKey)).FindStringIndex(memo)
	if loc == nil {
		return false
	}
	pat, _, _ := strings.Cut(memo[loc[1]:], ";")
	if pat = strings.TrimSpace(pat); pat == "" {
		return false
	}
	re, err := regexp.Compile("(?i)" + pat)
	if err != nil {
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(pat))
	}
	return re.MatchString(text)
}

// isReference tells whether word w may be a reference: long enough, with a
// digit in it.
func (m matchRules) isReference(w string) bool {
	return len([]rune(w)) >= max(m.MemoReferenceLength, 1) && strings.ContainsFunc(w, unicode.IsDigit)
}

func (m matchRules) anySameName(name string, names []string) bool {
	for _, n := range names {
		if m.sameName(name, n) {
			return true
		}
	}
	return false
}

// bankParty is the counterparty of the bank name of an import: YNAB's bank
// link appends the purpose and the IBAN to it, as in "Klarna Bank AB -
// Purchase at Lidl - IBAN: ...", where Lidl is not whom the booking is of.
func bankParty(name string) string {
	if party, _, ok := strings.Cut(name, " - "); ok && len(words(party)) > 0 {
		return party
	}
	return name
}

// serviceOf is the payment service of payees.services that has the bank
// name; nil for none. Its name stands for any shop.
func (m matchRules) serviceOf(name string) *serviceRule {
	for i, sv := range m.Services {
		if sv.bankName.MatchString(name) {
			return &m.Services[i]
		}
	}
	return nil
}

// shopOf is the shop a booking of that bank name and memo paid by a payment
// service; "" where it is of none, or its memo names no shop.
func (m matchRules) shopOf(name, memo string) string {
	sv := m.serviceOf(name)
	if sv == nil {
		return ""
	}
	if g := sv.shop.FindStringSubmatch(memo); g != nil && len(words(g[1])) > 0 {
		return strings.TrimSpace(g[1])
	}
	return ""
}

// aliases returns the names a booking's payee goes by: those given, and
// with LearnAliases the YNAB payees of earlier imports that had the same
// bank name as the first, the purpose in it left out. The name of a
// payment service teaches none: the next booking may be of another shop.
func (m matchRules) aliases(existing []ynab.TransactionDetail, names ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range names {
		if n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if !m.LearnAliases || len(names) == 0 {
		return out
	}
	name := bankParty(names[0])
	if m.serviceOf(name) != nil {
		return out
	}
	for _, e := range existing {
		if e.Deleted || e.PayeeName == nil || seen[*e.PayeeName] {
			continue
		}
		for _, bank := range []*string{e.ImportPayeeNameOriginal, e.ImportPayeeName} {
			if bank != nil && m.sameName(bankParty(*bank), name) {
				seen[*e.PayeeName] = true
				out = append(out, *e.PayeeName)
				break
			}
		}
	}
	return out
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// spend is an outflow imported now, which may use up an estimate.
type spend struct {
	Date       string
	Memo       string
	Amount     int64
	Payees     []string // the names the payee goes by
	CategoryID string
	// Reserved is the date of the reservation a booking books, "" for
	// others. The reservation stood in the account already: it uses up only
	// estimates dated before it, as one made on its day or later was made
	// with the reservation in view.
	Reserved string `json:",omitempty"`
}

// estimateChange lowers an estimate, or deletes it when it is used up or its
// period is over.
type estimateChange struct {
	Tx     ynab.TransactionDetail
	Amount int64 // the new amount; 0 deletes it
	Used   int64 // what bookings used of it
	Reason string
}

// periods decides until when an estimate stands and whether that is over.
type periods struct {
	// statementDay is the day of the month a card statement closes on, 0 for
	// an account without statements.
	statementDay int
	// lastStatement and nextStatement are the days of the last and the next
	// statement, where the bank said.
	lastStatement, nextStatement string
	// until is the last day the bookings were fetched for.
	until string
	days  int
	// settleDays is how long after the end of a period its bookings come.
	settleDays int
}

// end is the last day an estimate dated date stands for.
func (p periods) end(date string) string {
	if p.statementDay == 0 {
		return addDays(date, p.days)
	}
	if p.lastStatement != "" && p.nextStatement != "" && date > p.lastStatement && date <= p.nextStatement {
		return p.nextStatement
	}
	end := statementEnd(date, p.statementDay)
	// the period the bank closed last, where the day shifted
	if p.lastStatement != "" && date <= p.lastStatement && end >= p.lastStatement {
		return p.lastStatement
	}
	return end
}

// over tells whether the period ending on end is over, so that every booking
// of it has been fetched.
func (p periods) over(end string) bool {
	if p.statementDay != 0 && p.lastStatement != "" {
		return p.lastStatement >= end && p.until >= end
	}
	// Card bookings come a few days after the purchase.
	return p.until >= addDays(end, p.settleDays)
}

// statementEnd is the day the statement closes that holds a purchase on date:
// day of its month, or of the next month when date is later.
func statementEnd(date string, day int) string {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	end := monthDay(d.Year(), d.Month(), day)
	if d.After(end) {
		end = monthDay(d.Year(), d.Month()+1, day)
	}
	return end.Format(time.DateOnly)
}

// monthDay is day of the month, or the last day of a shorter month.
func monthDay(year int, month time.Month, day int) time.Time {
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if day > last {
		day = last
	}
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// useEstimates lets the new outflows use up the estimates of spending they
// fall under: each one an estimate dated on or before it, whose period has
// not ended before it, of the same payee, or else of the same category. What
// an outflow leaves over goes to the next one. Then, with DeleteWhenOver,
// the estimates whose period is over go.
func (m matchRules) useEstimates(spends []spend, existing []ynab.TransactionDetail, p periods) []estimateChange {
	var est []ynab.TransactionDetail
	for _, e := range existing {
		if m.isEstimate(e) && e.TransferAccountID == nil && e.Amount < 0 {
			est = append(est, e)
		}
	}
	sort.SliceStable(est, func(i, j int) bool { return est[i].Date < est[j].Date })
	amounts := make([]int64, len(est))
	for i, e := range est {
		amounts[i] = e.Amount
	}
	used := m.allocate(spends, est, amounts, p)
	var out []estimateChange
	for i, e := range est {
		left := e.Amount - used[i]
		switch {
		case left == 0:
			out = append(out, estimateChange{Tx: e, Amount: 0, Used: used[i], Reason: "used up"})
		case m.DeleteWhenOver && p.over(p.end(e.Date)):
			out = append(out, estimateChange{Tx: e, Amount: 0, Used: used[i], Reason: "period over"})
		case used[i] != 0:
			out = append(out, estimateChange{Tx: e, Amount: left, Used: used[i], Reason: "partly used"})
		}
	}
	return out
}

// allocate shares the outflows out among the estimates, each of them at most
// up to its amount in orig, and returns what each one gets.
func (m matchRules) allocate(spends []spend, est []ynab.TransactionDetail, orig []int64, p periods) []int64 {
	left := append([]int64(nil), orig...)
	spends = append([]spend(nil), spends...)
	sort.SliceStable(spends, func(i, j int) bool { return spends[i].Date < spends[j].Date })
	for _, s := range spends {
		if s.Amount >= 0 {
			continue
		}
		rest := s.Amount
		for _, byPayee := range []bool{true, false} {
			if byPayee && !m.ByPayee || !byPayee && !m.ByCategory {
				continue
			}
			for i, e := range est {
				if rest == 0 {
					break
				}
				if left[i] == 0 || e.Date > s.Date || p.end(e.Date) < s.Date || s.Reserved != "" && e.Date >= s.Reserved {
					continue
				}
				if byPayee && !m.samePayee(e, s.Payees, strings.Join(s.Payees, " ")+" "+s.Memo) {
					continue
				}
				if !byPayee && (s.CategoryID == "" || str(e.CategoryID) != s.CategoryID) {
					continue
				}
				take := max(rest, left[i]) // both negative: the smaller amount
				left[i] -= take
				rest -= take
			}
		}
	}
	used := make([]int64, len(orig))
	for i := range orig {
		used[i] = orig[i] - left[i]
	}
	return used
}

// balanceOn is the balance of an account at the end of date: its balance now
// less the transactions dated later.
func balanceOn(balance int64, txs []ynab.TransactionDetail, date string) int64 {
	for _, t := range txs {
		if !t.Deleted && t.Date > date {
			balance -= t.Amount
		}
	}
	return balance
}

// payment is the planned payment of a statement: an open transfer into the
// card, or a scheduled one that happens once.
type payment struct {
	Tx        *ynab.TransactionDetail          // entered, in the card account
	Scheduled *ynab.ScheduledTransactionDetail // not entered yet
}

// findPayment finds the planned payment of the statement closing on end:
// dated after end and at most window days later.
func findPayment(card string, end string, window int, txs []ynab.TransactionDetail,
	scheduled []ynab.ScheduledTransactionDetail, taken map[string]bool) (payment, bool) {
	last := addDays(end, window)
	for i, t := range txs {
		if open(t) && !taken[t.ID] && t.TransferAccountID != nil && t.Amount > 0 && t.Date > end && t.Date <= last {
			return payment{Tx: &txs[i]}, true
		}
	}
	for i, s := range scheduled {
		if s.Deleted || taken[s.ID] || s.Frequency != "never" || len(s.Subtransactions) > 0 || s.DateNext <= end || s.DateNext > last {
			continue
		}
		into := s.AccountID == card && s.TransferAccountID != nil && s.Amount > 0
		from := s.TransferAccountID != nil && *s.TransferAccountID == card && s.Amount < 0
		if into || from {
			return payment{Scheduled: &scheduled[i]}, true
		}
	}
	return payment{}, false
}
