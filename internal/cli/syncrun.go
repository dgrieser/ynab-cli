package cli

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mittwald/cli-kit/format"
	"github.com/mittwald/cli-kit/notice"

	"github.com/dgrieser/ynab-cli/internal/bankcsv"
	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// change is one change sync made, or would make with --dry-run.
type change struct {
	account, date, payee, what string
	from, to                   int64
}

// syncRun holds what syncing the accounts shares.
type syncRun struct {
	// history are all transactions of card accounts, for
	// cards.estimate_minimum, by account id.
	history map[string][]ynab.TransactionDetail
	// review asks which changes to make, with --review; nil makes all.
	review *reviewer
	// bankNames are the bank names of the bookings transactions of the
	// account synced hold, by id of the transaction.
	bankNames map[string]string
	// added are transactions a dry run takes as entered by YNAB: the other
	// sides of the transfers it entered.
	added  []ynab.TransactionDetail
	a      *app
	c      *ynab.Client
	plan   string
	payees []ynab.Payee
	// cfg is the settings of all accounts; override sets those of the flags
	// over the settings of one account.
	cfg      syncSettings
	override func(*syncSettings)
	// o is the settings of the account being synced, m its rules.
	o syncSettings
	m matchRules
	f fetched
	// prefix starts the import ids of the bookings.
	prefix  string
	from    string
	dry     bool
	changes []change
	sched   []ynab.ScheduledTransactionDetail
	schedOK bool
	// moved holds what changes to transfers did to their other side, and
	// changes made before an account was read, by the id of the transaction.
	// A dry run reads the accounts as a real run would see them.
	moved map[string]movedTx
	// bookedNow holds the planned transactions bookings of this run stand
	// for, imported or, in a dry run, to be.
	bookedNow map[string]bool
	// shifted is what those changes did to the balances of the other
	// accounts, which the account list read before does not show.
	shifted map[string]int64
}

// movedTx is a change of a transaction: deleted, or to amount, and to date
// where not "".
type movedTx struct {
	deleted bool
	amount  int64
	date    string
}

// moveTransfer records a change of transfer t from amount old to amount, nil
// where it was deleted, and to date where not "", for its other side.
func (r *syncRun) moveTransfer(t ynab.TransactionDetail, old int64, amount *int64, date string) {
	if t.TransferTransactionID == nil || t.TransferAccountID == nil {
		return
	}
	if r.moved == nil {
		r.moved, r.shifted = map[string]movedTx{}, map[string]int64{}
	}
	var to int64
	mv := movedTx{deleted: amount == nil, date: date}
	if amount != nil {
		to = *amount
		mv.amount = -to
	}
	r.moved[*t.TransferTransactionID] = mv
	r.shifted[*t.TransferAccountID] -= to - old
}

// shift records a change of the balance of account by amount, made before
// the account was read.
func (r *syncRun) shift(account string, amount int64) {
	if r.moved == nil {
		r.moved, r.shifted = map[string]movedTx{}, map[string]int64{}
	}
	r.shifted[account] += amount
}

// changed records a change of transaction t of account from amount old to
// amount, 0 where it was deleted, made before the account was read.
func (r *syncRun) changed(account string, t ynab.TransactionDetail, old, amount int64) {
	if r.moved == nil {
		r.moved, r.shifted = map[string]movedTx{}, map[string]int64{}
	}
	r.moved[t.ID] = movedTx{deleted: amount == 0, amount: amount}
	r.shifted[account] += amount - old
}

// write runs a request that changes data. With --dry-run the client prints
// it and sends nothing; the run goes on as if it had been made.
func (r *syncRun) write(fn func() error) (bool, error) {
	err := fn()
	if errors.Is(err, ynab.ErrDryRun) {
		r.dry = true
		return false, nil
	}
	return err == nil, err
}

// syncAccounts imports the bookings fetched with import ids that start with
// prefix.
func (a *app) syncAccounts(f fetched, prefix, from string, cfg syncSettings, override func(*syncSettings), review *reviewer) error {
	r := &syncRun{a: a, cfg: cfg, override: override, f: f, prefix: prefix, from: from, bookedNow: map[string]bool{}, review: review}
	accounts := append([]fetchedAccount(nil), f.Accounts...)
	// Cards first: their payments are set before the current account books them.
	sort.SliceStable(accounts, func(i, j int) bool { return accounts[i].Kind == "card" && accounts[j].Kind != "card" })
	var imported []ynab.TransactionDetail
	for _, fa := range accounts {
		if fa.YNABAccount == "" {
			notice.Warnf("%s (%s): not mapped to a YNAB account, left out", fa.ID, fa.Name)
			continue
		}
		if r.c == nil {
			var err error
			if r.c, err = a.api(); err != nil {
				return err
			}
			if r.plan, err = a.planRef(); err != nil {
				return err
			}
			if r.payees, err = a.payeeList(); err != nil {
				return err
			}
		}
		shown, err := r.syncAccount(fa)
		if err != nil {
			return fmt.Errorf("%s: %w", fa.YNABAccount, err)
		}
		imported = append(imported, shown...)
	}
	if a.structured() {
		out := syncResult{Imported: append([]ynab.TransactionDetail{}, imported...), Changes: []changeResult{}}
		for _, ch := range r.changes {
			out.Changes = append(out.Changes, changeResult{Account: ch.account, Date: ch.date, Payee: ch.payee,
				Change: ch.what, From: ch.from, To: ch.to})
		}
		if err := format.Write(a.out, a.output, out); err != nil {
			return err
		}
		if r.dry {
			return ynab.ErrDryRun
		}
		return nil
	}
	if len(r.changes) > 0 {
		verb := "Changed"
		if r.dry {
			verb = "Would change"
		}
		notice.Infof("%s %d planned transactions:", verb, len(r.changes))
		t := a.newTable(column{name: "account"}, column{name: "date"}, column{name: "payee", max: nameWidth},
			column{name: "change"}, column{name: "from", right: true, amount: true}, column{name: "to", right: true, amount: true})
		for _, ch := range r.changes {
			to := ynab.FormatAmount(ch.to, nil)
			if ch.to == 0 {
				to = "deleted"
			}
			t.Append(ch.account, ch.date, ch.payee, ch.what, ynab.FormatAmount(ch.from, nil), to)
		}
		if err := t.Render(); err != nil {
			return err
		}
	}
	if r.dry {
		return ynab.ErrDryRun
	}
	if len(imported) == 0 {
		return nil
	}
	return a.transactionTable(imported)
}

// syncResult is the structured output of sync.
type syncResult struct {
	Imported []ynab.TransactionDetail `json:"imported"`
	Changes  []changeResult           `json:"changes"`
}

type changeResult struct {
	Account string `json:"account"`
	Date    string `json:"date"`
	Payee   string `json:"payee"`
	Change  string `json:"change"`
	From    int64  `json:"from"`
	// To is 0 for a transaction deleted.
	To int64 `json:"to"`
}

