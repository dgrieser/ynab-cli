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

	"github.com/mittwald/cli-kit/notice"
	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/bankcsv"
	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// fetched is what 'ynab-fints fetch' prints.
type fetched struct {
	Since    string           `json:"since"`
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
}

func (a *app) transactionsSyncCommand() *cobra.Command {
	var (
		since, input, fetcher string
		approved              bool
		matchDays             int
	)
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Fetch the bookings of bank accounts and cards over FinTS and import them",
		Long: `Fetch the bookings of the bank accounts and credit cards of Postbank over
FinTS, with the helper ynab-fints, and import them into the YNAB accounts
its configuration maps them to. fints/README.md tells how to install and set
up ynab-fints; it asks for the PIN and for an approval in the banking app
where the bank wants one.

A booking YNAB holds already is left out: one an earlier sync imported, or
one with a transaction from the bank link or import-csv with the same amount
and a date at most --match-days apart. The others are imported as import-csv does:
YNAB matches them to transactions entered by hand or from a schedule. The
bookings are cleared, and left for review unless --approved.

Do not sync an account YNAB links to the bank: both would import its
bookings.`,
		Example: `  ynab transactions sync --dry-run
  ynab transactions sync --since 2026-11-01 --approved
  ynab-fints fetch > bookings.json && ynab transactions sync --input bookings.json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if matchDays < 0 {
				return errors.New("--match-days must not be negative")
			}
			from := ""
			if since != "" {
				d, err := parseDate(since)
				if err != nil {
					return err
				}
				from = d
			}
			var data []byte
			var partial, err error
			if input != "" {
				data, err = os.ReadFile(input)
			} else {
				if from == "" {
					from, _ = parseDate("30d")
				}
				data, partial, err = runFetcher(a.ctx, fetcher, from)
			}
			if err != nil {
				return err
			}
			var f fetched
			if err := json.Unmarshal(data, &f); err != nil {
				return fmt.Errorf("read the bookings: %w", err)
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
			txs, err := a.syncTransactions(f, from, approved, matchDays)
			if err != nil {
				return err
			}
			if len(txs) == 0 {
				notice.Infof("nothing to import")
				return nil
			}
			c, err := a.api()
			if err != nil {
				return err
			}
			plan, err := a.planRef()
			if err != nil {
				return err
			}
			req := ynab.PostTransactionsWrapper{Transactions: txs}
			res, err := c.CreateTransactions(a.ctx, plan, req)
			if err != nil {
				return err
			}
			imported, matched, shown := importSummary(req.Transactions, res.Transactions)
			notice.Infof("%d new, %d of them matched to existing transactions, %d already imported",
				imported, matched, len(res.DuplicateImportIDs))
			return a.emit(res, func() error { return a.transactionTable(shown) })
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&since, "since", "", "only bookings on or after this date (default: 30 days ago, or the date the --input was fetched from)")
	flags.StringVar(&input, "input", "", "read the bookings from this output of 'ynab-fints fetch' instead of running it")
	flags.StringVar(&fetcher, "fetcher", "ynab-fints", "the ynab-fints program to run")
	flags.BoolVar(&approved, "approved", false, "approve the bookings instead of leaving them for review")
	flags.IntVar(&matchDays, "match-days", 5, "how many days apart a booking and an imported transaction may be dated to count as one")
	return cmd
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

// syncTransactions turns the fetched bookings of each mapped account into
// transactions to import, without those YNAB holds already.
func (a *app) syncTransactions(f fetched, from string, approved bool, matchDays int) ([]ynab.SaveTransaction, error) {
	var payees []ynab.Payee
	var c *ynab.Client
	var plan string
	var txs []ynab.SaveTransaction
	for _, fa := range f.Accounts {
		if fa.YNABAccount == "" {
			notice.Warnf("%s (%s): not mapped to a YNAB account, left out", fa.ID, fa.Name)
			continue
		}
		if c == nil {
			var err error
			if c, err = a.api(); err != nil {
				return nil, err
			}
			if plan, err = a.planRef(); err != nil {
				return nil, err
			}
			if payees, err = a.payeeList(); err != nil {
				return nil, err
			}
		}
		acc, err := a.findAccount(fa.YNABAccount)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fa.ID, err)
		}
		all := importTransactions(syncPrefix, acc.ID, [][]bankcsv.Booking{fa.Bookings}, from, approved, payees)
		if len(all) == 0 {
			notice.Infof("%s: no bookings", acc.Name)
			continue
		}
		existing, err := c.GetTransactionsByAccount(a.ctx, plan, acc.ID,
			ynab.TransactionFilter{SinceDate: addDays(earliest(all), -matchDays)})
		if err != nil {
			return nil, err
		}
		fresh := unimported(all, existing.Transactions, matchDays)
		notice.Infof("%s: %d fetched, %d of them in YNAB already", acc.Name, len(all), len(all)-len(fresh))
		txs = append(txs, fresh...)
	}
	return txs, nil
}

// unimported returns the transactions of txs that have no counterpart among
// the imported transactions of existing: one with the same import id, or else
// one imported otherwise (bank link, import-csv) with the same amount, dated
// at most days apart. Each existing transaction stands for one transaction of
// txs.
func unimported(txs []ynab.SaveTransaction, existing []ynab.TransactionDetail, days int) []ynab.SaveTransaction {
	used := make([]bool, len(existing))
	// A transaction imported with the same id is the booking itself; pair
	// those first, so a twin cannot take its place.
	byID := map[string]int{}
	for i, e := range existing {
		if e.ImportID != nil && !e.Deleted {
			byID[*e.ImportID] = i
		}
	}
	known := make([]bool, len(txs))
	for n, tx := range txs {
		id, _ := tx.ImportID.Get()
		if i, ok := byID[id]; ok && !used[i] {
			used[i], known[n] = true, true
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
	free := make([]int, 0, len(existing))
	for i, e := range existing {
		// An earlier sync gave each booking its own id: one not among txs
		// is another booking, perhaps outside the dates fetched.
		if !used[i] && !e.Deleted && e.ImportID != nil && !strings.HasPrefix(*e.ImportID, syncPrefix+":") {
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
			used[i], known[n] = true, true
			break
		}
	}
	var out []ynab.SaveTransaction
	for n, tx := range txs {
		if !known[n] {
			out = append(out, tx)
		}
	}
	return out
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
