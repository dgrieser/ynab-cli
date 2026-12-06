package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mittwald/cli-kit/cobrax"
	"github.com/mittwald/cli-kit/format"
	"github.com/mittwald/cli-kit/notice"
	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// defaultSince is how far back transaction listings go without --since.
const defaultSince = "30d"

// allSince is the since date of --all: without one, the API returns only the
// transactions of the last year.
const allSince = "1970-01-01"

func (a *app) transactionsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "transactions",
		Aliases: []string{"transaction", "tx"},
		Short:   "List, show, create, change and delete transactions",
	}
	cmd.AddCommand(a.transactionsListCommand(), a.transactionsGetCommand(), a.transactionsCreateCommand(),
		a.transactionsUpdateCommand(), a.transactionsUpdateManyCommand(), a.transactionsApproveCommand(),
		a.transactionsDeleteCommand(), a.transactionsImportCSVCommand(), a.transactionsSyncCommand(), a.transactionsImportCommand())
	return cmd
}

func (a *app) transactionsListCommand() *cobra.Command {
	var account, category, payee, month, since, until string
	var all bool
	var lastKnowledge int64
	var typ *cobrax.Enum
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List transactions of the plan, an account, a category, a payee or a month",
		Long: `List transactions of the plan, or of one account, category, payee or month.

Without --since, --month, --last-knowledge or --all, the listing starts ` + defaultSince + `
(30 days) back. Dates are YYYY-MM-DD, today, yesterday, or a number of days
back such as 90d.

Listings by category and payee hold subtransactions of split transactions as
rows of their own.`,
		Example: `  ynab transactions list --account Checking --since 2026-01-01
  ynab transactions list --category Groceries --month current
  ynab transactions list --type unapproved --all -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f := ynab.TransactionFilter{Type: typ.Value(), LastKnowledge: lastKnowledge}
			if since == "" && month == "" && !cmd.Flags().Changed("last-knowledge") {
				since = defaultSince
				if all {
					since = allSince
				}
			}
			var err error
			byMonth := month != "" && account == "" && category == "" && payee == ""
			if month != "" && !byMonth {
				// the listings of an account, a category or a payee take the
				// month as a date range
				if since != "" || until != "" {
					return errors.New("--month cannot be combined with --since or --until here")
				}
				if f.SinceDate, f.UntilDate, err = monthRange(month); err != nil {
					return err
				}
			}
			if since != "" {
				if f.SinceDate, err = parseDate(since); err != nil {
					return err
				}
			}
			if until != "" {
				if f.UntilDate, err = parseDate(until); err != nil {
					return err
				}
			}
			c, err := a.api()
			if err != nil {
				return err
			}
			plan, err := a.planRef()
			if err != nil {
				return err
			}
			switch {
			case category != "" || payee != "":
				var res ynab.HybridTransactionsResult
				if category != "" {
					id, err := a.findCategory(category)
					if err != nil {
						return err
					}
					res, err = c.GetTransactionsByCategory(a.ctx, plan, id, f)
					if err != nil {
						return err
					}
				} else {
					id, err := a.findPayee(payee)
					if err != nil {
						return err
					}
					res, err = c.GetTransactionsByPayee(a.ctx, plan, id, f)
					if err != nil {
						return err
					}
				}
				return a.emit(res, func() error { return a.hybridTable(res.Transactions) })
			default:
				var res ynab.TransactionsResult
				switch {
				case account != "":
					acc, err := a.findAccount(account)
					if err != nil {
						return err
					}
					res, err = c.GetTransactionsByAccount(a.ctx, plan, acc.ID, f)
					if err != nil {
						return err
					}
				case byMonth:
					m, err := parseMonth(month)
					if err != nil {
						return err
					}
					res, err = c.GetTransactionsByMonth(a.ctx, plan, m, f)
					if err != nil {
						return err
					}
				default:
					if res, err = c.GetTransactions(a.ctx, plan, f); err != nil {
						return err
					}
				}
				return a.emit(res, func() error { return a.transactionTable(res.Transactions) })
			}
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&account, "account", "", "only this account, by name or id")
	flags.StringVar(&category, "category", "", "only this category, by name, \"group: name\" or id")
	flags.StringVar(&payee, "payee", "", "only this payee, by name or id")
	flags.StringVarP(&month, "month", "m", "", "only this month: YYYY-MM, current, previous or next")
	flags.StringVar(&since, "since", "", "only transactions on or after this date")
	flags.StringVar(&until, "until", "", "only transactions on or before this date")
	typ = cobrax.AddEnumFlag(cmd, flags, "type", "", "", "only transactions of this type: "+choices(ynab.TransactionTypes), ynab.TransactionTypes...)
	flags.BoolVarP(&all, "all", "a", false, "list from the first transaction on when --since is not given")
	flags.Int64Var(&lastKnowledge, "last-knowledge", 0, "only what changed since this server knowledge")
	cmd.MarkFlagsMutuallyExclusive("account", "category", "payee")
	_ = cmd.RegisterFlagCompletionFunc("account", a.completeAccounts())
	_ = cmd.RegisterFlagCompletionFunc("category", a.completeCategories())
	_ = cmd.RegisterFlagCompletionFunc("payee", a.completePayees())
	return cmd
}

// state summarizes the cleared, approved and flag fields of a transaction.
func state(t ynab.TransactionSummary) string {
	var parts []string
	if t.Cleared != "" && t.Cleared != "uncleared" {
		parts = append(parts, t.Cleared)
	}
	if !t.Approved {
		parts = append(parts, "unapproved")
	}
	if f := str(t.FlagColor); f != "" {
		parts = append(parts, f)
	}
	return strings.Join(parts, ", ")
}

var transactionColumns = []column{{name: "date"}, {name: "account"}, {name: "payee", max: nameWidth}, {name: "category", max: nameWidth},
	{name: "memo", max: memoWidth}, {name: "amount", right: true, amount: true}, {name: "state"}, {name: "id"}}

func (a *app) transactionTable(txs []ynab.TransactionDetail) error {
	t := a.newTable(transactionColumns...)
	for _, tx := range txs {
		if tx.Deleted {
			continue
		}
		t.Append(tx.Date, tx.AccountName, str(tx.PayeeName), str(tx.CategoryName), str(tx.Memo),
			amount(tx.AmountFormatted, tx.Amount), state(tx.TransactionSummary), tx.ID)
		if a.output != format.Text {
			continue
		}
		for _, sub := range tx.Subtransactions {
			if sub.Deleted {
				continue
			}
			t.Append("", "", str(sub.PayeeName), "↳ "+str(sub.CategoryName), str(sub.Memo),
				amount(sub.AmountFormatted, sub.Amount), "", "")
		}
	}
	return t.Render()
}

func (a *app) hybridTable(txs []ynab.HybridTransaction) error {
	t := a.newTable(transactionColumns...)
	for _, tx := range txs {
		if tx.Deleted {
			continue
		}
		id := tx.ID
		if tx.Type == "subtransaction" {
			id = str(tx.ParentTransactionID)
		}
		t.Append(tx.Date, tx.AccountName, str(tx.PayeeName), str(tx.CategoryName), str(tx.Memo),
			amount(tx.AmountFormatted, tx.Amount), state(tx.TransactionSummary), id)
	}
	return t.Render()
}

func (a *app) showTransaction(tx ynab.TransactionDetail) error {
	if err := a.details([]field{
		{"id", tx.ID}, {"date", tx.Date},
		{"amount", amount(tx.AmountFormatted, tx.Amount)},
		{"account", tx.AccountName},
		{"payee", str(tx.PayeeName)},
		{"category", str(tx.CategoryName)},
		{"memo", str(tx.Memo)},
		{"cleared", tx.Cleared},
		{"approved", yesNo(tx.Approved)},
		{"flag", strings.TrimSpace(str(tx.FlagColor) + " " + str(tx.FlagName))},
		{"transfer account id", str(tx.TransferAccountID)},
		{"transfer transaction id", str(tx.TransferTransactionID)},
		{"matched transaction id", str(tx.MatchedTransactionID)},
		{"import id", str(tx.ImportID)},
		{"import payee name", str(tx.ImportPayeeName)},
		{"debt transaction type", str(tx.DebtTransactionType)},
		{"deleted", mark(tx.Deleted, "yes")},
	}); err != nil {
		return err
	}
	var subs []ynab.SubTransaction
	for _, s := range tx.Subtransactions {
		if !s.Deleted {
			subs = append(subs, s)
		}
	}
	if len(subs) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(a.out); err != nil {
		return err
	}
	t := a.newTable(column{name: "payee", max: nameWidth}, column{name: "category", max: nameWidth}, column{name: "memo", max: memoWidth},
		column{name: "amount", right: true, amount: true})
	for _, s := range subs {
		t.Append(str(s.PayeeName), str(s.CategoryName), str(s.Memo), amount(s.AmountFormatted, s.Amount))
	}
	return t.Render()
}

func (a *app) transactionsGetCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "get ID",
		Short: "Show a transaction with its subtransactions",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.api()
			if err != nil {
				return err
			}
			plan, err := a.planRef()
			if err != nil {
				return err
			}
			res, err := c.GetTransaction(a.ctx, plan, args[0])
			if err != nil {
				return err
			}
			return a.emit(res, func() error { return a.showTransaction(res.Transaction) })
		},
	}
}

// transactionFlags are the fields of a transaction to create or change.
type transactionFlags struct {
	account, date, payee, transferTo, category, memo, importID, body string
	amount                                                           amountFlags
	approved                                                         bool
	cleared, flag                                                    *cobrax.Enum
	splits                                                           []string
}

// flagNone removes a transaction's flag.
const flagNone = "none"

// flagColor returns the flag_color a --flag value sends: none clears it.
func flagColor(value string) ynab.Nullable[string] {
	if value == flagNone {
		return ynab.Null[string]()
	}
	return ynab.Value(value)
}

// flagChoices are the values of --flag.
var flagChoices = append(append([]string{}, ynab.FlagColors...), flagNone)

func (f *transactionFlags) add(cmd *cobra.Command, a *app, create bool) {
	flags := cmd.Flags()
	flags.StringVar(&f.account, "account", "", "account, by name or id")
	dateDefault := ""
	if create {
		dateDefault = "today"
	}
	flags.StringVar(&f.date, "date", dateDefault, "date: YYYY-MM-DD, today, yesterday, or days back such as 3d")
	f.amount.add(cmd, "transaction")
	flags.StringVar(&f.payee, "payee", "", "payee, by name or id; a name no payee has creates one")
	flags.StringVar(&f.transferTo, "transfer-to", "", "account to transfer to or from, by name or id, in place of --payee")
	flags.StringVar(&f.category, "category", "", "category, by name, \"group: name\" or id")
	flags.StringVar(&f.memo, "memo", "", "memo")
	f.cleared = cobrax.AddEnumFlag(cmd, flags, "cleared", "", "", "cleared status: "+choices(ynab.ClearedStatuses), ynab.ClearedStatuses...)
	approvedUsage := "whether the transaction is approved"
	if create {
		approvedUsage += "; --approved=false leaves it for review in YNAB"
	}
	flags.BoolVar(&f.approved, "approved", create, approvedUsage)
	f.flag = cobrax.AddEnumFlag(cmd, flags, "flag", "", "", "flag color: "+choices(flagChoices), flagChoices...)
	if create {
		flags.StringVar(&f.importID, "import-id", "", "import id, such as YNAB:-12500:2026-12-05:1, which keeps a transaction from being imported twice")
	}
	flags.StringArrayVar(&f.splits, "split", nil, splitUsage)
	cmd.MarkFlagsMutuallyExclusive("payee", "transfer-to")
	cmd.MarkFlagsMutuallyExclusive("category", "split")
	jsonFlag(cmd, &f.body, "transaction")
	_ = cmd.RegisterFlagCompletionFunc("account", a.completeAccounts())
	_ = cmd.RegisterFlagCompletionFunc("transfer-to", a.completeAccounts())
	_ = cmd.RegisterFlagCompletionFunc("category", a.completeCategories())
	_ = cmd.RegisterFlagCompletionFunc("payee", a.completePayees())
}

// transaction returns the transaction the flags describe: every field for a
// new one, only those given for a change.
func (f *transactionFlags) transaction(cmd *cobra.Command, a *app, create bool) (ynab.SaveTransaction, error) {
	var tx ynab.SaveTransaction
	flags := cmd.Flags()
	given := func(name string) bool { return flags.Changed(name) || (create && flags.Lookup(name).DefValue != "") }
	if f.account != "" {
		acc, err := a.findAccount(f.account)
		if err != nil {
			return tx, err
		}
		tx.AccountID = &acc.ID
	} else if create {
		return tx, errors.New("--account is required")
	}
	if given("date") {
		d, err := parseDate(f.date)
		if err != nil {
			return tx, err
		}
		tx.Date = &d
	}
	milli, hasAmount, err := f.amount.milliunits()
	if err != nil {
		return tx, err
	}
	if hasAmount {
		tx.Amount = &milli
	}
	if flags.Changed("payee") {
		if err := a.setPayee(f.payee, &tx.PayeeID, &tx.PayeeName); err != nil {
			return tx, err
		}
	}
	if flags.Changed("transfer-to") {
		payee, err := a.transferPayee(f.transferTo)
		if err != nil {
			return tx, err
		}
		tx.PayeeID = ynab.Value(payee)
	}
	if flags.Changed("category") {
		id, err := a.findCategory(f.category)
		if err != nil {
			return tx, err
		}
		tx.CategoryID = ynab.Value(id)
	}
	if flags.Changed("memo") {
		tx.Memo = ynab.Value(f.memo)
	}
	if flags.Changed("cleared") {
		tx.Cleared = new(f.cleared.Value())
	}
	if given("approved") {
		tx.Approved = new(f.approved)
	}
	if flags.Changed("flag") {
		tx.FlagColor = flagColor(f.flag.Value())
	}
	if create && flags.Changed("import-id") {
		tx.ImportID = ynab.Value(f.importID)
	}
	if len(f.splits) > 0 {
		var sum int64
		for _, s := range f.splits {
			sub, err := a.parseSplit(s)
			if err != nil {
				return tx, err
			}
			sum += sub.Amount
			tx.Subtransactions = append(tx.Subtransactions, sub)
		}
		if tx.Amount == nil {
			tx.Amount = &sum
		} else if *tx.Amount != sum {
			return tx, fmt.Errorf("the split parts add up to %s, not to the amount %s; "+
				"split amounts are signed like --amount, negative for outflows",
				ynab.FormatAmount(sum, nil), ynab.FormatAmount(*tx.Amount, nil))
		}
	}
	if create && tx.Amount == nil {
		return tx, errors.New("an amount is required: --amount, --outflow, --inflow or --split")
	}
	return tx, nil
}

// transferPayee returns the payee that transfers to or from an account.
func (a *app) transferPayee(account string) (string, error) {
	acc, err := a.findAccount(account)
	if err != nil {
		return "", err
	}
	if acc.TransferPayeeID == nil {
		return "", fmt.Errorf("account %q takes no transfers", acc.Name)
	}
	return *acc.TransferPayeeID, nil
}

// setPayee sets the payee of a transaction: the id of the payee the query
// names exactly, ignoring case, or else the name, which makes a new payee. A
// name goes with a null id, so a change replaces the payee a transaction had.
func (a *app) setPayee(query string, id, name *ynab.Nullable[string]) error {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil
	}
	if isID(q) {
		*id = ynab.Value(q)
		return nil
	}
	payees, err := a.payeeList()
	if err != nil {
		return err
	}
	for _, p := range payees {
		if strings.EqualFold(p.Name, q) {
			*id = ynab.Value(p.ID)
			return nil
		}
	}
	*id, *name = ynab.Null[string](), ynab.Value(q)
	return nil
}

// splitUsage describes the value of --split.
const splitUsage = `a part of a split transaction as "AMOUNT:CATEGORY[:PAYEE[:MEMO]]", given once per part; ` +
	`the parts add up to the amount. PAYEE ">ACCOUNT" transfers that part to or from ACCOUNT`

// parseSplit reads one part of a split transaction:
// AMOUNT:CATEGORY[:PAYEE[:MEMO]]. The memo may hold colons. A payee of
// ">ACCOUNT" makes the part a transfer to or from that account, as payee
// names hold colons, such as "Transfer : Savings", which the spec cannot.
func (a *app) parseSplit(spec string) (ynab.SaveSubTransaction, error) {
	var sub ynab.SaveSubTransaction
	parts := strings.SplitN(spec, ":", 4)
	if len(parts) < 2 {
		return sub, fmt.Errorf("invalid --split %q: use AMOUNT:CATEGORY[:PAYEE[:MEMO]]", spec)
	}
	milli, err := ynab.ParseAmount(parts[0])
	if err != nil {
		return sub, fmt.Errorf("invalid --split %q: %w", spec, err)
	}
	sub.Amount = milli
	if c := strings.TrimSpace(parts[1]); c != "" {
		id, err := a.findCategory(c)
		if err != nil {
			return sub, err
		}
		sub.CategoryID = ynab.Value(id)
	}
	if len(parts) > 2 {
		if target, ok := strings.CutPrefix(strings.TrimSpace(parts[2]), ">"); ok {
			payee, err := a.transferPayee(target)
			if err != nil {
				return sub, fmt.Errorf("invalid --split %q: %w", spec, err)
			}
			sub.PayeeID = ynab.Value(payee)
		} else if err := a.setPayee(parts[2], &sub.PayeeID, &sub.PayeeName); err != nil {
			return sub, err
		}
	}
	if len(parts) > 3 && parts[3] != "" {
		sub.Memo = ynab.Value(parts[3])
	}
	return sub, nil
}

// readTransactions reads transactions as JSON: {"transaction": {...}},
// {"transactions": [...]}, one transaction, or an array of them.
func readTransactions(path string) (ynab.PostTransactionsWrapper, error) {
	var req ynab.PostTransactionsWrapper
	data, err := readInput(path)
	if err != nil {
		return req, err
	}
	data = bytes.TrimSpace(data)
	if bytes.HasPrefix(data, []byte("[")) {
		return req, decodeStrict(data, &req.Transactions)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return req, fmt.Errorf("read --json: %w", err)
	}
	_, one := top["transaction"]
	_, many := top["transactions"]
	if one || many {
		err = decodeStrict(data, &req)
	} else {
		req.Transaction = &ynab.SaveTransaction{}
		err = decodeStrict(data, req.Transaction)
	}
	if err == nil && req.Transaction == nil && len(req.Transactions) == 0 {
		err = errors.New("read --json: no transaction")
	}
	return req, err
}

func (a *app) transactionsCreateCommand() *cobra.Command {
	var f transactionFlags
	cmd := &cobra.Command{
		Use:     "create",
		Aliases: []string{"add"},
		Short:   "Create a transaction, or several from JSON",
		Long: `Create a transaction from the flags, or one or several from --json.

The date defaults to today, and the transaction is approved unless
--approved=false. A split transaction takes one --split per part, each as
"AMOUNT:CATEGORY[:PAYEE[:MEMO]]"; the parts add up to the amount, which
may then be left out. A PAYEE of ">ACCOUNT" transfers that part to or from
ACCOUNT.

--json takes {"transaction": {...}}, {"transactions": [...]}, one transaction
or an array of them, with the fields of the API (amounts in milliunits).`,
		Example: `  ynab transactions create --account Checking --payee REWE --category Groceries --outflow 42,17
  ynab transactions create --account Checking --transfer-to Savings --outflow 500
  ynab transactions create --account Visa --payee Amazon \
      --split -25:Household --split -14.99:Books::Paperback
  ynab transactions create --account Checking --payee "Car Bank" \
      --split -62.12:Interest --split "-171.08::>Car Loan"
  ynab transactions create --json transactions.json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var req ynab.PostTransactionsWrapper
			if f.body != "" {
				if err := noFlagsWithJSON(cmd); err != nil {
					return err
				}
				var err error
				if req, err = readTransactions(f.body); err != nil {
					return err
				}
			} else {
				tx, err := f.transaction(cmd, a, true)
				if err != nil {
					return err
				}
				req.Transaction = &tx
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
			return a.emitSaveResult(res)
		},
	}
	f.add(cmd, a, true)
	return cmd
}