// syncAccount imports the bookings of one account and brings what was
// planned in line with them. It returns the transactions it imported.
func (r *syncRun) syncAccount(fa fetchedAccount) ([]ynab.TransactionDetail, error) {
	a := r.a
	acc, err := a.findAccount(fa.YNABAccount)
	if err != nil {
		return nil, err
	}
	o, err := r.cfg.forAccount(acc.Name, fa.YNABAccount)
	if err != nil {
		return nil, err
	}
	r.override(&o)
	if err := o.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", acc.Name, err)
	}
	r.o, r.m = o, o.rules()
	if o.Mode == modePlain {
		return r.syncPlain(acc, fa)
	}
	m := r.m
	rules, _ := o.Payees.aliasRules()
	// The bank names of this account, for the links recovery may keep.
	if r.bankNames, err = r.loadBankNames(acc); err != nil {
		return nil, err
	}
	if err := r.finishAdvances(acc); err != nil {
		return nil, err
	}
	if err := r.dropScheduledCopies(acc); err != nil {
		return nil, err
	}
	if err := r.finishPending(acc); err != nil {
		return nil, err
	}
	// What the bank has only reserved is entered apart, without import id,
	// or left out.
	var reserved, bookings []bankcsv.Booking
	for _, b := range fa.Bookings {
		if b.Reserved {
			if o.Reservations.Enabled {
				if shop := m.shopOf(b.Payee, b.Memo); shop != "" {
					// an alias of the shop goes before one of the service
					if aliasFor(rules, shop) != "" || aliasFor(rules, b.Payee) == "" {
						b.Payee = shop
					}
				}
				reserved = append(reserved, b)
			}
		} else {
			bookings = append(bookings, b)
		}
	}
	fa.Bookings = bookings
	all := importTransactions(r.prefix, acc.ID, [][]bankcsv.Booking{fa.Bookings}, r.from, o.Approved, r.payees)
	// The bank name of each booking, by import id; payees.aliases give
	// some of them the payee to import them to. A purchase paid by a
	// payment service goes by the shop; paidBy keeps the name the bank gave it.
	bankName, paidBy := map[string]string{}, map[string]string{}
	for i, id := range importIDs(r.prefix, fa.Bookings) {
		b := fa.Bookings[i]
		bankName[id] = b.Payee
		if shop := m.shopOf(b.Payee, b.Memo); shop != "" {
			bankName[id], paidBy[id] = shop, b.Payee
		}
	}
	for i, tx := range all {
		id, _ := tx.ImportID.Get()
		if paidBy[id] != "" {
			payee := bankName[id]
			if p := knownPayee(payee, r.payees); p != nil {
				payee = p.Name
			}
			tx = withPayee(tx, payee, r.payees)
			all[i] = tx
		}
		if payee := cmp.Or(aliasFor(rules, bankName[id]), aliasFor(rules, paidBy[id])); payee != "" {
			all[i] = withPayee(tx, payee, r.payees)
		}
	}
	start := r.from
	if start == "" || (len(all) > 0 && earliest(all) < start) {
		if len(all) > 0 {
			start = earliest(all)
		} else {
			start = r.f.Since
		}
	}
	since := addDays(start, -max(o.LookBackDays, o.MatchDays, o.Planned.ExactDays, o.Estimates.Days))
	// Reservations are listed whatever their day: what holds them may be older.
	for _, b := range reserved {
		since = min(since, addDays(b.Date, -max(o.MatchDays, o.Planned.ExactDays)))
	}
	if fa.Kind == "card" {
		// The payments need every transaction after the last statement,
		// which closed at most two months before the end of the fetch.
		since = min(since, addDays(r.f.Until, -62))
		if st := fa.Statement; st != nil && st.LastStatement != "" {
			since = min(since, st.LastStatement)
		}
	}
	res, err := r.c.GetTransactionsByAccount(a.ctx, r.plan, acc.ID, ynab.TransactionFilter{SinceDate: since})
	if err != nil {
		return nil, err
	}
	existing := res.Transactions
	for _, e := range r.added {
		if e.AccountID == acc.ID {
			existing = append(existing, e)
		}
	}
	for i, e := range existing {
		if v, ok := r.moved[e.ID]; ok {
			if v.deleted {
				existing[i].Deleted = true
			} else {
				existing[i].Amount = v.amount
			}
			if v.date != "" {
				existing[i].Date = v.date
			}
		}
	}
	links, err := r.loadLinks(acc)
	if err != nil {
		return nil, err
	}
	// Bookings a review ignored are left out; a review starts after the
	// last transaction reconciled.
	lastReconciled := ""
	if r.review != nil {
		for _, e := range existing {
			if !e.Deleted && e.Cleared == "reconciled" {
				lastReconciled = max(lastReconciled, e.Date)
			}
		}
		if lastReconciled != "" {
			notice.Infof("%s: bookings after %s, the last transaction reconciled", acc.Name, lastReconciled)
		}
	}
	{
		kept := all[:0:0]
		for _, tx := range all {
			imp, _ := tx.ImportID.Get()
			switch {
			case slices.Contains(links[ignoredLink], imp):
			case *tx.Date <= lastReconciled:
				// left out for good: later syncs do not enter it either
				links[ignoredLink] = append(links[ignoredLink], imp)
			default:
				kept = append(kept, tx)
			}
		}
		all = kept
	}
	// The bank name of a booking a transaction without import id holds
	// counts as its import's, for learning aliases.
	for i, e := range existing {
		if n := r.bankNames[e.ID]; n != "" && e.ImportID == nil && e.ImportPayeeNameOriginal == nil {
			existing[i].ImportPayeeNameOriginal = new(n)
		}
	}
	// A transaction that holds a fetched booking and is older than those
	// asked for, as its date was changed since, holds it all the same.
	listed := map[string]bool{}
	for _, e := range existing {
		listed[e.ID] = true
	}
	fetched := map[string]bool{}
	for _, tx := range all {
		id, _ := tx.ImportID.Get()
		fetched[id] = true
	}
	for id, ids := range links {
		if listed[id] || !fetched[heldBy(ids, r.prefix)] {
			continue
		}
		got, err := r.c.GetTransaction(a.ctx, r.plan, id)
		if ynab.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if handCleared(got.Transaction) && got.Transaction.AccountID == acc.ID {
			existing = append(existing, got.Transaction)
		}
	}
	// Transactions up to the last one reconciled hold the bookings left out
	// before: none of them takes a later booking.
	pairWith := existing
	if lastReconciled != "" {
		pairWith = append([]ynab.TransactionDetail(nil), existing...)
		for i := range pairWith {
			// One that holds a booking by its import id or the links holds
			// it still.
			if pairWith[i].Date <= lastReconciled && pairWith[i].ImportID == nil && len(links[pairWith[i].ID]) == 0 {
				pairWith[i].Deleted = true
			}
		}
	}
	pairs := pairImports(all, pairWith, o.MatchDays, r.prefix, links)
	// links as this run leaves them: but for those listed and no longer
	// cleared without import, and with the pairs made now. One not listed
	// may be older than the transactions asked for.
	keep := map[string][]string{}
	for id, ids := range links {
		keep[id] = ids
	}
	for _, e := range existing {
		if !handCleared(e) {
			delete(keep, e.ID)
		}
	}
	for n, i := range pairs {
		if i >= 0 && handCleared(existing[i]) {
			imp, _ := all[n].ImportID.Get()
			keep[existing[i].ID] = withHeld(keep[existing[i].ID], imp)
			if b := bankName[imp]; b != "" {
				r.bankNames[existing[i].ID] = b
			}
		}
	}
	var fresh []ynab.SaveTransaction
	// paired are the transactions that hold a booking already: none of
	// them holds a reservation too.
	paired := map[string]bool{}
	for n, i := range pairs {
		if i < 0 {
			fresh = append(fresh, all[n])
		} else {
			paired[existing[i].ID] = true
		}
	}
	// Bookings the bank has not billed yet, by import id, and the
	// transactions that hold those already in YNAB.
	unbilled := map[string]bool{}
	for i, id := range importIDs(r.prefix, fa.Bookings) {
		if b := fa.Bookings[i].Billed; o.Cards.UnbilledToNext && b != nil && !*b {
			unbilled[id] = true
		}
	}
	for n, i := range pairs {
		if id, _ := all[n].ImportID.Get(); i >= 0 && unbilled[id] {
			unbilled[existing[i].ID] = true
		}
	}
	notice.Infof("%s: %d fetched, %d of them in YNAB already", acc.Name, len(all), len(all)-len(fresh))

	// local is how the account looks after the changes, for the balance
	// of the card at the end of a statement.
	// Of a pair YNAB's bank link matched, where both are listed, it holds
	// the planned side with the import id and the date of the booking: the
	// balance counts the pair once.
	local := map[string]ynab.TransactionDetail{}
	for _, e := range existing {
		if !e.Deleted {
			local[e.ID] = e
		}
	}
	for _, e := range existing {
		if e.Deleted || e.ImportID == nil || e.MatchedTransactionID == nil {
			continue
		}
		if p, ok := local[*e.MatchedTransactionID]; ok && p.ImportID == nil {
			p.ImportID, p.Date = e.ImportID, e.Date
			local[p.ID] = p
			delete(local, e.ID)
			if unbilled[e.ID] {
				unbilled[p.ID] = true
			}
		}
	}
	// A transaction that holds a booking counts on the date of the
	// booking; the booking's id tells it where it is no longer fetched.
	for id, ids := range keep {
		p, ok := local[id]
		if !ok || !handCleared(p) || len(ids) == 0 {
			continue
		}
		imp := heldBy(ids, r.prefix)
		if imp == "" {
			imp = ids[0]
		}
		if parts := strings.Split(imp, ":"); len(parts) > 2 && isDate(parts[2]) {
			p.Date = parts[2]
			local[id] = p
		}
	}
	balance := acc.Balance + r.shifted[acc.ID]

	// What each new booking is: an open transaction booked, a scheduled one
	// due, or new.
	names := make([][]string, len(fresh))
	// Those a planned transaction may go by: an installment paid to a
	// payment service may be planned as such, whatever shop the bank names.
	planNames := make([][]string, len(fresh))
	for i, tx := range fresh {
		imp, _ := tx.ImportID.Get()
		names[i] = m.aliases(existing, bankName[imp], r.payeeName(tx))
		planNames[i] = names[i]
		if n := paidBy[imp]; n != "" {
			planNames[i] = append(slices.Clone(names[i]), n)
		}
	}
	if o.Payees.Services == nil {
		paypal, _ := paypalService.rule()
		for _, tx := range fresh {
			memo, _ := tx.Memo.Get()
			if paypal.bankName.MatchString(bankName[importID(tx)]) && paypal.shop.MatchString(memo) {
				notice.Infof("%s: PayPal bookings go by PayPal, not by the shop; 'ynab setup edit shops' changes that, or keeps it", acc.Name)
				break
			}
		}
	}
	var adjustments []adjustment
	if len(fresh) > 0 {
		// Transfers the other account booked already keep amount and date.
		lo, hi := addDays(earliest(fresh), -max(o.MatchDays, o.Planned.ExactDays)), ""
		for _, tx := range fresh {
			hi = max(hi, addDays(*tx.Date, max(o.MatchDays, o.Planned.ExactDays)))
		}
		var pairable []ynab.TransactionDetail
		fixed := map[string]bool{} // transfers the other account booked
		for _, e := range existing {
			if paired[e.ID] || len(keep[e.ID]) > 0 {
				continue
			}
			if open(e) && e.TransferTransactionID != nil && e.Date >= lo && e.Date <= hi {
				booked, err := r.transferBooked(e)
				if err != nil {
					return nil, err
				}
				if booked {
					fixed[e.ID] = true
				}
			}
			pairable = append(pairable, e)
		}
		// Bookings of the same amount first, then the others; a transfer the
		// other side booked takes a booking of its amount only, and keeps
		// its date.
		used, done := map[string]bool{}, map[int]bool{}
		for _, adj := range m.pairPlanned(fresh, planNames, pairable, o.MatchDays, fa.Kind == "card", false) {
			if fixed[adj.Tx.ID] {
				adj.Date = adj.Tx.Date
			}
			used[adj.Tx.ID], done[adj.Booking] = true, true
			adjustments = append(adjustments, adj)
		}
		var rest []int
		var restTx []ynab.SaveTransaction
		var restNames [][]string
		for i := range fresh {
			if !done[i] {
				rest, restTx, restNames = append(rest, i), append(restTx, fresh[i]), append(restNames, planNames[i])
			}
		}
		var others []ynab.TransactionDetail
		for _, e := range pairable {
			if !fixed[e.ID] && !used[e.ID] {
				others = append(others, e)
			}
		}
		if len(rest) > 0 && o.Planned.Adjust {
			for _, adj := range m.pairPlanned(restTx, restNames, others, o.MatchDays, fa.Kind == "card", true) {
				adj.Booking = rest[adj.Booking]
				adjustments = append(adjustments, adj)
			}
		}
	}
	{
		labels := make([]string, len(adjustments))
		for k, adj := range adjustments {
			labels[k] = bookingLabel(fresh[adj.Booking], bankName[importID(fresh[adj.Booking])]) + styled("", pText("  →  ")) + txLabel(adj.Tx)
		}
		ok, err := r.checklist("Book these transactions with the bookings?", labels)
		if err != nil {
			return nil, err
		}
		var kept []adjustment
		for k, adj := range adjustments {
			if ok[k] {
				kept = append(kept, adj)
			}
		}
		adjustments = kept
	}
	adjusted := map[int]adjustment{}
	for _, adj := range adjustments {
		adjusted[adj.Booking] = adj
	}
	if err := r.loadScheduled(); err != nil {
		return nil, err
	}
	due := r.pairScheduled(acc, fresh, planNames, adjusted, fa.Kind == "card")
	// ignored are the bookings a review said never to enter.
	ignored := map[int]bool{}
	if r.review != nil {
		var idx []int
		for i := range due {
			idx = append(idx, i)
		}
		sort.Ints(idx)
		var labels []string
		for _, i := range idx {
			d := due[i]
			labels = append(labels, bookingLabel(fresh[i], bankName[importID(fresh[i])])+
				styled("  ", pText("  →  scheduled"), pPayee(str(d.s.PayeeName)), pAmount(d.s.Amount), pDate("("+d.date+")")))
		}
		ok, err := r.checklist("Enter these bookings from their schedule?", labels)
		if err != nil {
			return nil, err
		}
		for k, i := range idx {
			if !ok[k] {
				delete(due, i)
			}
		}
		// The rest: entered, taken by a transaction picked, or ignored.
		taken := map[string]bool{}
		for _, adj := range adjustments {
			taken[adj.Tx.ID] = true
		}
		for i, tx := range fresh {
			if _, ok := adjusted[i]; ok || due[i] != nil {
				continue
			}
			var cands []ynab.TransactionDetail
			for _, e := range existing {
				if !e.Deleted && !taken[e.ID] && !paired[e.ID] && len(keep[e.ID]) == 0 && e.ImportID == nil && e.Cleared != "reconciled" &&
					(len(e.Subtransactions) == 0 || e.Amount == *tx.Amount) &&
					(e.Amount < 0) == (*tx.Amount < 0) && dayGap(e.Date, *tx.Date) <= 31 {
					cands = append(cands, e)
				}
			}
			// A transfer the other account booked takes a booking of its
			// amount only, and keeps its date.
			fixedTx := map[string]bool{}
			usable := cands[:0]
			for _, e := range cands {
				booked, err := r.transferBooked(e)
				if err != nil {
					return nil, err
				}
				if booked && e.Amount != *tx.Amount {
					continue
				}
				fixedTx[e.ID] = booked
				usable = append(usable, e)
			}
			cands = usable
			sort.SliceStable(cands, func(x, y int) bool {
				dx, dy := abs(cands[x].Amount-*tx.Amount), abs(cands[y].Amount-*tx.Amount)
				if dx != dy {
					return dx < dy
				}
				return dayGap(cands[x].Date, *tx.Date) < dayGap(cands[y].Date, *tx.Date)
			})
			cands = cands[:min(len(cands), 8)]
			choice, err := r.reviewNew(bookingLabel(tx, bankName[importID(tx)]), *tx.Amount, cands)
			if err != nil {
				return nil, err
			}
			switch {
			case choice == -2:
				ignored[i] = true
				keep[ignoredLink] = append(keep[ignoredLink], importID(tx))
			case choice >= 0:
				e := cands[choice]
				adj := adjustment{Booking: i, Tx: e, Amount: *tx.Amount, Date: *tx.Date, Exact: e.Amount == *tx.Amount}
				if fixedTx[e.ID] {
					adj.Date = e.Date
				}
				adjustments = append(adjustments, adj)
				adjusted[i], taken[e.ID] = adj, true
			}
		}
	}

	// What the bookings spend uses up estimates: those new or due from a
	// schedule, and those that book a reservation, which spent nothing yet.
	var spends []keyedSpend
	noCategory := map[int]bool{} // the amount is too far off the payee's
	for i, tx := range fresh {
		if ignored[i] {
			continue
		}
		imp, _ := tx.ImportID.Get()
		memo, _ := tx.Memo.Get()
		sp := spend{Date: *tx.Date, Amount: *tx.Amount, Payees: names[i], Memo: memo}
		switch adj, ok := adjusted[i]; {
		case ok && isReserved(adj.Tx, m.ReservedMemo):
			sp.Reserved = adj.Tx.Date
			parts := splitParts(adj.Tx)
			if len(parts) == 0 {
				parts = []spendPart{{Amount: *tx.Amount, CategoryID: str(adj.Tx.CategoryID)}}
			}
			for _, p := range parts {
				sp.Amount, sp.CategoryID = p.Amount, p.CategoryID
				spends = append(spends, keyedSpend{Key: imp, Spend: sp})
			}
		case ok:
			// booked as planned
		case due[i] != nil && due[i].inbound:
			// a payment into the card: it spends nothing
		case due[i] != nil:
			sp.CategoryID = str(due[i].s.CategoryID)
			spends = append(spends, keyedSpend{Key: imp, Spend: sp})
		default:
			sp.CategoryID, noCategory[i] = m.lastCategory(names[i], *tx.Amount, existing)
			spends = append(spends, keyedSpend{Key: imp, Spend: sp})
		}
	}
	p := periods{until: r.f.Until, days: o.Estimates.Days, settleDays: o.Estimates.SettleDays}
	if fa.Kind == "card" {
		p.statementDay = o.Cards.StatementDay
		if st := fa.Statement; st != nil {
			// The day of the bank's statements: the later of the two days, as
			// a short month moves a month-end statement to its last day.
			day := 0
			for _, date := range []string{st.NextStatement, st.LastStatement} {
				if d, err := time.Parse(time.DateOnly, date); err == nil {
					day = max(day, d.Day())
				}
			}
			if day > 0 {
				p.statementDay = day
			}
			p.lastStatement, p.nextStatement = st.LastStatement, st.NextStatement
		}
	}
	bookedIDs := map[string]bool{}
	for _, adj := range adjustments {
		bookedIDs[adj.Tx.ID] = true
	}
	var standing []ynab.TransactionDetail // the estimates bookings may use up
	for _, e := range existing {
		if o.Estimates.Enabled && !bookedIDs[e.ID] && m.isEstimate(e) && e.TransferAccountID == nil && e.Amount < 0 {
			standing = append(standing, e)
		}
	}
	var changes []estimateChange
	var unbooked []ynab.TransactionDetail
	if o.Estimates.Enabled {
		for _, e := range existing {
			if !bookedIDs[e.ID] {
				unbooked = append(unbooked, e)
			}
		}
		changes = m.useEstimates(plainSpends(spends), unbooked, p)
		if changes, err = r.reviewEstimates(changes); err != nil {
			return nil, err
		}
	}
	// What the bookings do to the estimates is kept until it is done, so
	// that a run stopped in between is finished by the next one.
	var before []string
	for _, e := range existing {
		before = append(before, e.ID)
	}
	// The reservations the bookings book, by import id of the booking.
	adjustedTx := map[string]string{}
	for _, adj := range adjustments {
		if isReserved(adj.Tx, m.ReservedMemo) {
			imp, _ := fresh[adj.Booking].ImportID.Get()
			adjustedTx[imp] = adj.Tx.ID
		}
	}
	keepPending := len(spends) > 0 && len(standing) > 0 && !a.dryRun
	savePending := func() error {
		if !keepPending {
			return nil
		}
		pd := pending{Spends: spends, Before: before, Adjusted: adjustedTx, Estimates: standing}
		if r.review != nil {
			// Only the changes the review approved, the next run too.
			pd.Reviewed = true
			pd.Approved = map[string]int64{}
			for _, ch := range changes {
				pd.Approved[ch.Tx.ID] = ch.Amount
			}
		}
		return r.savePending(acc, pd, p)
	}
	if err := savePending(); err != nil {
		return nil, err
	}

	// Open transactions take the bookings: cleared, with the amount and
	// date the bank booked.
	var shown []ynab.TransactionDetail
	link := func(txID, imp string) {
		keep[txID] = withHeld(keep[txID], imp)
		if n := bankName[imp]; n != "" {
			r.bankNames[txID] = n
		}
	}
	if len(adjustments) > 0 {
		var body []ynab.SaveTransaction
		for _, adj := range adjustments {
			tx := ynab.SaveTransaction{ID: ynab.Value(adj.Tx.ID), Cleared: new("cleared"), Date: new(adj.Date)}
			if o.Approved {
				tx.Approved = new(true)
			}
			if !adj.Exact {
				tx.Amount = new(adj.Amount)
			}
			if memo := m.ReservedMemo; isReserved(adj.Tx, memo) {
				tx.Memo = ynab.Value(strings.TrimPrefix(str(adj.Tx.Memo), memo)) // the bank's text already
			} else if o.Memo.Purpose {
				if with := memoWithPurpose(str(adj.Tx.Memo), fresh[adj.Booking]); with != str(adj.Tx.Memo) {
					tx.Memo = ynab.Value(with)
				}
			}
			body = append(body, tx)
		}
		var got ynab.SaveTransactionsResult
		ok, err := r.write(func() error {
			var err error
			got, err = r.c.UpdateTransactions(a.ctx, r.plan, ynab.PatchTransactionsWrapper{Transactions: body})
			return err
		})
		if err != nil {
			return nil, err
		}
		if ok {
			shown = append(shown, got.Transactions...)
		}
		for _, adj := range adjustments {
			imp, _ := fresh[adj.Booking].ImportID.Get()
			link(adj.Tx.ID, imp)
			what := "booked"
			switch {
			case isReserved(adj.Tx, m.ReservedMemo):
				what = "reservation, booked"
			case !adj.Exact:
				what = "planned, as booked"
			}
			r.note(acc.Name, adj.Date, str(adj.Tx.PayeeName), what, adj.Tx.Amount, adj.Amount)
			r.bookedNow[adj.Tx.ID] = true
			if adj.Amount != adj.Tx.Amount || adj.Date != adj.Tx.Date {
				r.moveTransfer(adj.Tx, adj.Tx.Amount, new(adj.Amount), adj.Date)
			}
			balance += adj.Amount - adj.Tx.Amount
			e := local[adj.Tx.ID]
			e.Amount, e.Date, e.Cleared = adj.Amount, adj.Date, "cleared"
			local[e.ID] = e
			if unbilled[imp] {
				unbilled[e.ID] = true
			}
		}
		if ok {
			if err := r.saveLinks(acc, keep); err != nil {
				return nil, err
			}
		}
	}

	// The others are entered: from their schedule where one is due, or new,
	// in the category of the payee's latest transaction, or in none where the
	// amount is too far off. Without import id, YNAB matches none of them.
	var create []ynab.SaveTransaction
	var createIdx []int
	for i, tx := range fresh {
		if _, ok := adjusted[i]; ok || ignored[i] {
			continue
		}
		tx.ImportID = ynab.Nullable[string]{}
		if d := due[i]; d != nil {
			s := d.s
			tx.PayeeID, tx.PayeeName = ynab.FromPtr(s.PayeeID), ynab.Nullable[string]{}
			tx.CategoryID, tx.Memo, tx.FlagColor = ynab.FromPtr(s.CategoryID), ynab.FromPtr(s.Memo), ynab.FromPtr(s.FlagColor)
			if o.Memo.Purpose {
				if with := memoWithPurpose(str(s.Memo), fresh[i]); with != str(s.Memo) {
					tx.Memo = ynab.Value(with)
				}
			}
			if d.inbound {
				// the other side of the transfer the schedule pays
				tx.PayeeID, tx.CategoryID = ynab.Value(r.transferPayee(s.AccountID)), ynab.Nullable[string]{}
			}
		} else if cat := spendCategory(spends, fresh[i]); cat != "" {
			tx.CategoryID = ynab.Value(cat)
		} else if noCategory[i] {
			tx.CategoryID = ynab.Null[string]()
		}
		create = append(create, tx)
		createIdx = append(createIdx, i)
	}
	if len(create) > 0 {
		// The schedules go on to their next occurrence once the bookings
		// are entered; a file keeps which until then.
		var advances []schedAdvance
		for _, i := range createIdx {
			if d := due[i]; d != nil {
				imp, _ := fresh[i].ImportID.Get()
				advances = append(advances, schedAdvance{Key: imp, ID: d.s.ID, DateNext: d.date, Amount: d.amount(*fresh[i].Amount)})
			}
		}
		if err := r.saveAdvances(acc, advances, before); err != nil {
			return nil, err
		}
		var got ynab.SaveTransactionsResult
		ok, err := r.write(func() error {
			var err error
			got, err = r.c.CreateTransactions(a.ctx, r.plan, ynab.PostTransactionsWrapper{Transactions: create})
			return err
		})
		if err != nil {
			return nil, err
		}
		ids := createdIDs(create, got.Transactions)
		var clear []string // YNAB gave these a category of its own
		for k, i := range createIdx {
			if noCategory[i] && ids[k] != "" {
				clear = append(clear, ids[k])
			}
		}
		category := map[string]string{}
		for _, t := range got.Transactions {
			if !slices.Contains(clear, t.ID) {
				category[t.ID] = str(t.CategoryID)
			}
		}
		recount := false
		for k, i := range createIdx {
			imp, _ := fresh[i].ImportID.Get()
			id := "new:" + strconv.Itoa(i)
			if ok {
				if id = ids[k]; id == "" {
					continue // not found in the answer: the next run pairs it
				}
			}
			// The category YNAB gave one entered without, for the estimates.
			if cat := category[id]; cat != "" {
				for n := range spends {
					if spends[n].Key == imp && spends[n].Spend.CategoryID == "" {
						spends[n].Spend.CategoryID, recount = cat, true
					}
				}
			}
			link(id, imp)
			tx := create[k]
			local[id] = ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{ID: id, Date: *tx.Date,
				Amount: *tx.Amount, Cleared: "cleared", TransferAccountID: r.transferAccount(tx.PayeeID)}}
			balance += *tx.Amount
			if unbilled[imp] {
				unbilled[id] = true
			}
		}
		if ok {
			if err := r.saveLinks(acc, keep); err != nil {
				return nil, err
			}
			r.clearCategories(got.Transactions, clear)
			shown = append(shown, got.Transactions...)
		}
		notice.Infof("%s: %d entered, %d of them from their schedules", acc.Name, len(create), len(due))
		if recount && o.Estimates.Enabled {
			changes = m.useEstimates(plainSpends(spends), unbooked, p)
			if changes, err = r.reviewEstimates(changes); err != nil {
				return nil, err
			}
			if err := savePending(); err != nil {
				return nil, err
			}
		}
		// One occurrence after another.
		var dueIdx []int
		for _, i := range createIdx {
			if due[i] != nil {
				dueIdx = append(dueIdx, i)
			}
		}
		sort.SliceStable(dueIdx, func(x, y int) bool { return due[dueIdx[x]].date < due[dueIdx[y]].date })
		// Each schedule moves once, past all its occurrences entered.
		var order []*ynab.ScheduledTransactionDetail
		dates, amounts := map[string][]string{}, map[string][]int64{}
		for _, i := range dueIdx {
			d := due[i]
			if _, ok := dates[d.s.ID]; !ok {
				order = append(order, d.s)
			}
			dates[d.s.ID] = append(dates[d.s.ID], d.date)
			amounts[d.s.ID] = append(amounts[d.s.ID], d.amount(*fresh[i].Amount))
			if d.inbound {
				// YNAB enters the paying side too.
				r.shift(d.s.AccountID, -*fresh[i].Amount)
				if a.dryRun {
					r.added = append(r.added, ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{
						ID: "transfer:" + strconv.Itoa(len(r.added)), AccountID: d.s.AccountID, Date: *fresh[i].Date,
						Amount: -*fresh[i].Amount, Cleared: "uncleared", TransferAccountID: new(acc.ID)}})
				}
			} else if t := d.s.TransferAccountID; t != nil {
				// YNAB enters the other side of the transfer too; a dry
				// run takes it as entered.
				r.shift(*t, -*fresh[i].Amount)
				if a.dryRun {
					r.added = append(r.added, ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{
						ID: "transfer:" + strconv.Itoa(len(r.added)), AccountID: *t, Date: *fresh[i].Date,
						Amount: -*fresh[i].Amount, Cleared: "uncleared", TransferAccountID: new(acc.ID)}})
				}
			}
		}
		for _, sc := range order {
			// kept first: a run stopped after the schedule moved would
			// not know of the occurrences any more
			if err := r.noteEntered(acc, sc, dates[sc.ID]); err != nil {
				return nil, err
			}
			if err := r.advanceScheduled(acc, sc, dates[sc.ID], amounts[sc.ID]); err != nil {
				return nil, err
			}
		}
		r.clearAdvances(acc)
	}
	if !a.dryRun {
		if err := r.saveLinks(acc, keep); err != nil {
			return nil, err
		}
	}

	// Estimates of spending are used up, or go when their period is over.
	for _, ch := range changes {
		if err := r.applyEstimate(acc.Name, ch.Tx, ch.Amount, "estimate "+ch.Reason); err != nil {
			return nil, err
		}
		if ch.Amount == 0 {
			delete(local, ch.Tx.ID)
		} else {
			e := local[ch.Tx.ID]
			e.Amount = ch.Amount
			local[e.ID] = e
		}
		balance += ch.Amount - ch.Tx.Amount
	}
	if !a.dryRun {
		r.clearPending(acc)
	}

	// The transactions as this run left them: estimates used up, bookings
	// imported.
	current := make([]ynab.TransactionDetail, 0, len(local))
	for _, t := range local {
		current = append(current, t)
	}
	sort.Slice(current, func(i, j int) bool {
		if current[i].Date != current[j].Date {
			return current[i].Date < current[j].Date
		}
		return current[i].ID < current[j].ID
	})
	resv, err := r.syncReserved(acc, reserved, fa.Reservations, current, rules, func(id string) bool { return r.bookedNow[id] || paired[id] || len(keep[id]) > 0 })
	if err != nil {
		return nil, err
	}
	for _, t := range resv.added {
		local[t.ID] = t
		balance += t.Amount
	}
	for _, t := range resv.dropped {
		delete(local, t.ID)
		balance -= t.Amount
	}
	// A reservation is billed by a statement to come.
	if o.Cards.UnbilledToNext {
		for _, t := range append(resv.added, resv.kept...) {
			unbilled[t.ID] = true
		}
	}
	if len(reserved) > 0 {
		notice.Infof("%s: %d reserved by the bank, %d entered now, %d reservations dropped", acc.Name,
			len(reserved), len(resv.added), len(resv.dropped))
	}

	if fa.Kind == "card" && o.Cards.SettlePayments {
		txs := make([]ynab.TransactionDetail, 0, len(local))
		for _, t := range local {
			txs = append(txs, t)
		}
		sort.Slice(txs, func(i, j int) bool { return txs[i].Date < txs[j].Date })
		if err := r.settlePayments(acc, fa, p, balance, txs, unbilled, since); err != nil {
			return nil, err
		}
	}
	return shown, nil
}

