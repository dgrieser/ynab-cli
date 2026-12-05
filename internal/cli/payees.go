package cli

import (
	"errors"

	"github.com/mittwald/cli-kit/cobrax"
	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

func (a *app) payeesCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "payees",
		Aliases: []string{"payee"},
		Short:   "List, show, create, change and delete payees",
	}
	cmd.AddCommand(a.payeesListCommand(), a.payeesGetCommand(), a.payeesCreateCommand(),
		a.payeesUpdateCommand(), a.payeesDeleteCommand())
	return cmd
}

func (a *app) payeesListCommand() *cobra.Command {
	var all bool
	var lastKnowledge int64
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the payees of the plan",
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
			res, err := c.GetPayees(a.ctx, plan, lastKnowledge)
			if err != nil {
				return err
			}
			return a.emit(res, func() error {
				t := a.newTable(column{name: "name"}, column{name: "categorization"}, column{name: "transfer"}, column{name: "id"})
				for _, p := range res.Payees {
					if p.Deleted || (p.Hidden && !all) {
						continue
					}
					name := p.Name
					if p.Hidden {
						name += " (hidden)"
					}
					t.Append(name, p.Categorization, mark(p.TransferAccountID != nil, "yes"), p.ID)
				}
				return t.Render()
			})
		},
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "include hidden payees in the text output")
	cmd.Flags().Int64Var(&lastKnowledge, "last-knowledge", 0, "only what changed since this server knowledge")
	return cmd
}

func (a *app) showPayee(p ynab.Payee) error {
	return a.emit(p, func() error {
		return a.details([]field{
			{"name", p.Name}, {"id", p.ID},
			{"hidden", yesNo(p.Hidden)},
			{"categorization", p.Categorization},
			{"default category id", str(p.DefaultCategoryID)},
			{"transfer account id", str(p.TransferAccountID)},
			{"deleted", mark(p.Deleted, "yes")},
		})
	})
}

func (a *app) emitPayeeResult(res ynab.PayeeResult) error {
	if a.structured() {
		return a.emit(res, nil)
	}
	return a.showPayee(res.Payee)
}

func (a *app) payeesGetCommand() *cobra.Command {
	return &cobra.Command{
		Use:               "get PAYEE",
		Short:             "Show a payee",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeFirstArg(a.completePayees()),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := a.findPayee(args[0])
			if err != nil {
				return err
			}
			c, _ := a.api()
			plan, _ := a.planRef()
			p, err := c.GetPayee(a.ctx, plan, id)
			if err != nil {
				return err
			}
			return a.showPayee(p)
		},
	}
}

func (a *app) payeesCreateCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "create NAME",
		Short: "Create a payee",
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
			res, err := c.CreatePayee(a.ctx, plan, ynab.PostPayeeWrapper{Payee: ynab.PostPayee{Name: args[0]}})
			if err != nil {
				return err
			}
			return a.emitPayeeResult(res)
		},
	}
}

