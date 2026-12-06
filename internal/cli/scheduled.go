package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mittwald/cli-kit/cobrax"
	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

func (a *app) scheduledCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "scheduled",
		Aliases: []string{"scheduled-transactions", "sched"},
		Short:   "List, show, create, change and delete scheduled transactions",
	}
	cmd.AddCommand(a.scheduledListCommand(), a.scheduledGetCommand(), a.scheduledCreateCommand(),
		a.scheduledUpdateCommand(), a.scheduledDeleteCommand())
	return cmd
}

func (a *app) scheduledListCommand() *cobra.Command {
	var lastKnowledge int64
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the scheduled transactions of the plan",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.api()
			if err != nil {
				return err
			}
			plan, err := a.planRef()
			if err != nil {
				return err
			}
			res, err := c.GetScheduledTransactions(a.ctx, plan, lastKnowledge)
			if err != nil {
				return err
			}
			return a.emit(res, func() error {
				t := a.newTable(column{name: "next"}, column{name: "frequency"}, column{name: "account"},
					column{name: "payee", max: nameWidth}, column{name: "category", max: nameWidth}, column{name: "memo", max: memoWidth},
					column{name: "amount", right: true, amount: true}, column{name: "flag"}, column{name: "id"})
				for _, s := range res.ScheduledTransactions {
					if s.Deleted {
						continue
					}
					t.Append(s.DateNext, s.Frequency, s.AccountName, str(s.PayeeName), str(s.CategoryName),
						str(s.Memo), amount(s.AmountFormatted, s.Amount), str(s.FlagColor), s.ID)
				}
				return t.Render()
			})
		},
	}
	cmd.Flags().Int64Var(&lastKnowledge, "last-knowledge", 0, "only what changed since this server knowledge")
	return cmd
}

func (a *app) showScheduled(s ynab.ScheduledTransactionDetail) error {
	return a.emit(s, func() error {
		if err := a.details([]field{
			{"id", s.ID},
			{"first date", s.DateFirst}, {"next date", s.DateNext},
			{"frequency", s.Frequency},
			{"amount", amount(s.AmountFormatted, s.Amount)},
			{"account", s.AccountName},
			{"payee", str(s.PayeeName)},
			{"category", str(s.CategoryName)},
			{"memo", str(s.Memo)},
			{"flag", strings.TrimSpace(str(s.FlagColor) + " " + str(s.FlagName))},
			{"transfer account id", str(s.TransferAccountID)},
			{"deleted", mark(s.Deleted, "yes")},
		}); err != nil {
			return err
		}
		var subs []ynab.ScheduledSubTransaction
		for _, sub := range s.Subtransactions {
			if !sub.Deleted {
				subs = append(subs, sub)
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
		for _, sub := range subs {
			t.Append(str(sub.PayeeName), str(sub.CategoryName), str(sub.Memo), amount(sub.AmountFormatted, sub.Amount))
		}
		return t.Render()
	})
}

func (a *app) scheduledGetCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "get ID",
		Short: "Show a scheduled transaction",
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
			s, err := c.GetScheduledTransaction(a.ctx, plan, args[0])
			if err != nil {
				return err
			}
			return a.showScheduled(s)
		},
	}
}

// scheduledFlags are the fields of a scheduled transaction.
type scheduledFlags struct {
	account, date, payee, transferTo, category, memo, body string
	amount                                                 amountFlags
	flag, frequency                                        *cobrax.Enum
}

func (f *scheduledFlags) add(cmd *cobra.Command, a *app) {
	flags := cmd.Flags()
	flags.StringVar(&f.account, "account", "", "account, by name or id")
	flags.StringVar(&f.date, "date", "", "next date, YYYY-MM-DD or tomorrow, at most 5 years ahead")
	f.amount.add(cmd, "transaction")
	flags.StringVar(&f.payee, "payee", "", "payee, by name or id; a name no payee has creates one")
	flags.StringVar(&f.transferTo, "transfer-to", "", "account to transfer to or from, by name or id, in place of --payee")
	flags.StringVar(&f.category, "category", "", "category, by name, \"group: name\" or id")
	flags.StringVar(&f.memo, "memo", "", "memo")
	f.flag = cobrax.AddEnumFlag(cmd, flags, "flag", "", "", "flag color: "+choices(flagChoices), flagChoices...)
	f.frequency = cobrax.AddEnumFlag(cmd, flags, "frequency", "", "", "how often it repeats, never by default: "+choices(ynab.ScheduledFrequencies),
		ynab.ScheduledFrequencies...)
	cmd.MarkFlagsMutuallyExclusive("payee", "transfer-to")
	jsonFlag(cmd, &f.body, "scheduled transaction")
	_ = cmd.RegisterFlagCompletionFunc("account", a.completeAccounts())
	_ = cmd.RegisterFlagCompletionFunc("transfer-to", a.completeAccounts())
	_ = cmd.RegisterFlagCompletionFunc("category", a.completeCategories())
	_ = cmd.RegisterFlagCompletionFunc("payee", a.completePayees())
}

