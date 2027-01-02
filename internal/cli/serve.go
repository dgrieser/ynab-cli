package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/web"
	"github.com/dgrieser/ynab-cli/internal/ynab"
	"github.com/mittwald/cli-kit/notice"
)

// webMonths is how many months the pages show at most: each is a request of
// every sync, and YNAB allows 200 an hour.
const webMonths = 12

// webSettings are those of the pages of 'ynab serve', under web in
// config.yaml.
type webSettings struct {
	// Account and Card are the two accounts shown, by name or id.
	Account string `yaml:"account"`
	Card    string `yaml:"card"`
	// Spending are the categories of the daily spending, by the start of
	// their names, which is what the pages call them.
	Spending []string `yaml:"spending,omitempty"`
	// StatementDay is the day of the month the card's statement closes on.
	StatementDay int `yaml:"statement_day,omitempty"`
	// UntilStatement is the most to spend by card up to the statement, by
	// month.
	UntilStatement map[string]string `yaml:"until_statement,omitempty"`
	// FirstMonth is the first month to show, by default the current one.
	FirstMonth string `yaml:"first_month,omitempty"`
}

var basePath = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*$`)

// webSnapshotPath is the file the sync keeps the data of the pages in.
func webSnapshotPath() (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "web.json"), nil
}

func (a *app) serveCommand() *cobra.Command {
	var listen, base string
	var hosts []string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve web pages with the money in and out of each month",
		Long: `Serve web pages with all money in and out of an account and a credit card: for
each month what was entered, what is scheduled, and the daily spending still to
come, each with the balances after it. The pages can be searched, filtered and
printed, in German or English and in light or dark colors, both as the browser
asks for unless chosen.

The pages never ask YNAB. They show a snapshot that 'ynab transactions sync'
renews after each run that succeeded. What to show is set under web in
config.yaml in the configuration directory (~/.config/ynab-cli), and read by
the sync too:

  web:
    account: Checking
    card: Visa
    spending: [Groceries, Fuel]    # categories, by the start of their names
    statement_day: 10              # optional
    until_statement:               # optional: the most to spend by card
      2027-01: "230.00"            # up to the statement
    first_month: 2027-01           # default: the current month

