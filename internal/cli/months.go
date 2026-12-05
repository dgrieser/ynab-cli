package cli

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

func (a *app) monthsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "months",
		Aliases: []string{"month"},
		Short:   "List months and show one with its categories",
	}
	var lastKnowledge int64
	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the months of the plan",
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
			res, err := c.GetMonths(a.ctx, plan, lastKnowledge)
			if err != nil {
				return err
			}
			return a.emit(res, func() error {
				t := a.newTable(column{name: "month"},
					column{name: "income", right: true, amount: true},
					column{name: "assigned", right: true, amount: true},
					column{name: "activity", right: true, amount: true},
					column{name: "ready to assign", right: true, amount: true},
					column{name: "age of money", right: true})
				for _, m := range res.Months {
					if m.Deleted {
						continue
					}
					t.Append(monthOf(m.Month),
						amount(m.IncomeFormatted, m.Income),
						amount(m.BudgetedFormatted, m.Budgeted),
						amount(m.ActivityFormatted, m.Activity),
						amount(m.ToBeBudgetedFormatted, m.ToBeBudgeted),
						ageOfMoney(m.AgeOfMoney))
				}
				return t.Render()
			})
		},
	}
	list.Flags().Int64Var(&lastKnowledge, "last-knowledge", 0, "only what changed since this server knowledge")

	var all bool
	get := &cobra.Command{
		Use:   "get [MONTH]",
		Short: "Show a month with the amounts of its categories",
		Long:  "Show a month with the amounts of its categories. MONTH is YYYY-MM, current (the default), previous or next.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			month := "current"
			if len(args) == 1 {
				month = args[0]
			}
			m, err := parseMonth(month)
			if err != nil {
				return err
			}
			c, err := a.api()
			if err != nil {
				return err
			}
			plan, err := a.planRef()
			if err != nil {
				return err
			}
			res, err := c.GetMonth(a.ctx, plan, m)
			if err != nil {
				return err
			}
			return a.emit(res, func() error {
				if err := a.details([]field{
					{"month", monthOf(res.Month)},
					{"income", amount(res.IncomeFormatted, res.Income)},
					{"assigned", amount(res.BudgetedFormatted, res.Budgeted)},
					{"activity", amount(res.ActivityFormatted, res.Activity)},
					{"ready to assign", amount(res.ToBeBudgetedFormatted, res.ToBeBudgeted)},
					{"age of money", ageOfMoney(res.AgeOfMoney)},
					{"note", str(res.Note)},
				}); err != nil {
					return err
				}
				if _, err := fmt.Fprintln(a.out); err != nil {
					return err
				}
				cats, names := a.arrange(res.Categories, all)
				return a.categoryTable(cats, names, all)
			})
		},
	}
	get.Flags().BoolVarP(&all, "all", "a", false, "include hidden and internal categories")
	cmd.AddCommand(list, get)
	return cmd
}

// arrange puts the categories of a month in the order the plan shows them
// and returns the names of their groups. Unless all is set, it leaves out the
// categories of hidden, internal and deleted groups, as the plan's listing
// does. Without the plan's categories, the month's order and names stay.
func (a *app) arrange(cats []ynab.Category, all bool) ([]ynab.Category, map[string]string) {
	names := map[string]string{}
	groups, err := a.categoryGroups()
	if err != nil {
		return cats, names
	}
	order := map[string]int{}
	hidden := map[string]bool{}
	for _, g := range groups {
		names[g.ID] = g.Name
		hidden[g.ID] = g.Deleted || hiddenGroup(g.CategoryGroup)
		for _, c := range g.Categories {
			order[c.ID] = len(order)
		}
	}
	sorted := slices.DeleteFunc(slices.Clone(cats), func(c ynab.Category) bool {
		return !all && hidden[c.CategoryGroupID]
	})
	slices.SortStableFunc(sorted, func(x, y ynab.Category) int {
		ox, okx := order[x.ID]
		oy, oky := order[y.ID]
		switch {
		case okx && oky:
			return ox - oy
		case okx:
			return -1
		case oky:
			return 1
		}
		return 0
	})
	return sorted, names
}