// settlePayments sets the planned payments of the last statement and of the
// running one to what the card owes at their ends.
// unbilled holds the import ids of the bookings the bank has not billed
// yet, and the ids of the transactions that hold them.
func (r *syncRun) settlePayments(acc ynab.Account, fa fetchedAccount, p periods, balance int64,
	txs []ynab.TransactionDetail, unbilled map[string]bool, since string) error {
	a := r.a
	last := p.lastStatement
	if last == "" {
		// the last statement day before the end of the fetch
		last = statementEnd(addDays(r.f.Until, -31), p.statementDay)
		if next := statementEnd(addDays(last, 1), p.statementDay); next <= r.f.Until {
			last = next
		}
	}
	next := statementEnd(addDays(last, 1), p.statementDay)
	if p.nextStatement > last {
		next = p.nextStatement
	}
	if err := r.loadScheduled(); err != nil {
		return err
	}
	taken := map[string]bool{} // a payment pays one statement
	today := now().Format(time.DateOnly)
	for _, end := range []string{last, next} {
		owed := -(balanceOn(balance, txs, end) + scheduledBy(acc.ID, r.sched, end))
		if end == last {
			// Bookings the bank has not billed yet belong to the next
			// statement, though dated before the end of the last.
			for _, t := range txs {
				if !t.Deleted && t.Date <= end && (unbilled[t.ID] || t.ImportID != nil && unbilled[*t.ImportID]) {
					owed += t.Amount
				}
			}
		}
		what, basis := "card payment, statement", ""
		if !p.over(end) {
			what = "card payment, estimate"
		}
		// A statement that closes after today is planned at no less than
		// the card was used for in the statements before. On its closing
		// day a statement holds nearly all it bills: the bookings alone
		// tell its amount better than the months before.
		if end > today {
			least, n, err := r.spendingFloor(acc, last, p.statementDay, txs, since)
			if err != nil {
				return err
			}
			if least > owed {
				owed = least
				what = "card payment, estimate"
				basis = fmt.Sprintf(", %s of %d statements", r.o.Cards.EstimateMinimum, n)
			}
		}
		if st := fa.Statement; st != nil && st.Balance != nil && st.BalanceDate == end && -*st.Balance != owed {
			notice.Warnf("%s: the bank says %s at the statement of %s, YNAB %s: check the account",
				acc.Name, ynab.FormatAmount(*st.Balance, nil), end, ynab.FormatAmount(-owed, nil))
		}
		pay, ok := findPayment(acc.ID, end, r.o.Cards.PaymentDays, txs, r.sched, taken)
		if !ok {
			if r.o.Cards.CreatePayments && owed > 0 {
				s, err := r.createPayment(acc, end, owed, txs, what, basis, taken)
				if err != nil {
					return err
				}
				if s != nil {
					taken[s.ID] = true
				}
			}
			continue
		}
		if pay.Tx != nil {
			taken[pay.Tx.ID] = true
			// One the paying account booked already stays as it is.
			if booked, err := r.transferBooked(*pay.Tx); err != nil {
				return err
			} else if booked {
				notice.Infof("%s: the payment of %s is booked by the paying account: left as it is", acc.Name, end)
				continue
			}
		} else {
			taken[pay.Scheduled.ID] = true
		}
		if owed <= 0 {
			// Nothing owed: the planned payment goes.
			if ok, err := r.approve(styled("", pAccount(acc.Name), pText(": drop the planned payment of the statement of "), pDate(end), pText(", nothing owed"))); err != nil || !ok {
				if err != nil {
					return err
				}
				continue
			}
			if err := r.dropPayment(acc, pay, what+" "+end+", nothing owed"); err != nil {
				return err
			}
			if pay.Tx != nil {
				balance -= pay.Tx.Amount
				pay.Tx.Deleted = true
				r.moveTransfer(*pay.Tx, pay.Tx.Amount, nil, "")
			} else {
				pay.Scheduled.Deleted = true
			}
			continue
		}
		switch {
		case pay.Tx != nil:
			if pay.Tx.Amount == owed {
				continue
			}
			if ok, err := r.approve(styled("", pAccount(acc.Name), pText(": payment of the statement of "), pDate(end),
				pText("  "), pAmount(pay.Tx.Amount), pText(" → "), pAmount(owed))); err != nil || !ok {
				if err != nil {
					return err
				}
				continue
			}
			body := ynab.PatchTransactionsWrapper{Transactions: []ynab.SaveTransaction{
				{ID: ynab.Value(pay.Tx.ID), Amount: new(owed)}}}
			if _, err := r.write(func() error { _, err := r.c.UpdateTransactions(a.ctx, r.plan, body); return err }); err != nil {
				return err
			}
			r.note(acc.Name, pay.Tx.Date, str(pay.Tx.PayeeName), what+" "+end+basis, pay.Tx.Amount, owed)
			// The next statement's debt counts this payment.
			balance += owed - pay.Tx.Amount
			r.moveTransfer(*pay.Tx, pay.Tx.Amount, new(owed), "")
			pay.Tx.Amount = owed
		case pay.Scheduled != nil:
			s := pay.Scheduled
			want := owed
			if s.AccountID != acc.ID {
				want = -owed // planned from the paying account
			}
			date := s.DateNext
			if d := r.paymentDate(end); d != "" && d != date && d > max(r.f.Until, now().Format(time.DateOnly)) {
				date = d // a scheduled transaction lies ahead
			}
			if s.Amount == want && date == s.DateNext {
				continue
			}
			if ok, err := r.approve(styled("", pAccount(acc.Name), pText(": scheduled payment of the statement of "), pDate(end),
				pText("  "), pAmount(s.Amount), pText(" on "), pDate(s.DateNext), pText(" → "), pAmount(want), pText(" on "), pDate(date))); err != nil || !ok {
				if err != nil {
					return err
				}
				continue
			}
			body := ynab.ScheduledTransactionWrapper{ScheduledTransaction: ynab.SaveScheduledTransaction{
				AccountID:  s.AccountID,
				Date:       date,
				Amount:     new(want),
				PayeeID:    ynab.FromPtr(s.PayeeID),
				CategoryID: ynab.FromPtr(s.CategoryID),
				Memo:       ynab.FromPtr(s.Memo),
				FlagColor:  ynab.FromPtr(s.FlagColor),
				Frequency:  new(s.Frequency),
			}}
			if _, err := r.write(func() error {
				_, err := r.c.UpdateScheduledTransaction(a.ctx, r.plan, s.ID, body)
				return err
			}); err != nil {
				return err
			}
			change := what + " " + end + " (scheduled)"
			if date != s.DateNext {
				change += ", moved from " + s.DateNext
			}
			r.note(s.AccountName, date, str(s.PayeeName), change+basis, s.Amount, want)
			s.Amount, s.DateNext = want, date
		}
	}
	return nil
}