// apply sets the fields the flags give on s.
func (f *scheduledFlags) apply(cmd *cobra.Command, a *app, s *ynab.SaveScheduledTransaction) error {
	flags := cmd.Flags()
	if flags.Changed("account") {
		acc, err := a.findAccount(f.account)
		if err != nil {
			return err
		}
		s.AccountID = acc.ID
	}
	if flags.Changed("date") {
		d, err := parseDate(f.date)
		if err != nil {
			return err
		}
		s.Date = d
	}
	milli, hasAmount, err := f.amount.milliunits()
	if err != nil {
		return err
	}
	if hasAmount {
		s.Amount = &milli
	}
	if flags.Changed("payee") {
		s.PayeeID, s.PayeeName = ynab.Nullable[string]{}, ynab.Nullable[string]{}
		if err := a.setPayee(f.payee, &s.PayeeID, &s.PayeeName); err != nil {
			return err
		}
	}
	if flags.Changed("transfer-to") {
		payee, err := a.transferPayee(f.transferTo)
		if err != nil {
			return err
		}
		s.PayeeID, s.PayeeName = ynab.Value(payee), ynab.Nullable[string]{}
	}
	if flags.Changed("category") {
		id, err := a.findCategory(f.category)
		if err != nil {
			return err
		}
		s.CategoryID = ynab.Value(id)
	}
	if flags.Changed("memo") {
		s.Memo = ynab.Value(f.memo)
	}
	if flags.Changed("flag") {
		s.FlagColor = flagColor(f.flag.Value())
	}
	if flags.Changed("frequency") {
		s.Frequency = new(f.frequency.Value())
	}
	return nil
}

func (a *app) scheduledCreateCommand() *cobra.Command {
	var f scheduledFlags
	cmd := &cobra.Command{
		Use:     "create",
		Aliases: []string{"add"},
		Short:   "Create a scheduled transaction",
		Example: `  ynab scheduled create --account Checking --payee Landlord --category Rent \
      --outflow 950 --date 2027-01-01 --frequency monthly`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var req ynab.ScheduledTransactionWrapper
			if f.body != "" {
				if err := noFlagsWithJSON(cmd); err != nil {
					return err
				}
				if err := readBody(f.body, "scheduled_transaction", &req.ScheduledTransaction); err != nil {
					return err
				}
			} else {
				if f.account == "" || f.date == "" {
					return errors.New("--account and --date are required")
				}
				if err := f.apply(cmd, a, &req.ScheduledTransaction); err != nil {
					return err
				}
				if req.ScheduledTransaction.Frequency == nil {
					// the API requires it
					req.ScheduledTransaction.Frequency = new("never")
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
			s, err := c.CreateScheduledTransaction(a.ctx, plan, req)
			if err != nil {
				return err
			}
			return a.showScheduled(s)
		},
	}
	f.add(cmd, a)
	return cmd
}

func (a *app) scheduledUpdateCommand() *cobra.Command {
	var f scheduledFlags
	cmd := &cobra.Command{
		Use:   "update ID",
		Short: "Change a scheduled transaction",
		Long: `Change the fields of a scheduled transaction the flags give; the others keep
their values. A split scheduled transaction keeps its parts; as the API cannot
write them, its amount and category are not changed here. --json sends the
fields it holds, and needs at least account_id and date.`,
		Example: `  ynab scheduled update 0a1b2c3d-... --outflow 975 --memo "New rent"`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.api()
			if err != nil {
				return err
			}
			plan, err := a.planRef()
			if err != nil {
				return err
			}
			var req ynab.ScheduledTransactionWrapper
			if f.body != "" {
				if err := noFlagsWithJSON(cmd); err != nil {
					return err
				}
				if err := readBody(f.body, "scheduled_transaction", &req.ScheduledTransaction); err != nil {
					return err
				}
			} else {
				if !anyLocalFlag(cmd) {
					return errors.New("nothing to change: give at least one flag")
				}
				cur, err := c.GetScheduledTransaction(a.ctx, plan, args[0])
				if err != nil {
					return err
				}
				if len(cur.Subtransactions) > 0 {
					// The API cannot write the parts of a split, but it keeps
					// them, and every field a request leaves out. So a change
					// that leaves the amount and the category alone sends only
					// the fields it changes.
					for _, name := range []string{"amount", "outflow", "inflow", "category"} {
						if cmd.Flags().Changed(name) {
							return fmt.Errorf("this scheduled transaction is split, and the API cannot write "+
								"the parts of a split, so --%s would not match them: change it in YNAB", name)
						}
					}
					req.ScheduledTransaction = ynab.SaveScheduledTransaction{AccountID: cur.AccountID, Date: cur.DateNext}
				} else {
					req.ScheduledTransaction = ynab.SaveScheduledTransaction{
						AccountID:  cur.AccountID,
						Date:       cur.DateNext,
						Amount:     new(cur.Amount),
						PayeeID:    ynab.FromPtr(cur.PayeeID),
						CategoryID: ynab.FromPtr(cur.CategoryID),
						Memo:       ynab.FromPtr(cur.Memo),
						FlagColor:  ynab.FromPtr(cur.FlagColor),
						Frequency:  new(cur.Frequency),
					}
				}
				if err := f.apply(cmd, a, &req.ScheduledTransaction); err != nil {
					return err
				}
			}
			s, err := c.UpdateScheduledTransaction(a.ctx, plan, args[0], req)
			if err != nil {
				return err
			}
			return a.showScheduled(s)
		},
	}
	f.add(cmd, a)
	return cmd
}

func (a *app) scheduledDeleteCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "delete ID",
		Short: "Delete a scheduled transaction",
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
			s, err := c.DeleteScheduledTransaction(a.ctx, plan, args[0])
			if err != nil {
				return err
			}
			return a.showScheduled(s)
		},
	}
}
