package cli

import (
	"errors"
	"fmt"

	"github.com/mittwald/cli-kit/cobrax"
	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

func (a *app) categoriesCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "categories",
		Aliases: []string{"category", "cat"},
		Short:   "List, show, create and change categories, and assign money to them",
	}
	cmd.AddCommand(a.categoriesListCommand(), a.categoriesGetCommand(), a.categoriesCreateCommand(),
		a.categoriesUpdateCommand(), a.categoriesAssignCommand())
	return cmd
}

func (a *app) categoriesListCommand() *cobra.Command {
	var all bool
	var month string
	var lastKnowledge int64
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the categories by group, with the amounts of a month",
		Long: `List the categories by group, with the amounts of the current month, or of
--month. Hidden and internal categories show with --all.`,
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
			if month != "" {
				if lastKnowledge != 0 {
					return errors.New("--last-knowledge cannot be combined with --month")
				}
				m, err := parseMonth(month)
				if err != nil {
					return err
				}
				res, err := c.GetMonth(a.ctx, plan, m)
				if err != nil {
					return err
				}
				return a.emit(res.Categories, func() error {
					cats, names := a.arrange(res.Categories, all)
					return a.categoryTable(cats, names, all)
				})
			}
			res, err := c.GetCategories(a.ctx, plan, lastKnowledge)
			if err != nil {
				return err
			}
			return a.emit(res, func() error {
				var cats []ynab.Category
				names := map[string]string{}
				for _, g := range res.CategoryGroups {
					names[g.ID] = g.Name
					if g.Deleted || (!all && hiddenGroup(g.CategoryGroup)) {
						continue
					}
					cats = append(cats, g.Categories...)
				}
				return a.categoryTable(cats, names, all)
			})
		},
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "include hidden and internal categories in the text output")
	cmd.Flags().StringVarP(&month, "month", "m", "", "month as YYYY-MM, current, previous or next")
	cmd.Flags().Int64Var(&lastKnowledge, "last-knowledge", 0, "only what changed since this server knowledge")
	return cmd
}

func (a *app) categoryTable(cats []ynab.Category, groupNames map[string]string, all bool) error {
	t := a.newTable(column{name: "group", max: nameWidth}, column{name: "category", max: nameWidth},
		column{name: "assigned", right: true, amount: true},
		column{name: "activity", right: true, amount: true},
		column{name: "available", right: true, amount: true},
		column{name: "goal"}, column{name: "id"})
	for _, cat := range cats {
		if cat.Deleted || (!all && (cat.Hidden || cat.Internal)) {
			continue
		}
		group := cat.CategoryGroupName
		if group == "" {
			group = groupNames[cat.CategoryGroupID]
		}
		name := cat.Name
		if cat.Hidden {
			name += " (hidden)"
		}
		t.Append(group, name,
			amount(cat.BudgetedFormatted, cat.Budgeted),
			amount(cat.ActivityFormatted, cat.Activity),
			amount(cat.BalanceFormatted, cat.Balance),
			goal(cat), cat.ID)
	}
	return t.Render()
}

// creditCardPayments is the internal group YNAB shows like any other: it
// holds the payment category of each credit card account.
const creditCardPayments = "Credit Card Payments"

// hiddenGroup reports whether YNAB keeps a category group out of sight: one
// the user hid, or an internal one other than the credit card payments.
func hiddenGroup(g ynab.CategoryGroup) bool {
	return g.Hidden || (g.Internal && g.Name != creditCardPayments)
}

// goalTypes names the goal types of the API.
var goalTypes = map[string]string{
	"TB":   "target balance",
	"TBD":  "target balance by date",
	"MF":   "monthly funding",
	"NEED": "plan your spending",
	"DEBT": "debt",
}

// goal summarizes the goal of a category.
func goal(cat ynab.Category) string {
	if cat.GoalType == nil {
		return ""
	}
	s := goalTypes[*cat.GoalType]
	if s == "" {
		s = *cat.GoalType
	}
	if cat.GoalTarget != nil {
		s += " " + optAmount(cat.GoalTargetFormatted, cat.GoalTarget)
	}
	if cat.GoalPercentageComplete != nil {
		s += fmt.Sprintf(" (%d%%)", *cat.GoalPercentageComplete)
	}
	return s
}