// paymentDate is the day the bank takes the payment of the statement of end:
// cards.payment_offset_days after it, or the first cards.payment_day after
// it, or the next working day, or the one before where the next could lie
// past cards.payment_days; "" where neither is set.
func (r *syncRun) paymentDate(end string) string {
	d, ok := dueDate(end, r.o.Cards.PaymentOffsetDays, r.o.Cards.PaymentDay)
	if !ok {
		return ""
	}
	shift := func(step int) time.Time {
		w := d
		for w.Weekday() == time.Saturday || w.Weekday() == time.Sunday {
			w = w.AddDate(0, 0, step)
		}
		return w
	}
	last := addDays(end, r.o.Cards.PaymentDays)
	if d.Format(time.DateOnly) > last {
		// sync would not find it there
		notice.Warnf("cards.payment_day %d lies more than cards.payment_days %d after the statement of %s: the planned date stays",
			r.o.Cards.PaymentDay, r.o.Cards.PaymentDays, end)
		return ""
	}
	if w := shift(1).Format(time.DateOnly); w <= last {
		return w
	}
	// the working day before: after the window, sync would no longer find
	// it; none where that is not after the statement either
	if w := shift(-1).Format(time.DateOnly); w > end {
		return w
	}
	return ""
}

// dropPayment deletes a planned payment.
func (r *syncRun) dropPayment(acc ynab.Account, pay payment, what string) error {
	a := r.a
	if pay.Tx != nil {
		if _, err := r.write(func() error { _, err := r.c.DeleteTransaction(a.ctx, r.plan, pay.Tx.ID); return err }); err != nil {
			return err
		}
		r.note(acc.Name, pay.Tx.Date, str(pay.Tx.PayeeName), what, pay.Tx.Amount, 0)
		return nil
	}
	s := pay.Scheduled
	if _, err := r.write(func() error { _, err := r.c.DeleteScheduledTransaction(a.ctx, r.plan, s.ID); return err }); err != nil {
		return err
	}
	r.note(s.AccountName, s.DateNext, str(s.PayeeName), what+" (scheduled)", s.Amount, 0)
	return nil
}

