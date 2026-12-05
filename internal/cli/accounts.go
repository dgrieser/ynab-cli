package cli

import (
	"errors"

	"github.com/mittwald/cli-kit/cobrax"
	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

func (a *app) accountsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "accounts",
		Aliases: []string{"account", "acc"},
		Short:   "List, show and create accounts",
	}
	cmd.AddCommand(a.accountsListCommand(), a.accountsGetCommand(), a.accountsCreateCommand())
	return cmd
}

func (a *app) accountsListCommand() *cobra.Command {
	var all bool
	var lastKnowledge int64
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the accounts of the plan",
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
			res, err := c.GetAccounts(a.ctx, plan, lastKnowledge)
			if err != nil {
				return err
			}
			return a.emit(res, func() error {
				t := a.newTable(column{name: "name"}, column{name: "type"}, column{name: "budget"},
					column{name: "balance", right: true, amount: true},
					column{name: "cleared", right: true, amount: true},
					column{name: "uncleared", right: true, amount: true},
					column{name: "id"})
				for _, acc := range res.Accounts {
					if acc.Deleted || (acc.Closed && !all) {
						continue
					}
					name := acc.Name
					if acc.Closed {
						name += " (closed)"
					}
					t.Append(name, string(acc.Type), mark(acc.OnBudget, "on"),
						amount(acc.BalanceFormatted, acc.Balance),
						amount(acc.ClearedBalanceFormatted, acc.ClearedBalance),
						amount(acc.UnclearedBalanceFormatted, acc.UnclearedBalance),
						acc.ID)
				}
				return t.Render()
			})
		},
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "include closed accounts in the text output")
	cmd.Flags().Int64Var(&lastKnowledge, "last-knowledge", 0, "only what changed since this server knowledge")
	return cmd
}

func (a *app) accountsGetCommand() *cobra.Command {
	return &cobra.Command{
		Use:               "get ACCOUNT",
		Short:             "Show an account",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeFirstArg(a.completeAccounts()),
		RunE: func(cmd *cobra.Command, args []string) error {
			found, err := a.findAccount(args[0])
			if err != nil {
				return err
			}
			c, _ := a.api()
			plan, _ := a.planRef()
			acc, err := c.GetAccount(a.ctx, plan, found.ID)
			if err != nil {
				return err
			}
			return a.showAccount(acc)
		},
	}
}

func (a *app) showAccount(acc ynab.Account) error {
	return a.emit(acc, func() error {
		fields := []field{
			{"name", acc.Name}, {"id", acc.ID}, {"type", string(acc.Type)},
			{"on budget", yesNo(acc.OnBudget)}, {"closed", yesNo(acc.Closed)},
			{"balance", amount(acc.BalanceFormatted, acc.Balance)},
			{"cleared balance", amount(acc.ClearedBalanceFormatted, acc.ClearedBalance)},
			{"uncleared balance", amount(acc.UnclearedBalanceFormatted, acc.UnclearedBalance)},
			{"note", str(acc.Note)},
			{"last reconciled", str(acc.LastReconciledAt)},
			{"direct import", mark(acc.DirectImportLinked, "linked") + mark(acc.DirectImportInError, ", in error")},
			{"transfer payee id", str(acc.TransferPayeeID)},
		}
		if acc.DebtOriginalBalance != nil {
			fields = append(fields, field{"debt original balance", ynab.FormatAmount(*acc.DebtOriginalBalance, nil)})
		}
		return a.details(fields)
	})
}

func (a *app) accountsCreateCommand() *cobra.Command {
	var name, balance, body string
	var typ *cobrax.Enum
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create an account",
		Example: `  ynab accounts create --name "Cash wallet" --type cash --balance 50
  ynab accounts create --json account.json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var req ynab.PostAccountWrapper
			if body != "" {
				if err := noFlagsWithJSON(cmd); err != nil {
					return err
				}
				if err := readBody(body, "account", &req.Account); err != nil {
					return err
				}
			} else {
				if name == "" || typ.Value() == "" {
					return errors.New("--name and --type are required")
				}
				milli := int64(0)
				if balance != "" {
					var err error
					if milli, err = ynab.ParseAmount(balance); err != nil {
						return err
					}
				}
				req.Account = ynab.SaveAccount{Name: name, Type: typ.Value(), Balance: milli}
			}
			c, err := a.api()
			if err != nil {
				return err
			}
			plan, err := a.planRef()
			if err != nil {
				return err
			}
			acc, err := c.CreateAccount(a.ctx, plan, req)
			if err != nil {
				return err
			}
			return a.showAccount(acc)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "name of the account")
	typ = cobrax.AddEnumFlag(cmd, cmd.Flags(), "type", "", "", "type of the account: "+choices(ynab.SaveAccountTypes), ynab.SaveAccountTypes...)
	cmd.Flags().StringVar(&balance, "balance", "0", "starting balance, such as 1250.00")
	jsonFlag(cmd, &body, "account")
	return cmd
}
