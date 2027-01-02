package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/mittwald/cli-kit/term"

	"github.com/mittwald/cli-kit/notice"
	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/bankcsv"
	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// fetched is what 'ynab-fints fetch' prints.
type fetched struct {
	Since    string           `json:"since"`
	Until    string           `json:"until"`
	Accounts []fetchedAccount `json:"accounts"`
}

type fetchedAccount struct {
	// ID is the IBAN or the card number.
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
	// YNABAccount is the YNAB account the configuration of ynab-fints maps
	// the account to; empty for an account that is not mapped.
	YNABAccount string            `json:"ynab_account"`
	Bookings    []bankcsv.Booking `json:"bookings"`
	// Statement is what the bank says about the statements of a card.
	Statement *cardStatement `json:"statement"`
	// Reservations tells that Bookings hold every reservation the bank
	// lists for the account: one sync entered that is not among them was
	// dropped by the bank.
	Reservations bool `json:"reservations,omitempty"`
}

type cardStatement struct {
	Balance       *int64 `json:"balance"`
	BalanceDate   string `json:"balance_date"`
	LastStatement string `json:"last_statement"`
	NextStatement string `json:"next_statement"`
}

func (a *app) transactionsSyncCommand() *cobra.Command {
	var (
		since, input, config string
		showConfig, review   bool
		flagged              syncSettings
	)
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Fetch the bookings of bank accounts and cards over FinTS and import them",
		Long: `Fetch the bookings of bank accounts and credit cards over FinTS and import
them into the YNAB accounts they are mapped to.

The bookings come from AqBanking (fetcher: aqbanking, the default): it runs
aqbanking-cli, which asks for the PIN and for an approval in the banking app
where the bank wants one, and imports the accounts aqbanking.accounts maps by
IBAN or card number. Without a terminal, as in the systemd service 'ynab
setup' installs, it asks nothing: the PIN comes from aqbanking.pin_file, and
a run the bank wants an approval for fails. 'ynab setup' installs and sets up
AqBanking. Any other fetcher is a program that prints what 'ynab-fints fetch'
prints, such as the helper ynab-fints (fints/README.md), whose configuration
maps the accounts.

Sync goes by one of two modes, set by mode, for all accounts or for each in
the section accounts. The two do not mix: mode plain refuses the settings of
mode rules.

  plain   The bookings go in as from a file of the bank, with import ids and
          the bank's payee names: YNAB matches them to what was entered,
          applies its rename rules and categories. Reservations are left out,
          as are bookings up to the newest one YNAB holds from elsewhere (its
          bank link, import-csv, an earlier sync by rules). Nothing else is
          changed.
  rules   Sync does all of it, and YNAB matches nothing: bookings go in
          without import id. A booking held already is left out: one a
          transaction holds from an earlier sync (the file sync-links-* in
          the state directory tells which), or one with a transaction from
          the bank link or import-csv, or entered by hand and cleared, of the
          same amount and at most match_days apart. Of the others, each
          books what stands for it, cleared, with the amount and date the
          bank booked: an open transaction of its amount at most
          planned.exact_days apart, a reservation, a planned transaction as
          below; or it is entered from the next occurrence of a schedule of
          its payee and amount (within planned.tolerance) at most match_days
          apart, and the schedule moves on to the occurrence after; on a
          card also a payment another account scheduled into it (within
          planned.payment_tolerance), as the other side of the transfer. A
          copy YNAB entered of an occurrence entered so goes again. The rest
          is entered in the category of the payee's latest transaction, or
          without one where the amount is more than categories.max_factor
          times the largest of the payee in that category (a refund:
          categories.refund_factor times). A booking of a payment service in
          payees.services, such as PayPal, is of the shop its purpose names.
          The bookings are cleared, and left for review unless approved.

A card purchase the bank has only reserved ("Vorgemerkt") is entered, by
mode rules, uncleared, with a memo starting with reservations.memo
("Vorgemerkt: "), unless a transaction of its amount is entered already. The
booking that follows books it. One the bank no longer reserves and no
booking took is deleted. With reservations.enabled false, reservations are
left out.

By mode rules, what was planned in YNAB is brought in line with what the
bank booked:

  Planned transactions   A transaction entered by hand or from a schedule,
                         not cleared yet, takes the amount and date of the
                         booking it stands for where the bank booked another
                         amount: one of the same payee within
                         planned.tolerance percent, at most match_days apart.
  Memos                  The memo of a planned transaction or an estimate
                         picks out its bookings where the payee differs:
                         "match: REGEX" (memo.key) for the bank name and memo
                         of the booking, or a reference such as a customer
                         number that both memos hold (memo.references).
                         Once booked, the purpose the bank gives follows
                         the planned memo, after a ";" (memo.purpose).
  Estimates              An outflow flagged estimates.flag, or with one of
                         estimates.memo_words in its memo, stands for
                         spending still to come until the next card statement
                         (elsewhere for estimates.days). New bookings of its
                         payee, or else its category, use it up (a booked
                         reservation only those dated before it); what is
                         left is deleted once the period is over. A transfer
                         marked so is a planned payment: it takes the amount
                         of a booking within planned.payment_tolerance.
  Card payments          The payment of a card statement, planned as a
                         transfer into the card (entered, or scheduled once)
                         at most cards.payment_days after the statement,
                         takes what the card owes at the end of the
                         statement period: an estimate while it runs, the
                         amount due once it is over. Statements close on the
                         days the bank names, or on cards.statement_day.
                         With cards.payment_offset_days, a scheduled payment
                         moves to that many days after the statement, with
                         cards.payment_day to that day of the month after
                         it, or the working day after. With
                         cards.create_payments, a statement without a
                         planned payment gets one: scheduled once from
                         cards.payment_account (else the account that paid
                         the card last), on that day. With
                         cards.estimate_minimum (average or median), a
                         statement still running is planned at no less than
                         the card was used for in the last
                         cards.estimate_months statements.

The settings come from the file sync.yaml in the configuration directory
(~/.config/ynab-cli), or from --config or $YNAB_SYNC_CONFIG. Its section
accounts holds settings of single YNAB accounts. The flags override both.
--show-config prints the settings with every key, to start the file from.

Card accounts are synced first, so their payments are set before the
current account books them. --dry-run shows every change without making it.
--review (mode rules) starts after the last transaction reconciled and asks
before each change: which transactions the bookings book, and for each new
booking whether to enter it, let a transaction you pick take it, or ignore it
for good; 'ynab setup' offers it for the first sync.

Do not sync an account YNAB links to the bank: both would import its
bookings.`,
		Example: `  ynab transactions sync --dry-run
  ynab transactions sync --since 2026-11-01 --approved
  ynab-fints fetch > bookings.json && ynab transactions sync --input bookings.json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			named := config != "" || os.Getenv("YNAB_SYNC_CONFIG") != ""
			if config == "" {
				var err error
				if config, err = syncConfigPath(); err != nil {
					return err
				}
			}
			cfg, err := loadSyncSettings(config, named)
			if err != nil {
				return err
			}
			override := flagOverrides(cmd, flagged)
			override(&cfg)
			if err := cfg.check(); err != nil {
				return err
			}
			if showConfig {
				out, err := showSettings(cfg)
				if err != nil {
					return err
				}
				_, err = a.out.Write(out)
				return err
			}
			from := ""
			if since != "" {
				d, err := parseDate(since)
				if err != nil {
					return err
				}
				from = d
			}
			var f fetched
			var partial error
			switch {
			case input != "":
				data, err := os.ReadFile(input)
				if err != nil {
					return err
				}
				if err := json.Unmarshal(data, &f); err != nil {
					return fmt.Errorf("read the bookings: %w", err)
				}
			case cfg.Fetcher == fetcherAqbanking:
				if from == "" {
					from, _ = parseDate("30d")
				}
				if f, err = newAqbanking(cfg.Aqbanking).fetch(a.ctx, from); err != nil {
					return err
				}
			default:
				if from == "" {
					from, _ = parseDate("30d")
				}
				data, fetchPartial, err := runFetcher(a.ctx, cfg.Fetcher, from)
				if err != nil {
					return err
				}
				partial = fetchPartial
				if err := json.Unmarshal(data, &f); err != nil {
					return fmt.Errorf("read the bookings: %w", err)
				}
			}
			if partial != nil {
				if len(f.Accounts) == 0 {
					return partial
				}
				// Some accounts failed, and it said which. Import the others.
				notice.Warnf("%v; importing the accounts it fetched", partial)
			}
			if from == "" {
				from = f.Since
			}
			if f.Until == "" {
				f.Until = time.Now().Format(time.DateOnly)
			}
			prefix := syncPrefix
			if input == "" && cfg.Fetcher == fetcherAqbanking {
				prefix = aqbankingPrefix
			}
			var rv *reviewer
			if review {
				var q asker = newLineAsker(cmd.InOrStdin(), a.out)
				if term.Interactive(os.Stdin, os.Stdout) {
					q = termAsker{in: os.Stdin, out: os.Stdout}
				}
				rv = &reviewer{q: q}
			}
			if err := a.syncAccounts(f, prefix, from, cfg, override, rv); err != nil {
				return err
			}
			// The bookings are in YNAB: what is wrong with the pages must not
			// make the run a failed one.
			if a.dryRun {
				return nil
			}
			if err := a.renewWeb(time.Now()); err != nil {
				notice.Warnf("the pages of 'ynab serve' keep their old data: %v", err)
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&since, "since", "", "only bookings on or after this date (default: 30 days ago, or the date the --input was fetched from)")
	flags.StringVar(&input, "input", "", "read the bookings from this output of 'ynab-fints fetch' instead of fetching them")
	flags.StringVar(&config, "config", "", "read the settings from this file (default: sync.yaml in ~/.config/ynab-cli)")
	flags.BoolVar(&showConfig, "show-config", false, "print the settings and exit")
	flags.BoolVar(&review, "review", false, "mode rules: ask before each change, from the last transaction reconciled on, as for a first sync")
	d := defaultSyncSettings()
	flags.StringVar(&flagged.Fetcher, "fetcher", d.Fetcher, `"aqbanking", or a program that prints what 'ynab-fints fetch' prints (fetcher)`)
	flags.BoolVar(&flagged.Approved, "approved", d.Approved, "approve the bookings instead of leaving them for review (approved)")
	flags.IntVar(&flagged.MatchDays, "match-days", d.MatchDays, "how many days apart a booking and a transaction in YNAB may be dated to count as one (match_days)")
	flags.StringVar(&flagged.Estimates.Flag, "estimate-flag", d.Estimates.Flag, `the flag that marks an estimate; "" for the memo only (estimates.flag)`)
	flags.IntVar(&flagged.Cards.StatementDay, "statement-day", d.Cards.StatementDay, "the day of the month card statements close on, where the bank does not say (cards.statement_day)")
	flags.IntVar(&flagged.Cards.PaymentDays, "payment-days", d.Cards.PaymentDays, "how many days after a card statement its payment may be planned (cards.payment_days)")
	return cmd
}

// flagOverrides returns what sets the settings of the flags given in
// flagged over the others.
func flagOverrides(cmd *cobra.Command, flagged syncSettings) func(*syncSettings) {
	changed := cmd.Flags().Changed
	return func(s *syncSettings) {
		if changed("fetcher") {
			s.Fetcher = flagged.Fetcher
		}
		if changed("approved") {
			s.Approved = flagged.Approved
		}
		if changed("match-days") {
			s.MatchDays = flagged.MatchDays
		}
		if changed("estimate-flag") {
			s.Estimates.Flag = flagged.Estimates.Flag
		}
		if changed("statement-day") {
			s.Cards.StatementDay = flagged.Cards.StatementDay
		}
		if changed("payment-days") {
			s.Cards.PaymentDays = flagged.Cards.PaymentDays
		}
	}
}

// runFetcher runs 'ynab-fints fetch', which may ask for the PIN and an
// approval on the terminal, and returns what it prints.
// A failure of some accounts, after which it prints the others, comes back
// as partial: the bookings and the error.
func runFetcher(ctx context.Context, fetcher, since string) (out []byte, partial, err error) {
	var buf bytes.Buffer
	run := exec.CommandContext(ctx, fetcher, "fetch", "--since", since)
	run.Stdin, run.Stdout, run.Stderr = os.Stdin, &buf, os.Stderr
	if err := run.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return nil, nil, fmt.Errorf("%s not found: install it with 'uv tool install ./fints' (see fints/README.md)", fetcher)
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && buf.Len() > 0 {
			return buf.Bytes(), fmt.Errorf("%s: %w", fetcher, err), nil
		}
		return nil, nil, fmt.Errorf("%s: %w", fetcher, err)
	}
	return buf.Bytes(), nil, nil
}

// unimported returns the transactions of txs that have no counterpart among
// the imported transactions of existing: one with the same import id, or else
// one imported otherwise (bank link, import-csv) with the same amount, dated
// at most days apart. Each existing transaction stands for one transaction of
// txs.
func unimported(txs []ynab.SaveTransaction, existing []ynab.TransactionDetail, days int, prefix string) []ynab.SaveTransaction {
	var out []ynab.SaveTransaction
	for n, i := range pairImports(txs, existing, days, prefix, nil) {
		if i < 0 {
			out = append(out, txs[n])
		}
	}
	return out
}

// pairImports gives for each of txs the index of the transaction of
// existing that holds it, as unimported tells, or -1. prefix starts the import
// ids of txs. held are the import ids of the bookings transactions entered by
// hand and cleared hold, by transaction id and one for each fetcher: each
// holds that booking only.
func pairImports(txs []ynab.SaveTransaction, existing []ynab.TransactionDetail, days int, prefix string,
	held map[string][]string) []int {
	pair := make([]int, len(txs))
	for n := range pair {
		pair[n] = -1
	}
	used := make([]bool, len(existing))
	// A transaction imported with the same id is the booking itself; pair
	// those first, so a twin cannot take its place.
	byID := map[string]int{}
	for i, e := range existing {
		if e.ImportID != nil && !e.Deleted {
			byID[*e.ImportID] = i
		}
	}
	for i, e := range existing {
		if handCleared(e) {
			for _, id := range held[e.ID] {
				if _, ok := byID[id]; !ok {
					byID[id] = i
				}
			}
		}
	}
	known := make([]bool, len(txs))
	for n, tx := range txs {
		id, _ := tx.ImportID.Get()
		if i, ok := byID[id]; ok && !used[i] {
			used[i], known[n], pair[n] = true, true, i
		}
	}
	// The rest pair by amount and date. Taken in order of date, each booking
	// pairs with the earliest transaction still free within days of it; this
	// pairs as many as any other way would.
	order := make([]int, 0, len(txs))
	for n := range txs {
		if !known[n] {
			order = append(order, n)
		}
	}
	sort.SliceStable(order, func(x, y int) bool { return *txs[order[x]].Date < *txs[order[y]].Date })
	listed := map[string]bool{}
	for _, e := range existing {
		if !e.Deleted {
			listed[e.ID] = true
		}
	}
	free := make([]int, 0, len(existing))
	for i, e := range existing {
		if used[i] || e.Deleted {
			continue
		}
		switch {
		case e.ImportID != nil:
			// An earlier sync with the same fetcher gave each booking its
			// own id: one not among txs is another booking, perhaps
			// outside the dates fetched.
			if !strings.HasPrefix(*e.ImportID, prefix+":") {
				free = append(free, i)
			}
		case e.MatchedTransactionID != nil && !listed[*e.MatchedTransactionID]:
			// Entered by hand and matched to an import of the bank link
			// of YNAB, which the API does not list: it holds a booking
			// as well. YNAB does not match an import to it again.
			free = append(free, i)
		case handCleared(e) && heldBy(held[e.ID], prefix) == "":
			// Entered by hand and cleared: the user saw it booked already.
			// One that holds a booking of this fetcher holds no other; one
			// that holds a booking of another fetcher may hold it again.
			free = append(free, i)
		}
	}
	sort.SliceStable(free, func(x, y int) bool { return existing[free[x]].Date < existing[free[y]].Date })
	for _, n := range order {
		tx := txs[n]
		for _, i := range free {
			e := existing[i]
			if used[i] || e.Amount != *tx.Amount || dayGap(e.Date, *tx.Date) > days {
				continue
			}
			used[i], known[n], pair[n] = true, true, i
			break
		}
	}
	return pair
}

func earliest(txs []ynab.SaveTransaction) string {
	first := *txs[0].Date
	for _, tx := range txs[1:] {
		if *tx.Date < first {
			first = *tx.Date
		}
	}
	return first
}

func addDays(date string, n int) string {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	return d.AddDate(0, 0, n).Format(time.DateOnly)
}

// dayGap is the number of days between two dates, or a large number when
// one cannot be read.
func dayGap(a, b string) int {
	da, err1 := time.Parse(time.DateOnly, a)
	db, err2 := time.Parse(time.DateOnly, b)
	if err1 != nil || err2 != nil {
		return 1 << 30
	}
	gap := da.Sub(db).Hours() / 24
	if gap < 0 {
		gap = -gap
	}
	return int(gap + 0.5)
}