// scheduledBy is what the scheduled transactions of a card, and the
// scheduled payments into it, add to its balance up to end: each of their
// occurrences not entered yet, from the next one on, whatever its date.
func scheduledBy(card string, sched []ynab.ScheduledTransactionDetail, end string) int64 {
	var sum int64
	for _, s := range sched {
		if s.Deleted {
			continue
		}
		var amount int64
		switch {
		case s.AccountID == card:
			amount = s.Amount
		case s.TransferAccountID != nil && *s.TransferAccountID == card:
			amount = -s.Amount
		default:
			// parts of a split of another account that go to the card
			for _, sub := range s.Subtransactions {
				if !sub.Deleted && sub.TransferAccountID != nil && *sub.TransferAccountID == card {
					amount -= sub.Amount
				}
			}
			if amount == 0 {
				continue
			}
		}
		sum += amount * int64(len(occurrences(s, end)))
	}
	return sum
}

// occurrences are the dates of scheduled transaction s from its next one up
// to end.
func occurrences(s ynab.ScheduledTransactionDetail, end string) []string {
	first, err := time.Parse(time.DateOnly, s.DateFirst)
	if err != nil {
		first, err = time.Parse(time.DateOnly, s.DateNext)
	}
	next, err2 := time.Parse(time.DateOnly, s.DateNext)
	if err != nil || err2 != nil {
		return nil
	}
	// Frequencies in months keep the day of the first occurrence, as far
	// as the month has it.
	months := map[string]int{"monthly": 1, "everyOtherMonth": 2, "every3Months": 3, "every4Months": 4,
		"twiceAYear": 6, "yearly": 12, "everyOtherYear": 24}
	days := map[string]int{"daily": 1, "weekly": 7, "everyOtherWeek": 14, "every4Weeks": 28}
	var out []string
	for d, n := next, 0; d.Format(time.DateOnly) <= end && n < 400; n++ {
		out = append(out, d.Format(time.DateOnly))
		switch {
		case s.Frequency == "never":
			return out
		case months[s.Frequency] > 0:
			m := months[s.Frequency]
			k := (d.Year()*12 + int(d.Month()) - first.Year()*12 - int(first.Month())) / m
			total := first.Year()*12 + int(first.Month()) - 1 + (k+1)*m
			d = monthDay(total/12, time.Month(total%12+1), first.Day())
		case days[s.Frequency] > 0:
			d = d.AddDate(0, 0, days[s.Frequency])
		case s.Frequency == "twiceAMonth":
			// on the day of the first and 15 days from it, in each month
			lo, hi := first.Day(), first.Day()+15
			if lo > 15 {
				lo, hi = lo-15, lo
			}
			if h := monthDay(d.Year(), d.Month(), hi); h.After(d) {
				d = h
			} else {
				d = monthDay(d.Year(), d.Month()+1, lo)
			}
		default:
			return out
		}
	}
	return out
}