func (a *app) payeesUpdateCommand() *cobra.Command {
	var name, defaultCategory, body string
	var hidden bool
	var categorization *cobrax.Enum
	cmd := &cobra.Command{
		Use:               "update PAYEE",
		Short:             "Change a payee: name, hidden, categorization or default category",
		Example:           `  ynab payees update "REWE Markt" --name REWE --categorization fixed --default-category Groceries`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeFirstArg(a.completePayees()),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := a.findPayee(args[0])
			if err != nil {
				return err
			}
			var req ynab.PatchPayeeWrapper
			flags := cmd.Flags()
			if body != "" {
				if err := noFlagsWithJSON(cmd); err != nil {
					return err
				}
				if err := readBody(body, "payee", &req.Payee); err != nil {
					return err
				}
			} else {
				if flags.Changed("name") {
					req.Payee.Name = new(name)
				}
				if flags.Changed("hidden") {
					req.Payee.Hidden = new(hidden)
				}
				if flags.Changed("categorization") {
					req.Payee.Categorization = new(categorization.Value())
				}
				if flags.Changed("default-category") {
					if defaultCategory == "none" {
						req.Payee.DefaultCategoryID = ynab.Null[string]()
					} else {
						cat, err := a.findCategory(defaultCategory)
						if err != nil {
							return err
						}
						req.Payee.DefaultCategoryID = ynab.Value(cat)
					}
				}
				if req == (ynab.PatchPayeeWrapper{}) {
					return errors.New("nothing to change: give at least one flag")
				}
			}
			c, _ := a.api()
			plan, _ := a.planRef()
			res, err := c.UpdatePayee(a.ctx, plan, id, req)
			if err != nil {
				return err
			}
			return a.emitPayeeResult(res)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "new name of the payee")
	cmd.Flags().BoolVar(&hidden, "hidden", false, "hide the payee, or show it again with --hidden=false")
	categorization = cobrax.AddEnumFlag(cmd, cmd.Flags(), "categorization", "", "",
		"how new transactions of the payee get a category: "+choices(ynab.PayeeCategorizations), ynab.PayeeCategorizations...)
	cmd.Flags().StringVar(&defaultCategory, "default-category", "", "category for --categorization fixed, by name or id, or none to remove it")
	_ = cmd.RegisterFlagCompletionFunc("default-category", a.completeCategories())
	jsonFlag(cmd, &body, "payee")
	return cmd
}

func (a *app) payeesDeleteCommand() *cobra.Command {
	var replacement string
	cmd := &cobra.Command{
		Use:   "delete PAYEE",
		Short: "Delete a payee",
		Long: `Delete a payee. Its transactions move to the payee --replacement names;
without one, the API decides what becomes of them.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeFirstArg(a.completePayees()),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := a.findPayee(args[0])
			if err != nil {
				return err
			}
			replacementID := ""
			if replacement != "" {
				if replacementID, err = a.findPayee(replacement); err != nil {
					return err
				}
				if replacementID == id {
					return errors.New("a payee cannot replace itself")
				}
			}
			c, _ := a.api()
			plan, _ := a.planRef()
			res, err := c.DeletePayee(a.ctx, plan, id, replacementID)
			if err != nil {
				return err
			}
			return a.emitPayeeResult(res)
		},
	}
	cmd.Flags().StringVar(&replacement, "replacement", "", "payee that takes over the transactions, by name or id")
	_ = cmd.RegisterFlagCompletionFunc("replacement", a.completePayees())
	return cmd
}

func (a *app) payeeLocationsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "payee-locations",
		Aliases: []string{"payee-location", "locations"},
		Short:   "List and show the places payees were used at",
	}
	var payee string
	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List payee locations, of all payees or of one",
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
			var locs []ynab.PayeeLocation
			if payee != "" {
				id, err := a.findPayee(payee)
				if err != nil {
					return err
				}
				locs, err = c.GetPayeeLocationsByPayee(a.ctx, plan, id)
				if err != nil {
					return err
				}
			} else if locs, err = c.GetPayeeLocations(a.ctx, plan); err != nil {
				return err
			}
			return a.emit(locs, func() error {
				return a.locationTable(locs)
			})
		},
	}
	list.Flags().StringVar(&payee, "payee", "", "only the locations of this payee, by name or id")
	_ = list.RegisterFlagCompletionFunc("payee", a.completePayees())
	get := &cobra.Command{
		Use:   "get ID",
		Short: "Show a payee location",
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
			loc, err := c.GetPayeeLocation(a.ctx, plan, args[0])
			if err != nil {
				return err
			}
			return a.emit(loc, func() error {
				return a.locationTable([]ynab.PayeeLocation{loc})
			})
		},
	}
	cmd.AddCommand(list, get)
	return cmd
}

func (a *app) locationTable(locs []ynab.PayeeLocation) error {
	names := map[string]string{}
	if payees, err := a.payeeList(); err == nil {
		for _, p := range payees {
			names[p.ID] = p.Name
		}
	}
	t := a.newTable(column{name: "payee"}, column{name: "latitude"}, column{name: "longitude"}, column{name: "id"})
	for _, l := range locs {
		if l.Deleted {
			continue
		}
		t.Append(names[l.PayeeID], l.Latitude, l.Longitude, l.ID)
	}
	return t.Render()
}
