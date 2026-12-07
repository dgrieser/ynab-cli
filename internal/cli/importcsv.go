package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/mittwald/cli-kit/cobrax"
	"github.com/mittwald/cli-kit/notice"
	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/bankcsv"
	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// maxPayeeName and maxMemo are the longest payee name and memo the API takes.
const maxPayeeName, maxMemo = 200, 500

// csvPrefix starts the import ids of import-csv, syncPrefix those of sync
// with ynab-fints or bookings read with --input, aqbankingPrefix those of sync
// with AqBanking. The fetchers write the bank's texts differently, so the
// ids of one do not find the bookings of another: those pair by amount and
// date, as the bookings of the bank link do.
const csvPrefix, syncPrefix, aqbankingPrefix = "CSV", "FTS", "AQB"

// formatAuto lets the header row of an export tell its format.
const formatAuto = "auto"

func (a *app) transactionsImportCSVCommand() *cobra.Command {
	var (
		account, since string
		approved       bool
	)
	formats := []string{formatAuto}
	for _, f := range bankcsv.Formats {
		formats = append(formats, string(f))
	}
	var formatFlag *cobrax.Enum
	cmd := &cobra.Command{
		Use:   "import-csv --account ACCOUNT FILE...",
		Short: "Import the bookings of a bank or credit card CSV export",
		Long: `Import the bookings of CSV exports into an account, for accounts YNAB cannot
link, such as a Postbank credit card. It reads the exports of Postbank online
banking: "Umsätze" of a current account and "Kreditkartentransaktionen" of a
credit card.

Each booking gets an import id from its amount, date and text, so a booking
that is in YNAB already is skipped, and importing an export again, or one
that overlaps an earlier one, changes nothing. Bookings alike in all of these,
such as two equal payments at one shop on one day, are told apart by their
order within an export; spread over two exports, they count as one. The ids differ from those of YNAB's own
file import and bank link: do not use both on one account.

YNAB matches each new booking to a transaction entered by hand or from a
schedule, on the same account, with the same amount and a date at most 10
days apart. The bookings are cleared, and left for review unless --approved.`,
		Example: `  ynab transactions import-csv --account Mastercard Kreditkartentransaktionen_*.csv --dry-run
  ynab transactions import-csv --account Mastercard --since 2026-11-01 Kreditkartentransaktionen_*.csv`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, files []string) error {
			var format bankcsv.Format
			if v := formatFlag.Value(); v != formatAuto {
				format = bankcsv.Format(v)
			}
			from := ""
			if since != "" {
				d, err := parseDate(since)
				if err != nil {
					return err
				}
				from = d
			}
			var exports [][]bankcsv.Booking
			for _, path := range files {
				f, err := os.Open(path)
				if err != nil {
					return err
				}
				_, bs, err := bankcsv.Parse(f, format)
				_ = f.Close()
				if err != nil {
					return fmt.Errorf("%s: %w", path, err)
				}
				exports = append(exports, bs)
			}
			acc, err := a.findAccount(account)
			if err != nil {
				return err
			}
			payees, err := a.payeeList()
			if err != nil {
				return err
			}
			req := ynab.PostTransactionsWrapper{Transactions: importTransactions(csvPrefix, acc.ID, exports, from, approved, payees)}
			if len(req.Transactions) == 0 {
				return errors.New("no bookings to import")
			}
			c, err := a.api()
			if err != nil {
				return err
			}
			plan, err := a.planRef()
			if err != nil {
				return err
			}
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
	flags.StringVar(&account, "account", "", "account to import into, by name or id")
	flags.StringVar(&since, "since", "", "only bookings on or after this date")
	flags.BoolVar(&approved, "approved", false, "approve the bookings instead of leaving them for review")
	formatFlag = cobrax.AddEnumFlag(cmd, flags, "format", "", formatAuto, "format of the exports: "+strings.Join(formats, ", "), formats...)
	_ = cmd.MarkFlagRequired("account")
	_ = cmd.RegisterFlagCompletionFunc("account", a.completeAccounts())
	return cmd
}

// importTransactions turns the bookings of exports into transactions with
// import ids of the form PREFIX:AMOUNT:DATE:HASH:N. HASH is taken from the whole
// payee and memo, which are shortened only for the API, and N counts the bookings alike in all of them within one
// export, from 1, so a booking keeps its id in every export that holds it,
// whatever else the export holds. A booking in several exports is imported
// once. Bookings before from are left out. A booking whose payee starts with
// the name of a payee in payees goes to that payee.
func importTransactions(prefix, accountID string, exports [][]bankcsv.Booking, from string, approved bool,
	payees []ynab.Payee) []ynab.SaveTransaction {
	taken := map[string]bool{}
	var txs []ynab.SaveTransaction
	for _, bookings := range exports {
		for i, id := range importIDs(prefix, bookings) {
			b := bookings[i]
			if taken[id] || (from != "" && b.Date < from) {
				continue
			}
			taken[id] = true
			txs = append(txs, importTransaction(accountID, id, b, approved, payees))
		}
	}
	return txs
}

// importIDs gives the import id of each of the bookings of one export.
func importIDs(prefix string, bookings []bankcsv.Booking) []string {
	seen := map[string]int{}
	ids := make([]string, len(bookings))
	for i, b := range bookings {
		sum := sha256.Sum256([]byte(b.Payee + "\x00" + b.Memo))
		key := fmt.Sprintf("%d:%s:%s", b.Amount, b.Date, hex.EncodeToString(sum[:3]))
		seen[key]++
		ids[i] = fmt.Sprintf("%s:%s:%d", prefix, key, seen[key])
	}
	return ids
}

func importTransaction(accountID, id string, b bankcsv.Booking, approved bool, payees []ynab.Payee) ynab.SaveTransaction {
	tx := ynab.SaveTransaction{
		ImportID:  ynab.Value(id),
		AccountID: new(accountID),
		Date:      new(b.Date),
		Amount:    new(b.Amount),
		Cleared:   new("cleared"),
		Approved:  new(approved),
	}
	if p := knownPayee(b.Payee, payees); p != nil {
		tx.PayeeID = ynab.Value(p.ID)
	} else if b.Payee != "" {
		tx.PayeeName = ynab.Value(bankcsv.Truncate(b.Payee, maxPayeeName))
	}
	if b.Memo != "" {
		tx.Memo = ynab.Value(bankcsv.Truncate(b.Memo, maxMemo))
	}
	return tx
}

// knownPayee returns the payee whose name the name of a booking starts with,
// ignoring case, at a word boundary: "Lidl" for "Lidl sagt Danke", "Picnic"
// for "PICNIC GMBH PI". Of several, the longest name wins. Transfer payees
// are left out.
func knownPayee(name string, payees []ynab.Payee) *ynab.Payee {
	name = strings.ToLower(strings.TrimSpace(name))
	var best *ynab.Payee
	for i, p := range payees {
		if p.TransferAccountID != nil {
			continue
		}
		pn := strings.ToLower(strings.TrimSpace(p.Name))
		if pn == "" || !strings.HasPrefix(name, pn) {
			continue
		}
		if rest := name[len(pn):]; rest != "" && !strings.ContainsAny(rest[:1], " .-*,/") {
			continue
		}
		if best == nil || len(pn) > len(best.Name) {
			best = &payees[i]
		}
	}
	return best
}

// importSummary counts the bookings an import created and those YNAB matched
// to an existing transaction, and returns the transactions as YNAB shows
// them: a matched booking as the transaction it was matched to, which the
// answer holds as well.
func importSummary(sent []ynab.SaveTransaction, got []ynab.TransactionDetail) (imported, matched int, shown []ynab.TransactionDetail) {
	ids := map[string]bool{}
	for _, tx := range sent {
		if id, ok := tx.ImportID.Get(); ok {
			ids[id] = true
		}
	}
	for _, tx := range got {
		ours := tx.ImportID != nil && ids[*tx.ImportID]
		if ours {
			imported++
			if tx.MatchedTransactionID != nil {
				matched++
				continue
			}
		}
		shown = append(shown, tx)
	}
	return imported, matched, shown
}