// applyEstimate sets an estimate to amount, or deletes it for 0.
func (r *syncRun) applyEstimate(account string, e ynab.TransactionDetail, amount int64, what string) error {
	a := r.a
	var err error
	if amount == 0 {
		_, err = r.write(func() error { _, err := r.c.DeleteTransaction(a.ctx, r.plan, e.ID); return err })
	} else {
		body := ynab.PatchTransactionsWrapper{Transactions: []ynab.SaveTransaction{{ID: ynab.Value(e.ID), Amount: new(amount)}}}
		_, err = r.write(func() error { _, err := r.c.UpdateTransactions(a.ctx, r.plan, body); return err })
	}
	if err != nil {
		return err
	}
	r.note(account, e.Date, str(e.PayeeName), what, e.Amount, amount)
	return nil
}

func (r *syncRun) note(account, date, payee, what string, from, to int64) {
	r.changes = append(r.changes, change{account: account, date: date, payee: payee, what: what, from: from, to: to})
}

// payeeName is the payee of a transaction to import, by name.
func (r *syncRun) payeeName(tx ynab.SaveTransaction) string {
	if n, ok := tx.PayeeName.Get(); ok {
		return n
	}
	if id, ok := tx.PayeeID.Get(); ok {
		for _, p := range r.payees {
			if p.ID == id {
				return p.Name
			}
		}
	}
	return ""
}