func ageOfMoney(days *int) string {
	if days == nil {
		return ""
	}
	return fmt.Sprintf("%d days", *days)
}

func (a *app) moneyMovementsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "money-movements",
		Aliases: []string{"money-movement", "moves"},
		Short:   "List money moved between categories",
	}
	var month string
	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the money movements, of all months or of --month",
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
			var res ynab.MoneyMovementsResult
			if month != "" {
				m, err := parseMonth(month)
				if err != nil {
					return err
				}
				res, err = c.GetMoneyMovementsByMonth(a.ctx, plan, m)
				if err != nil {
					return err
				}
			} else if res, err = c.GetMoneyMovements(a.ctx, plan); err != nil {
				return err
			}
			return a.emit(res, func() error {
				names := a.categoryNames()
				t := a.newTable(column{name: "month"}, column{name: "moved at"}, column{name: "from", max: nameWidth * 2}, column{name: "to", max: nameWidth * 2},
					column{name: "amount", right: true}, column{name: "note", max: memoWidth}, column{name: "id"})
				for _, mv := range res.MoneyMovements {
					t.Append(monthOf(str(mv.Month)), str(mv.MovedAt), names.of(mv.FromCategoryID), names.of(mv.ToCategoryID),
						amount(mv.AmountFormatted, mv.Amount), str(mv.Note), mv.ID)
				}
				return t.Render()
			})
		},
	}
	list.Flags().StringVarP(&month, "month", "m", "", "month as YYYY-MM, current, previous or next")

	var groupMonth string
	groups := &cobra.Command{
		Use:   "groups",
		Short: "List the groups of money movements, of all months or of --month",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.api()
			if err != nil {
				return err
			}
			plan, err := a.planRef()
			if err != nil {
				return err
			}
			var res ynab.MoneyMovementGroupsResult
			if groupMonth != "" {
				m, err := parseMonth(groupMonth)
				if err != nil {
					return err
				}
				res, err = c.GetMoneyMovementGroupsByMonth(a.ctx, plan, m)
				if err != nil {
					return err
				}
			} else if res, err = c.GetMoneyMovementGroups(a.ctx, plan); err != nil {
				return err
			}
			return a.emit(res, func() error {
				t := a.newTable(column{name: "month"}, column{name: "created at"}, column{name: "note"}, column{name: "id"})
				for _, g := range res.MoneyMovementGroups {
					t.Append(monthOf(g.Month), g.GroupCreatedAt, str(g.Note), g.ID)
				}
				return t.Render()
			})
		},
	}
	groups.Flags().StringVarP(&groupMonth, "month", "m", "", "month as YYYY-MM, current, previous or next")
	cmd.AddCommand(list, groups)
	return cmd
}

// categoryNameMap maps category ids to "group: name".
type categoryNameMap map[string]string

// of returns the name of a category; no category is Ready to Assign, where
// money comes from and goes to.
func (m categoryNameMap) of(id *string) string {
	if id == nil {
		return "Ready to Assign"
	}
	if name, ok := m[*id]; ok {
		return name
	}
	return *id
}

// categoryNames maps category ids to "group: name", or is empty when the
// categories cannot be read.
func (a *app) categoryNames() categoryNameMap {
	names := categoryNameMap{}
	groups, err := a.categoryGroups()
	if err != nil {
		return names
	}
	for _, g := range groups {
		for _, c := range g.Categories {
			names[c.ID] = g.Name + ": " + c.Name
		}
	}
	return names
}

// monthOf shortens a month's first day to YYYY-MM.
func monthOf(date string) string {
	if len(date) >= 7 {
		return date[:7]
	}
	return date
}
