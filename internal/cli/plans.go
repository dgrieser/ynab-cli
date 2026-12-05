package cli

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"
)

func (a *app) userCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "user",
		Short: "Show the user the access token belongs to",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.api()
			if err != nil {
				return err
			}
			user, err := c.GetUser(a.ctx)
			if err != nil {
				return err
			}
			return a.emit(user, func() error {
				return a.details([]field{{"id", user.ID}})
			})
		},
	}
}

func (a *app) plansCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "plans",
		Aliases: []string{"plan", "budgets", "budget"},
		Short:   "List and show plans (budgets)",
	}
	cmd.AddCommand(a.plansListCommand(), a.plansGetCommand(), a.plansSettingsCommand())
	return cmd
}

func (a *app) plansListCommand() *cobra.Command {
	var includeAccounts bool
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the plans",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.api()
			if err != nil {
				return err
			}
			res, err := c.GetPlans(a.ctx, includeAccounts)
			if err != nil {
				return err
			}
			return a.emit(res, func() error {
				cols := []column{{name: "name"}, {name: "currency"}, {name: "first month"}, {name: "last month"},
					{name: "last modified"}, {name: "id"}}
				if includeAccounts {
					cols = slices.Insert(cols, 1, column{name: "accounts", right: true})
				}
				t := a.newTable(cols...)
				for _, p := range res.Plans {
					currency := ""
					if p.CurrencyFormat != nil {
						currency = p.CurrencyFormat.ISOCode
					}
					name := p.Name
					if res.DefaultPlan != nil && res.DefaultPlan.ID == p.ID {
						name += " (default)"
					}
					row := []string{name, currency, p.FirstMonth, p.LastMonth, p.LastModifiedOn, p.ID}
					if includeAccounts {
						row = slices.Insert(row, 1, fmt.Sprint(len(p.Accounts)))
					}
					t.Append(row...)
				}
				return t.Render()
			})
		},
	}
	cmd.Flags().BoolVar(&includeAccounts, "include-accounts", false, "include the accounts of each plan")
	return cmd
}

func (a *app) plansGetCommand() *cobra.Command {
	var lastKnowledge int64
	cmd := &cobra.Command{
		Use:   "get [PLAN]",
		Short: "Show a plan; JSON and YAML output carry every entity in it",
		Long: `Show a plan. The text output summarizes it; JSON and YAML output carry the
whole plan with every account, category, payee, month and transaction, or
only what changed since --last-knowledge.

PLAN defaults to --plan.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeFirstArg(a.completePlans),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := a.planArg(args)
			if err != nil {
				return err
			}
			c, err := a.api()
			if err != nil {
				return err
			}
			res, err := c.GetPlan(a.ctx, id, lastKnowledge)
			if err != nil {
				return err
			}
			return a.emit(res, func() error {
				p := res.Plan
				fields := []field{
					{"name", p.Name}, {"id", p.ID},
					{"first month", p.FirstMonth}, {"last month", p.LastMonth},
					{"last modified", p.LastModifiedOn},
				}
				if p.CurrencyFormat != nil {
					fields = append(fields, field{"currency", p.CurrencyFormat.ISOCode + " (" + p.CurrencyFormat.ExampleFormat + ")"})
				}
				if p.DateFormat != nil {
					fields = append(fields, field{"date format", p.DateFormat.Format})
				}
				fields = append(fields,
					field{"accounts", fmt.Sprint(len(p.Accounts))},
					field{"category groups", fmt.Sprint(len(p.CategoryGroups))},
					field{"categories", fmt.Sprint(len(p.Categories))},
					field{"payees", fmt.Sprint(len(p.Payees))},
					field{"months", fmt.Sprint(len(p.Months))},
					field{"transactions", fmt.Sprint(len(p.Transactions))},
					field{"scheduled transactions", fmt.Sprint(len(p.ScheduledTransactions))},
					field{"server knowledge", fmt.Sprint(res.ServerKnowledge)},
				)
				return a.details(fields)
			})
		},
	}
	cmd.Flags().Int64Var(&lastKnowledge, "last-knowledge", 0, "only what changed since this server knowledge")
	return cmd
}

func (a *app) plansSettingsCommand() *cobra.Command {
	return &cobra.Command{
		Use:               "settings [PLAN]",
		Short:             "Show the date and currency format of a plan",
		Long:              "Show the date and currency format of a plan. PLAN defaults to --plan.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeFirstArg(a.completePlans),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := a.planArg(args)
			if err != nil {
				return err
			}
			c, err := a.api()
			if err != nil {
				return err
			}
			s, err := c.GetPlanSettings(a.ctx, id)
			if err != nil {
				return err
			}
			return a.emit(s, func() error {
				cf := s.CurrencyFormat
				return a.details([]field{
					{"date format", s.DateFormat.Format},
					{"currency", cf.ISOCode},
					{"example", cf.ExampleFormat},
					{"symbol", cf.CurrencySymbol},
					{"symbol first", yesNo(cf.SymbolFirst)},
					{"display symbol", yesNo(cf.DisplaySymbol)},
					{"decimal digits", fmt.Sprint(cf.DecimalDigits)},
					{"decimal separator", cf.DecimalSeparator},
					{"group separator", cf.GroupSeparator},
				})
			})
		},
	}
}

// planArg returns the plan an optional argument names, or --plan.
func (a *app) planArg(args []string) (string, error) {
	if len(args) == 1 {
		return a.findPlan(args[0])
	}
	return a.planRef()
}