// transferBooked tells whether the other side of transfer t is booked:
// cleared, reconciled, imported or matched.
func (r *syncRun) transferBooked(t ynab.TransactionDetail) (bool, error) {
	if t.TransferTransactionID == nil {
		return false, nil
	}
	if v, ok := r.moved[*t.TransferTransactionID]; ok && v.deleted {
		return false, nil // deleted by this run
	}
	if r.bookedNow[*t.TransferTransactionID] {
		return true, nil
	}
	got, err := r.c.GetTransaction(r.a.ctx, r.plan, *t.TransferTransactionID)
	if ynab.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	o := got.Transaction
	return !o.Deleted && (o.Cleared != "uncleared" || o.ImportID != nil || o.MatchedTransactionID != nil), nil
}

// aliasFor is the payee payees.aliases give a bank name; "" for none.
func aliasFor(rules []aliasRule, name string) string {
	if name == "" {
		return ""
	}
	for _, a := range rules {
		if a.re.MatchString(name) {
			return a.payee
		}
	}
	return ""
}

// withPayee imports tx to the payee of that name: the one YNAB has, or a
// new one.
func withPayee(tx ynab.SaveTransaction, name string, payees []ynab.Payee) ynab.SaveTransaction {
	tx.PayeeID, tx.PayeeName = ynab.Nullable[string]{}, ynab.Nullable[string]{}
	for _, p := range payees {
		if p.TransferAccountID == nil && !p.Deleted && strings.EqualFold(p.Name, name) {
			tx.PayeeID = ynab.Value(p.ID)
			return tx
		}
	}
	tx.PayeeName = ynab.Value(bankcsv.Truncate(name, maxPayeeName))
	return tx
}

// lastCategory is the category of the latest transaction of a payee by one
// of names: the one YNAB gives a new transaction of it. "" where none has one.
// It is "" and tooFar true where amount says it is something else: more than
// MaxFactor times the largest of the payee in that category, or, the other
// way round (a refund), more than RefundFactor times; 0 lets any amount pass.
func (m matchRules) lastCategory(names []string, amount int64, existing []ynab.TransactionDetail) (cat string, tooFar bool) {
	date := ""
	var same []ynab.TransactionDetail
	for _, e := range existing {
		if e.Deleted || e.CategoryID == nil || !m.anySameName(str(e.PayeeName), names) {
			continue
		}
		same = append(same, e)
		if e.Date >= date {
			cat, date = *e.CategoryID, e.Date
		}
	}
	if cat == "" {
		return "", false
	}
	for _, e := range same {
		if *e.CategoryID != cat {
			continue
		}
		factor := m.RefundFactor
		if (e.Amount < 0) == (amount < 0) {
			factor = m.MaxFactor
		}
		if factor == 0 || abs(amount) <= abs(e.Amount)*int64(factor) {
			return cat, false
		}
	}
	return "", true
}

// clearCategories takes the category YNAB gave the transactions of ids on
// its own, by their payee, off again. They are entered: one that keeps its
// category is worth a warning, not a failed run.
func (r *syncRun) clearCategories(created []ynab.TransactionDetail, ids []string) {
	for i, t := range created {
		if t.CategoryID == nil || !slices.Contains(ids, t.ID) {
			continue
		}
		if _, err := r.write(func() error {
			_, err := r.c.UpdateTransaction(r.a.ctx, r.plan, t.ID,
				ynab.PutTransactionWrapper{Transaction: ynab.SaveTransaction{CategoryID: ynab.Null[string]()}})
			return err
		}); err != nil {
			notice.Warnf("%s: the category YNAB guessed stays, check it: %v", txLabel(t), err)
			continue
		}
		created[i].CategoryID, created[i].CategoryName = nil, nil
	}
}

// createPayment plans the payment of the statement that ends on end, of
// owed, as a transfer scheduled once from the paying account: on the day
// the bank takes it, else at the end of cards.payment_days. None where that
// day is not ahead, or no account pays the card.
func (r *syncRun) createPayment(acc ynab.Account, end string, owed int64, txs []ynab.TransactionDetail,
	what, basis string, taken map[string]bool) (*ynab.ScheduledTransactionDetail, error) {
	// A payment booked already, or entered or scheduled in any way, pays it.
	last := addDays(end, r.o.Cards.PaymentDays)
	for _, t := range txs {
		if !t.Deleted && !taken[t.ID] && t.TransferAccountID != nil && t.Amount > 0 && t.Date > end && t.Date <= last {
			return nil, nil
		}
	}
	for _, sc := range r.sched {
		if taken[sc.ID] {
			continue // pays another statement
		}
		into := sc.AccountID == acc.ID && sc.TransferAccountID != nil && sc.Amount > 0
		from := sc.TransferAccountID != nil && *sc.TransferAccountID == acc.ID && sc.Amount < 0
		for _, sub := range sc.Subtransactions {
			// a part of a split that pays the card
			from = from || !sub.Deleted && sub.TransferAccountID != nil && *sub.TransferAccountID == acc.ID && sub.Amount < 0
		}
		if sc.Deleted || !into && !from {
			continue
		}
		for _, d := range occurrences(sc, last) {
			if d > end {
				return nil, nil
			}
		}
	}
	date := r.paymentDate(end)
	if date == "" {
		date = addDays(end, r.o.Cards.PaymentDays)
	}
	if date <= max(r.f.Until, now().Format(time.DateOnly)) {
		notice.Warnf("%s: no payment planned for the statement of %s", acc.Name, end)
		return nil, nil
	}
	payer, err := r.payingAccount(acc, txs)
	if err != nil || payer == nil {
		return nil, err
	}
	if ok, err := r.approve(styled("", pAccount(acc.Name), pText(": plan the payment of the statement of "), pDate(end),
		pText(", "), pAmount(-owed), pText(" from "), pAccount(payer.Name), pText(" on "), pDate(date))); err != nil || !ok {
		return nil, err
	}
	if acc.TransferPayeeID == nil {
		return nil, nil
	}
	d, _ := time.Parse(time.DateOnly, end)
	memo := "Abrechnung " + d.Format("02.01.")
	body := ynab.ScheduledTransactionWrapper{ScheduledTransaction: ynab.SaveScheduledTransaction{
		AccountID: payer.ID,
		Date:      date,
		Amount:    new(-owed),
		PayeeID:   ynab.Value(*acc.TransferPayeeID),
		Memo:      ynab.Value(memo),
		Frequency: new("never"),
	}}
	var got ynab.ScheduledTransactionDetail
	ok, err := r.write(func() error {
		var err error
		got, err = r.c.CreateScheduledTransaction(r.a.ctx, r.plan, body)
		return err
	})
	if err != nil {
		return nil, err
	}
	if !ok {
		got = ynab.ScheduledTransactionDetail{ID: "new-payment:" + end}
	}
	got.AccountID, got.AccountName, got.DateNext, got.Frequency = payer.ID, payer.Name, date, "never"
	got.Amount, got.TransferAccountID, got.Memo = -owed, new(acc.ID), new(memo)
	r.sched = append(r.sched, got)
	r.note(payer.Name, date, "Transfer : "+acc.Name, what+" "+end+" (scheduled, new)"+basis, 0, -owed)
	return &r.sched[len(r.sched)-1], nil
}