func (a *app) emitSaveResult(res ynab.SaveTransactionsResult) error {
	if len(res.DuplicateImportIDs) > 0 {
		notice.Warnf("Skipped as already imported: %s", strings.Join(res.DuplicateImportIDs, ", "))
	}
	return a.emit(res, func() error {
		if res.Transaction != nil {
			return a.showTransaction(*res.Transaction)
		}
		return a.transactionTable(res.Transactions)
	})
}

func (a *app) transactionsUpdateCommand() *cobra.Command {
	var f transactionFlags
	cmd := &cobra.Command{
		Use:   "update ID",
		Short: "Change a transaction",
		Long: `Change the fields of a transaction the flags give, or replace them with
--json, which takes {"transaction": {...}} or the transaction alone.`,
		Example: `  ynab transactions update 0a1b2c3d-... --category Restaurants --memo "Team lunch"
  ynab transactions update 0a1b2c3d-... --cleared cleared --flag none`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var req ynab.PutTransactionWrapper
			if f.body != "" {
				if err := noFlagsWithJSON(cmd); err != nil {
					return err
				}
				if err := readBody(f.body, "transaction", &req.Transaction); err != nil {
					return err
				}
				if !req.Transaction.ID.IsZero() || !req.Transaction.ImportID.IsZero() {
					return errors.New("read --json: the id and import_id of a transaction cannot be changed")
				}
			} else {
				tx, err := f.transaction(cmd, a, false)
				if err != nil {
					return err
				}
				if isEmptyTransaction(tx) {
					return errors.New("nothing to change: give at least one flag")
				}
				req.Transaction = tx
			}
			c, err := a.api()
			if err != nil {
				return err
			}
			plan, err := a.planRef()
			if err != nil {
				return err
			}
			res, err := c.UpdateTransaction(a.ctx, plan, args[0], req)
			if err != nil {
				return err
			}
			return a.emit(res, func() error { return a.showTransaction(res.Transaction) })
		},
	}
	f.add(cmd, a, false)
	return cmd
}