func (a *app) categoriesGetCommand() *cobra.Command {
	var month string
	cmd := &cobra.Command{
		Use:               "get CATEGORY",
		Short:             "Show a category with the amounts of a month",
		Long:              `Show a category by name, "group: name" or id, with the amounts of the current month, or of --month.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeFirstArg(a.completeCategories()),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := a.findCategory(args[0])
			if err != nil {
				return err
			}
			c, _ := a.api()
			plan, _ := a.planRef()
			var cat ynab.Category
			if month != "" {
				m, err := parseMonth(month)
				if err != nil {
					return err
				}
				cat, err = c.GetMonthCategory(a.ctx, plan, m, id)
				if err != nil {
					return err
				}
			} else if cat, err = c.GetCategory(a.ctx, plan, id); err != nil {
				return err
			}
			return a.showCategory(cat)
		},
	}
	cmd.Flags().StringVarP(&month, "month", "m", "", "month as YYYY-MM, current, previous or next")
	return cmd
}

func (a *app) showCategory(cat ynab.Category) error {
	return a.emit(cat, func() error {
		return a.details([]field{
			{"name", cat.Name}, {"id", cat.ID},
			{"group", cat.CategoryGroupName}, {"group id", cat.CategoryGroupID},
			{"hidden", yesNo(cat.Hidden)},
			{"note", str(cat.Note)},
			{"assigned", amount(cat.BudgetedFormatted, cat.Budgeted)},
			{"activity", amount(cat.ActivityFormatted, cat.Activity)},
			{"available", amount(cat.BalanceFormatted, cat.Balance)},
			{"goal", goal(cat)},
			{"goal target date", str(cat.GoalTargetDate)},
			{"goal underfunded", optAmount(cat.GoalUnderFundedFormatted, cat.GoalUnderFunded)},
			{"goal funded", optAmount(cat.GoalOverallFundedFormatted, cat.GoalOverallFunded)},
			{"goal left", optAmount(cat.GoalOverallLeftFormatted, cat.GoalOverallLeft)},
			{"goal snoozed at", str(cat.GoalSnoozedAt)},
		})
	})
}

// categoryFlags are the fields of a category to create or change.
type categoryFlags struct {
	name, note, group, goalTarget, goalDate string
	goalWhole, noGoal                       bool
	goalFrequency                           *cobrax.Enum
	body                                    string
}

func (f *categoryFlags) add(cmd *cobra.Command, a *app) {
	cmd.Flags().StringVar(&f.name, "name", "", "name of the category")
	cmd.Flags().StringVar(&f.note, "note", "", "note of the category")
	cmd.Flags().StringVar(&f.group, "group", "", "category group by name or id")
	cmd.Flags().StringVar(&f.goalTarget, "goal-target", "", "goal target amount, such as 300")
	cmd.Flags().StringVar(&f.goalDate, "goal-date", "", "goal target date as YYYY-MM-DD")
	cmd.Flags().BoolVar(&f.goalWhole, "goal-needs-whole-amount", false,
		"whether the goal needs the whole amount each period, not only what is left (needs a monthly goal)")
	cmd.Flags().BoolVar(&f.noGoal, "no-goal", false, "remove the goal of the category")
	cmd.MarkFlagsMutuallyExclusive("no-goal", "goal-target")
	cmd.MarkFlagsMutuallyExclusive("no-goal", "goal-date")
	f.goalFrequency = cobrax.AddEnumFlag(cmd, cmd.Flags(), "goal-frequency", "", "", "goal frequency: "+choices(ynab.GoalFrequencies), ynab.GoalFrequencies...)
	_ = cmd.RegisterFlagCompletionFunc("group", a.completeCategoryGroups())
	jsonFlag(cmd, &f.body, "category")
}

// request returns the category the flags describe.
func (f *categoryFlags) request(cmd *cobra.Command, a *app) (ynab.CategoryWrapper, error) {
	var req ynab.CategoryWrapper
	if f.body != "" {
		if err := noFlagsWithJSON(cmd); err != nil {
			return req, err
		}
		return req, readBody(f.body, "category", &req.Category)
	}
	cat := &req.Category
	flags := cmd.Flags()
	if flags.Changed("name") {
		cat.Name = ynab.Value(f.name)
	}
	if flags.Changed("note") {
		cat.Note = ynab.Value(f.note)
	}
	if flags.Changed("group") {
		id, err := a.findCategoryGroup(f.group)
		if err != nil {
			return req, err
		}
		cat.CategoryGroupID = &id
	}
	if flags.Changed("goal-target") {
		v, err := ynab.ParseAmount(f.goalTarget)
		if err != nil {
			return req, err
		}
		cat.GoalTarget = ynab.Value(v)
	}
	if f.noGoal {
		cat.GoalTarget = ynab.Null[int64]()
	}
	if flags.Changed("goal-date") {
		d, err := parseDate(f.goalDate)
		if err != nil {
			return req, err
		}
		cat.GoalTargetDate = ynab.Value(d)
	}
	if flags.Changed("goal-needs-whole-amount") {
		cat.GoalNeedsWholeAmount = ynab.Value(f.goalWhole)
	}
	if flags.Changed("goal-frequency") {
		cat.GoalFrequency = new(f.goalFrequency.Value())
	}
	return req, nil
}

func (a *app) categoriesCreateCommand() *cobra.Command {
	var f categoryFlags
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a category",
		Example: `  ynab categories create --name Groceries --group "Everyday expenses"
  ynab categories create --name Vacation --group Savings --goal-target 1500 --goal-date 2027-07-01`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if f.body == "" && (f.name == "" || f.group == "") {
				return errors.New("--name and --group are required")
			}
			req, err := f.request(cmd, a)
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
			res, err := c.CreateCategory(a.ctx, plan, req)
			if err != nil {
				return err
			}
			return a.emitCategoryResult(res)
		},
	}
	f.add(cmd, a)
	return cmd
}

func (a *app) emitCategoryResult(res ynab.CategoryResult) error {
	if a.structured() {
		return a.emit(res, nil)
	}
	return a.showCategory(res.Category)
}

func (a *app) categoriesUpdateCommand() *cobra.Command {
	var f categoryFlags
	cmd := &cobra.Command{
		Use:               "update CATEGORY",
		Short:             "Change a category: name, note, group or goal",
		Example:           `  ynab categories update Groceries --goal-target 400 --goal-frequency monthly`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeFirstArg(a.completeCategories()),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := a.findCategory(args[0])
			if err != nil {
				return err
			}
			req, err := f.request(cmd, a)
			if err != nil {
				return err
			}
			if req == (ynab.CategoryWrapper{}) {
				return errors.New("nothing to change: give at least one flag")
			}
			c, _ := a.api()
			plan, _ := a.planRef()
			res, err := c.UpdateCategory(a.ctx, plan, id, req)
			if err != nil {
				return err
			}
			return a.emitCategoryResult(res)
		},
	}
	f.add(cmd, a)
	return cmd
}

func (a *app) categoriesAssignCommand() *cobra.Command {
	var month string
	cmd := &cobra.Command{
		Use:   "assign CATEGORY AMOUNT",
		Short: "Set the amount assigned to a category in a month",
		Long: `Set the amount assigned (budgeted) to a category in the current month, or in
--month. The amount replaces what was assigned before.`,
		Example:           `  ynab categories assign Groceries 450 --month next`,
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: completeFirstArg(a.completeCategories()),
		RunE: func(cmd *cobra.Command, args []string) error {
			milli, err := ynab.ParseAmount(args[1])
			if err != nil {
				return err
			}
			m, err := parseMonth(month)
			if err != nil {
				return err
			}
			id, err := a.findCategory(args[0])
			if err != nil {
				return err
			}
			c, _ := a.api()
			plan, _ := a.planRef()
			res, err := c.UpdateMonthCategory(a.ctx, plan, m, id,
				ynab.MonthCategoryWrapper{Category: ynab.SaveMonthCategory{Budgeted: milli}})
			if err != nil {
				return err
			}
			return a.emitCategoryResult(res)
		},
	}
	cmd.Flags().StringVarP(&month, "month", "m", "current", "month as YYYY-MM, current, previous or next")
	return cmd
}

func (a *app) categoryGroupsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "category-groups",
		Aliases: []string{"category-group", "groups", "group"},
		Short:   "List, create and rename category groups",
	}
	cmd.AddCommand(a.categoryGroupsListCommand(), a.categoryGroupsCreateCommand(), a.categoryGroupsUpdateCommand())
	return cmd
}

func (a *app) categoryGroupsListCommand() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the category groups",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			groups, err := a.categoryGroups()
			if err != nil {
				return err
			}
			var out []ynab.CategoryGroup
			for _, g := range groups {
				if !g.Deleted && (all || !hiddenGroup(g.CategoryGroup)) {
					out = append(out, g.CategoryGroup)
				}
			}
			return a.emit(out, func() error {
				t := a.newTable(column{name: "name"}, column{name: "categories", right: true}, column{name: "id"})
				for _, g := range groups {
					if g.Deleted || (!all && hiddenGroup(g.CategoryGroup)) {
						continue
					}
					name := g.Name
					if g.Hidden {
						name += " (hidden)"
					}
					t.Append(name, fmt.Sprint(len(g.Categories)), g.ID)
				}
				return t.Render()
			})
		},
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "include hidden and internal groups")
	return cmd
}

func (a *app) emitCategoryGroupResult(res ynab.CategoryGroupResult) error {
	return a.emit(res, func() error {
		g := res.CategoryGroup
		return a.details([]field{{"name", g.Name}, {"id", g.ID}, {"hidden", yesNo(g.Hidden)}})
	})
}

func (a *app) categoryGroupsCreateCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "create NAME",
		Short: "Create a category group",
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
			res, err := c.CreateCategoryGroup(a.ctx, plan,
				ynab.CategoryGroupWrapper{CategoryGroup: ynab.SaveCategoryGroup{Name: args[0]}})
			if err != nil {
				return err
			}
			return a.emitCategoryGroupResult(res)
		},
	}
}

func (a *app) categoryGroupsUpdateCommand() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:               "update GROUP --name NAME",
		Short:             "Rename a category group",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeFirstArg(a.completeCategoryGroups()),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := a.findCategoryGroup(args[0])
			if err != nil {
				return err
			}
			c, _ := a.api()
			plan, _ := a.planRef()
			res, err := c.UpdateCategoryGroup(a.ctx, plan, id,
				ynab.CategoryGroupWrapper{CategoryGroup: ynab.SaveCategoryGroup{Name: name}})
			if err != nil {
				return err
			}
			return a.emitCategoryGroupResult(res)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "new name of the group")
	_ = cmd.MarkFlagRequired("name")
	return cmd
}