// payingAccount is the account that pays card acc: cards.payment_account,
// else the one of its latest payment. None, with a warning, where neither
// tells.
func (r *syncRun) payingAccount(acc ynab.Account, txs []ynab.TransactionDetail) (*ynab.Account, error) {
	accounts, err := r.a.accounts()
	if err != nil {
		return nil, err
	}
	want, date := r.o.Cards.PaymentAccount, ""
	byID := map[string]ynab.Account{}
	for _, a := range accounts {
		byID[a.ID] = a
	}
	if want == "" {
		// The payments listed, else all of the card.
		// A payment booked: cleared, or imported.
		paid := func(t ynab.TransactionDetail) bool {
			return !t.Deleted && t.TransferAccountID != nil && t.Amount > 0 && (t.Cleared != "uncleared" || t.ImportID != nil)
		}
		found := false
		for _, t := range txs {
			found = found || paid(t)
		}
		if !found {
			res, err := r.c.GetTransactionsByAccount(r.a.ctx, r.plan, acc.ID, ynab.TransactionFilter{})
			if err != nil {
				return nil, err
			}
			txs = res.Transactions
		}
		for _, t := range txs {
			if paid(t) && t.Date >= date {
				if a, ok := byID[*t.TransferAccountID]; ok && !a.Closed && !a.Deleted {
					want, date = a.Name, t.Date
				}
			}
		}
	}
	for _, a := range accounts {
		if want != "" && strings.EqualFold(a.Name, want) && !a.Closed && !a.Deleted && a.ID != acc.ID {
			return &a, nil
		}
	}
	if want == "" {
		notice.Warnf("%s: no account pays the card yet: set cards.payment_account to plan its payments", acc.Name)
	} else {
		notice.Warnf("%s: cards.payment_account %q is no open account", acc.Name, want)
	}
	return nil, nil
}

// importID is the import id of a booking.
func importID(tx ynab.SaveTransaction) string {
	id, _ := tx.ImportID.Get()
	return id
}

// dueDate is the day offset days after the statement of end, or the first
// day of the month day after it; false where neither is set.
func dueDate(end string, offset, day int) (time.Time, bool) {
	e, err := time.Parse(time.DateOnly, end)
	if err != nil {
		return time.Time{}, false
	}
	switch {
	case day > 0:
		d := monthDay(e.Year(), e.Month(), day)
		if !d.After(e) {
			d = monthDay(e.Year(), e.Month()+1, day)
		}
		return d, true
	case offset > 0:
		return e.AddDate(0, 0, offset), true
	}
	return time.Time{}, false
}

// spendingFloor is the least the payment of a statement still running is
// planned at: the average or the median of what the card was used for, as
// booked, in the cards.estimate_months statements up to last, and how many there were;
// 0 where cards.estimate_minimum is off or no statement is known. local are
// the transactions of the account from since on, as this run left them.
func (r *syncRun) spendingFloor(acc ynab.Account, last string, day int, local []ynab.TransactionDetail, since string) (int64, int, error) {
	o := r.o.Cards
	if o.EstimateMinimum == "" || o.EstimateMinimum == estimateNone || day == 0 {
		return 0, 0, nil
	}
	ends := []string{last}
	for len(ends) <= o.EstimateMonths {
		e, err := time.Parse(time.DateOnly, ends[len(ends)-1])
		if err != nil {
			return 0, 0, nil
		}
		ends = append(ends, monthDay(e.Year(), e.Month()-1, day).Format(time.DateOnly))
	}
	if r.history == nil {
		r.history = map[string][]ynab.TransactionDetail{}
	}
	txs, ok := r.history[acc.ID]
	if !ok {
		// all of them: the first tells how old the account is
		res, err := r.c.GetTransactionsByAccount(r.a.ctx, r.plan, acc.ID, ynab.TransactionFilter{})
		if err != nil {
			return 0, 0, err
		}
		txs = res.Transactions
		r.history[acc.ID] = txs
	}
	// The transactions this run fetched, from since on as YNAB stores
	// them, are as the run left them, a dry run too: entered, changed, and
	// gone where deleted or counted with their pair.
	mine := make(map[string]ynab.TransactionDetail, len(local))
	for _, t := range local {
		mine[t.ID] = t
	}
	// Of a pair YNAB's bank link matched, both listed, one counts: the
	// planned side, on the date of the booking.
	held := map[string]bool{}
	for _, t := range txs {
		held[t.ID] = !t.Deleted
	}
	booked := map[string]string{}
	for _, t := range txs {
		if !t.Deleted && t.ImportID != nil && t.MatchedTransactionID != nil && held[*t.MatchedTransactionID] {
			booked[*t.MatchedTransactionID] = t.Date
		}
	}
	var merged []ynab.TransactionDetail
	seen := map[string]bool{}
	for _, t := range txs {
		if l, ok := mine[t.ID]; ok {
			if d, ok := booked[t.ID]; ok {
				l.Date = d // its booking lies before since
			}
			merged, seen[t.ID] = append(merged, l), true
			continue
		}
		if t.Date >= since {
			continue // fetched, and gone
		}
		if t.ImportID != nil && t.MatchedTransactionID != nil && held[*t.MatchedTransactionID] {
			continue
		}
		if d, ok := booked[t.ID]; ok {
			t.Date = d
		}
		merged = append(merged, t)
	}
	for _, t := range local {
		if !seen[t.ID] {
			merged, seen[t.ID] = append(merged, t), true
		}
	}
	// A pair across since: the booking this run holds counts, not the
	// planned side before.
	matched := map[string]bool{}
	for _, t := range merged {
		if seen[t.ID] && t.ImportID != nil && t.MatchedTransactionID != nil {
			matched[*t.MatchedTransactionID] = true
		}
	}
	kept := merged[:0]
	for _, t := range merged {
		if !matched[t.ID] || seen[t.ID] {
			kept = append(kept, t)
		}
	}
	merged = kept
	txs = merged
	first := ""
	for _, t := range txs {
		if !t.Deleted && (first == "" || t.Date < first) {
			first = t.Date
		}
	}
	var spent []int64
	for k := 0; k+1 < len(ends); k++ {
		from, to := ends[k+1], ends[k] // (from, to]
		if first == "" || first > from {
			break // the account is younger than the statement
		}
		var sum int64
		for _, t := range txs {
			// uncleared: an estimate or a plan the bank never booked
			if t.Deleted || t.Cleared == "uncleared" || t.Date <= from || t.Date > to {
				continue
			}
			if len(t.Subtransactions) == 0 {
				if t.TransferAccountID == nil {
					sum -= t.Amount
				}
				continue
			}
			for _, sub := range t.Subtransactions {
				if !sub.Deleted && sub.TransferAccountID == nil {
					sum -= sub.Amount
				}
			}
		}
		spent = append(spent, sum)
	}
	if len(spent) == 0 {
		return 0, 0, nil
	}
	if o.EstimateMinimum == estimateMedian {
		slices.Sort(spent)
		m := len(spent) / 2
		if len(spent)%2 == 1 {
			return cents(spent[m]), len(spent), nil
		}
		return cents((spent[m-1] + spent[m]) / 2), len(spent), nil
	}
	var sum int64
	for _, v := range spent {
		sum += v
	}
	return cents(sum / int64(len(spent))), len(spent), nil
}

// cents rounds milliunits up to whole cents.
func cents(milli int64) int64 {
	if r := milli % 10; r > 0 {
		return milli + 10 - r
	}
	return milli
}

// transferPayee is the id of the payee that transfers to the account, "" for
// none.
func (r *syncRun) transferPayee(account string) string {
	for _, p := range r.payees {
		if p.TransferAccountID != nil && *p.TransferAccountID == account && !p.Deleted {
			return p.ID
		}
	}
	return ""
}

// transferAccount is the account a transfer to the payee goes to, or nil.
func (r *syncRun) transferAccount(payee ynab.Nullable[string]) *string {
	id, ok := payee.Get()
	if !ok {
		return nil
	}
	for _, p := range r.payees {
		if p.ID == id {
			return p.TransferAccountID
		}
	}
	return nil
}