There is no login: whoever reaches the address sees the finances. It listens on
this computer only, unless --listen says otherwise. Behind a web server, set
--base-path to the path the pages are below and --host to its name; it has to
pass both on. Requests for other names are refused, so that no web site can
read the pages by pointing its own name at this computer.`,
		Example: `  ynab serve
  ynab serve --base-path /ynab --host home.example.com`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			base = strings.TrimRight(base, "/")
			if !basePath.MatchString(base) {
				return fmt.Errorf("--base-path %q: give a path such as /ynab", base)
			}
			cfg, err := loadAppConfig()
			if err != nil {
				return err
			}
			path, err := webSnapshotPath()
			if err != nil {
				return err
			}
			if cfg.Web == nil {
				notice.Warnf("config.yaml has no web settings, so the sync writes no data for the pages; see 'ynab serve --help'")
			} else if _, err := os.Stat(path); err != nil {
				notice.Infof("No data yet: the next 'ynab transactions sync' writes it")
			}
			ctx, stop := signal.NotifyContext(a.ctx, os.Interrupt, syscall.SIGTERM)
			defer stop()
			l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", listen)
			if err != nil {
				return err
			}
			notice.Infof("Serving on http://%s%s/", l.Addr(), base)
			return serve(ctx, l, web.Handler(path, base, hosts...))
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:8347", "address and port to listen on")
	cmd.Flags().StringVar(&base, "base-path", "", "path the pages are below, such as /ynab")
	cmd.Flags().StringSliceVar(&hosts, "host", nil, "host name the pages may be opened by, besides localhost and IP addresses; repeatable")
	return cmd
}

// serve answers requests on l until ctx is done.
func serve(ctx context.Context, l net.Listener, h http.Handler) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(end); err != nil {
		return err
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// renewWeb writes the data of the pages anew, where config.yaml sets what
// they show.
func (a *app) renewWeb(now time.Time) error {
	cfg, err := loadAppConfig()
	if err != nil || cfg.Web == nil {
		return err
	}
	snap, err := a.webSnapshot(cfg, now)
	if err != nil {
		return err
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	path, err := webSnapshotPath()
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0o600)
}

// webSnapshot reads what the pages show from YNAB.
func (a *app) webSnapshot(cfg appConfig, now time.Time) (*web.Snapshot, error) {
	w := cfg.Web
	if w.Account == "" || w.Card == "" {
		return nil, errors.New("web: account and card have to be set")
	}
	if w.StatementDay < 0 || w.StatementDay > 31 {
		return nil, fmt.Errorf("web: statement_day %d: give a day of the month", w.StatementDay)
	}
	caps := map[string]int64{}
	for month, s := range w.UntilStatement {
		v, err := ynab.ParseAmount(s)
		if _, err2 := time.Parse("2006-01", month); err != nil || err2 != nil || v < 0 {
			return nil, fmt.Errorf("web: until_statement: %s: %q: give an amount by month, such as 2027-01: \"230.00\"", month, s)
		}
		caps[month] = v
	}
	if len(caps) > 0 && w.StatementDay == 0 {
		return nil, errors.New("web: until_statement needs statement_day")
	}
	current := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	first := current
	if w.FirstMonth != "" {
		d, err := time.Parse("2006-01", w.FirstMonth)
		if err != nil {
			return nil, fmt.Errorf("web: first_month: %q: give a month such as 2027-01", w.FirstMonth)
		}
		if d.Before(first) {
			first = d
		}
	}
	if oldest := current.AddDate(0, 1-webMonths, 0); first.Before(oldest) {
		first = oldest
	}

	c, err := a.api()
	if err != nil {
		return nil, err
	}
	plan, err := a.planRef()
	if err != nil {
		return nil, err
	}
	// The accounts as they are now, after what the sync changed.
	accounts, err := c.GetAccounts(a.ctx, plan, 0)
	if err != nil {
		return nil, err
	}
	bank, err := webAccount(accounts.Accounts, w.Account)
	if err != nil {
		return nil, err
	}
	card, err := webAccount(accounts.Accounts, w.Card)
	if err != nil {
		return nil, err
	}
	if bank.ID == card.ID {
		return nil, errors.New("web: account and card are the same")
	}
	settings, err := c.GetPlanSettings(a.ctx, plan)
	if err != nil {
		return nil, err
	}
	limits, err := cfg.limitAmounts()
	if err != nil {
		return nil, err
	}
	f := settings.CurrencyFormat
	snap := &web.Snapshot{Version: web.Version, Today: now.Format(time.DateOnly), StatementDay: w.StatementDay,
		Currency: web.Currency{ISO: f.ISOCode, Symbol: f.CurrencySymbol, Digits: f.DecimalDigits},
		Bank:     web.Account{Name: bank.Name, Balance: bank.Balance, Limit: limitOf(limits, bank)},
		Card:     web.Account{Name: card.Name, Balance: card.Balance, Limit: limitOf(limits, card)},
		Spending: w.Spending, Entered: []web.Entry{}, Planned: []web.Entry{}}

	b := webEntries{bank: bank.ID, card: card.ID, names: map[string]string{}, spending: map[string]string{}}
	for _, acc := range accounts.Accounts {
		b.names[acc.ID] = acc.Name
	}
	for m := first; !m.After(current); m = m.AddDate(0, 1, 0) {
		detail, err := c.GetMonth(a.ctx, plan, m.Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		mon := web.Month{Month: m.Format("2006-01"), Available: map[string]int64{}}
		if v, ok := caps[mon.Month]; ok {
			mon.UntilStatement = &v
		}
		for _, name := range w.Spending {
			cat, err := webCategory(detail.Categories, name)
			if err != nil {
				return nil, err
			}
			if was, ok := b.spending[cat.ID]; ok && was != name {
				return nil, fmt.Errorf("web: spending: %q and %q are the same category", was, name)
			}
			b.spending[cat.ID] = name
			mon.Available[name] = cat.Balance
		}
		snap.Months = append(snap.Months, mon)
	}

	txs, err := c.GetTransactions(a.ctx, plan, ynab.TransactionFilter{SinceDate: first.Format(time.DateOnly)})
	if err != nil {
		return nil, err
	}
	for _, t := range onePerPair(txs.Transactions) {
		if t.Deleted || t.AccountID != bank.ID && t.AccountID != card.ID {
			continue
		}
		e := b.entry(t.Date, t.AccountID, t.Amount, t.PayeeName, t.TransferAccountID, t.CategoryID, t.CategoryName, t.Memo)
		e.Uncleared = t.Cleared == "uncleared"
		for _, s := range t.Subtransactions {
			if !s.Deleted {
				b.part(&e, s.Amount, s.CategoryID, s.TransferAccountID)
			}
		}
		snap.Entered = append(snap.Entered, e)
	}
	sched, err := c.GetScheduledTransactions(a.ctx, plan, 0)
	if err != nil {
		return nil, err
	}
	end := current.AddDate(0, 1, -1).Format(time.DateOnly)
	for _, s := range sched.ScheduledTransactions {
		if s.Deleted {
			continue
		}
		dates := occurrences(s, end)
		repeat := func(to *[]web.Entry, e web.Entry) {
			for _, d := range dates {
				e.Date = d
				*to = append(*to, e)
			}
		}
		for _, e := range b.scheduled(s) {
			repeat(&snap.Planned, e)
		}
		if s.AccountID != bank.ID && s.AccountID != card.ID {
			if e := b.own(s); len(e.Spending) > 0 {
				repeat(&snap.Elsewhere, e)
			}
		}
	}
	return snap, nil
}

// onePerPair leaves one transaction of each pair YNAB's bank link matched,
// which the balance counts once: the planned side, on the date of the booking.
// Of a pair listed in part, the side listed stays.
func onePerPair(txs []ynab.TransactionDetail) []ynab.TransactionDetail {
	planned := map[string]bool{}
	for _, t := range txs {
		planned[t.ID] = !t.Deleted && t.ImportID == nil
	}
	booked := map[string]string{} // by the planned side, its booking's date
	var rest []ynab.TransactionDetail
	for _, t := range txs {
		if !t.Deleted && t.ImportID != nil && t.MatchedTransactionID != nil && planned[*t.MatchedTransactionID] {
			booked[*t.MatchedTransactionID] = t.Date
			continue
		}
		rest = append(rest, t)
	}
	for i, t := range rest {
		if d, ok := booked[t.ID]; ok {
			rest[i].Date = d
		}
	}
	return rest
}

// webAccount finds an open account by id or name.
func webAccount(accounts []ynab.Account, key string) (ynab.Account, error) {
	var found []ynab.Account
	for _, acc := range accounts {
		if !acc.Deleted && !acc.Closed && (strings.EqualFold(acc.ID, key) || strings.EqualFold(acc.Name, key)) {
			found = append(found, acc)
		}
	}
	if len(found) != 1 {
		return ynab.Account{}, fmt.Errorf("web: %q: %d open accounts go by that name or id", key, len(found))
	}
	return found[0], nil
}

// webCategory finds a category by its name, or else the start of it.
func webCategory(cats []ynab.Category, name string) (ynab.Category, error) {
	var exact, start []ynab.Category
	key := strings.ToLower(strings.TrimSpace(name))
	for _, c := range cats {
		n := strings.ToLower(strings.TrimSpace(c.Name))
		switch {
		case c.Deleted || key == "":
		case n == key:
			exact = append(exact, c)
		case strings.HasPrefix(n, key):
			start = append(start, c)
		}
	}
	if len(exact) == 0 {
		exact = start
	}
	if len(exact) != 1 {
		return ynab.Category{}, fmt.Errorf("web: spending: %q: %d categories have that name or start with it", name, len(exact))
	}
	return exact[0], nil
}

func limitOf(limits map[string]int64, acc ynab.Account) *int64 {
	if keys := limitKeys(limits, acc); len(keys) > 0 {
		v := limits[keys[0]]
		return &v
	}
	return nil
}

// webEntries makes the entries of the pages out of transactions.
type webEntries struct {
	bank, card string
	names      map[string]string // the accounts by id
	spending   map[string]string // the categories of the daily spending by id
}

func (b webEntries) entry(date, account string, amount int64, payee, transfer, categoryID, category, memo *string) web.Entry {
	e := web.Entry{Date: date, Card: account == b.card, Amount: amount, Payee: str(payee), Memo: str(memo)}
	if transfer != nil {
		e.Transfer = b.names[*transfer]
		e.Between = account == b.bank && *transfer == b.card || account == b.card && *transfer == b.bank
		if e.Between && !e.Card {
			e.ToCard = amount
		}
	}
	switch name := strings.TrimSpace(str(category)); {
	case name == "Uncategorized":
	case strings.HasPrefix(name, "Inflow"):
		e.Income = true
	default:
		e.Category = name
	}
	if categoryID != nil {
		if name, ok := b.spending[*categoryID]; ok {
			e.Category, e.Spending = name, map[string]int64{name: amount}
		}
	}
	return e
}

// part adds a part of a split to its entry.
func (b webEntries) part(e *web.Entry, amount int64, categoryID, transfer *string) {
	if transfer != nil {
		e.Loan = true
		switch {
		case !e.Card && *transfer == b.card:
			e.ToCard += amount
		case e.Card && *transfer == b.bank:
			// The account has an entry of its own for it.
			e.Amount -= amount
		}
	}
	if categoryID == nil {
		return
	}
	if name, ok := b.spending[*categoryID]; ok {
		if e.Spending == nil {
			e.Spending = map[string]int64{}
		}
		e.Spending[name] += amount
	}
}

// own is the entry of one occurrence of s in its account.
func (b webEntries) own(s ynab.ScheduledTransactionDetail) web.Entry {
	e := b.entry("", s.AccountID, s.Amount, s.PayeeName, s.TransferAccountID, s.CategoryID, s.CategoryName, s.Memo)
	for _, p := range s.Subtransactions {
		if !p.Deleted {
			b.part(&e, p.Amount, p.CategoryID, p.TransferAccountID)
		}
	}
	return e
}

// scheduled are the entries of one occurrence of s in the two accounts: its
// own, and those of transfers into one of them from elsewhere.
func (b webEntries) scheduled(s ynab.ScheduledTransactionDetail) []web.Entry {
	var out []web.Entry
	if s.AccountID == b.bank || s.AccountID == b.card {
		out = append(out, b.own(s))
	}
	into := func(to *string, amount int64, memo *string) {
		if to != nil && *to != s.AccountID && (*to == b.bank || *to == b.card) {
			from := s.AccountID
			out = append(out, b.entry("", *to, -amount, nil, &from, nil, nil, memo))
		}
	}
	into(s.TransferAccountID, s.Amount, s.Memo)
	for _, p := range s.Subtransactions {
		if !p.Deleted {
			into(p.TransferAccountID, p.Amount, p.Memo)
		}
	}
	return out
}