func isEmptyTransaction(tx ynab.SaveTransaction) bool {
	data, _ := json.Marshal(tx)
	return string(data) == "{}"
}

func (a *app) transactionsUpdateManyCommand() *cobra.Command {
	var body string
	cmd := &cobra.Command{
		Use:   "update-many --json FILE",
		Short: "Change several transactions at once from JSON",
		Long: `Change several transactions at once. --json takes {"transactions": [...]} or
an array; each transaction names itself with "id" or "import_id" and holds
the fields to change, with amounts in milliunits.`,
		Example: `  echo '[{"id": "0a1b2c3d-...", "approved": true}]' | ynab transactions update-many --json -`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var req ynab.PatchTransactionsWrapper
			data, err := readInput(body)
			if err != nil {
				return err
			}
			data = bytes.TrimSpace(data)
			if bytes.HasPrefix(data, []byte("[")) {
				err = decodeStrict(data, &req.Transactions)
			} else {
				err = decodeStrict(data, &req)
			}
			if err != nil {
				return err
			}
			if len(req.Transactions) == 0 {
				return errors.New("read --json: no transaction")
			}
			for i, tx := range req.Transactions {
				id, _ := tx.ID.Get()
				importID, _ := tx.ImportID.Get()
				if id == "" && importID == "" {
					return fmt.Errorf("read --json: transaction %d has neither id nor import_id", i+1)
				}
			}
			return a.patchTransactions(req)
		},
	}
	jsonFlag(cmd, &body, "transactions")
	_ = cmd.MarkFlagRequired("json")
	return cmd
}

func (a *app) patchTransactions(req ynab.PatchTransactionsWrapper) error {
	c, err := a.api()
	if err != nil {
		return err
	}
	plan, err := a.planRef()
	if err != nil {
		return err
	}
	res, err := c.UpdateTransactions(a.ctx, plan, req)
	if err != nil {
		return err
	}
	return a.emitSaveResult(res)
}

func (a *app) transactionsApproveCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "approve ID...",
		Short: "Approve transactions",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var req ynab.PatchTransactionsWrapper
			for _, id := range args {
				req.Transactions = append(req.Transactions, ynab.SaveTransaction{ID: ynab.Value(id), Approved: new(true)})
			}
			return a.patchTransactions(req)
		},
	}
}

func (a *app) transactionsDeleteCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "delete ID",
		Short: "Delete a transaction",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.api()
			if err != nil {
				return err
			}
			plan, err := a.planRef()
			if err != nil {
				return err
			}
			res, err := c.DeleteTransaction(a.ctx, plan, args[0])
			if err != nil {
				return err
			}
			return a.emit(res, func() error { return a.showTransaction(res.Transaction) })
		},
	}
}

func (a *app) transactionsImportCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "import",
		Short: "Ask YNAB to import from the linked accounts",
		Deprecated: "YNAB deprecated this endpoint: it imports nothing and returns no ids. " +
			"Use 'transactions create' with --import-id to import transactions of your own.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.api()
			if err != nil {
				return err
			}
			plan, err := a.planRef()
			if err != nil {
				return err
			}
			ids, err := c.ImportTransactions(a.ctx, plan)
			if err != nil {
				return err
			}
			return a.emit(map[string][]string{"transaction_ids": ids}, func() error {
				notice.Infof("%d transactions imported", len(ids))
				return nil
			})
		},
	}
}
