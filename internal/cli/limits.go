package cli

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/ynab"
	"github.com/goccy/go-yaml"
	"github.com/mittwald/cli-kit/notice"
	"github.com/mittwald/cli-kit/term"
)

// accountID matches the id of an account.
var accountID = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// accountLimit is an account with its limit: how far below 0 its balance may
// go, such as the overdraft of a current account or the limit of a credit
// card. The amounts are in milliunits, as those of the API.
type accountLimit struct {
	AccountID      string `json:"account_id"`
	AccountName    string `json:"account_name"`
	Limit          int64  `json:"limit"`
	Balance        int64  `json:"balance"`
	ClearedBalance int64  `json:"cleared_balance"`
	// Left is what may still be spent, below 0 where the limit is exceeded;
	// LeftCleared the same by what the bank booked.
	Left        int64 `json:"left"`
	LeftCleared int64 `json:"left_cleared"`
}

// limitAmounts parses the limits of the configuration.
func (c appConfig) limitAmounts() (map[string]int64, error) {
	out := make(map[string]int64, len(c.Limits))
	for key, text := range c.Limits {
		v, err := ynab.ParseAmount(text)
		if err != nil {
			return nil, fmt.Errorf("limits: %s: %w", key, err)
		}
		if v < 0 {
			return nil, fmt.Errorf("limits: %s: %s: give how far below 0 the account may go, without a minus", key, text)
		}
		out[key] = v
	}
	return out, nil
}

// limitKeys are the keys of limits that mean acc: its id, then its name. A
// name, which only the user writes into the file, counts in every plan.
func limitKeys[V any](limits map[string]V, acc ynab.Account) []string {
	var byID, byName []string
	for _, key := range slices.Sorted(maps.Keys(limits)) {
		switch {
		case strings.EqualFold(key, acc.ID):
			byID = append(byID, key)
		case strings.EqualFold(key, acc.Name):
			byName = append(byName, key)
		}
	}
	return append(byID, byName...)
}

// limitsOf gives the accounts that have a limit, in their order, and the
// keys of the configuration no open account goes by.
func limitsOf(accounts []ynab.Account, limits map[string]int64) (found []accountLimit, unknown []string) {
	known := map[string]bool{}
	for _, acc := range accounts {
		if acc.Deleted || acc.Closed {
			continue
		}
		keys := limitKeys(limits, acc)
		for _, k := range keys {
			known[k] = true
		}
		if len(keys) == 0 {
			continue
		}
		l := limits[keys[0]]
		found = append(found, accountLimit{AccountID: acc.ID, AccountName: acc.Name, Limit: l,
			Balance: acc.Balance, ClearedBalance: acc.ClearedBalance, Left: l + acc.Balance, LeftCleared: l + acc.ClearedBalance})
	}
	for _, k := range slices.Sorted(maps.Keys(limits)) {
		if !known[k] {
			unknown = append(unknown, k)
		}
	}
	return found, unknown
}

func (a *app) accountsLimitCommand() *cobra.Command {
	var clear bool
	cmd := &cobra.Command{
		Use:     "limit [ACCOUNT [AMOUNT]]",
		Aliases: []string{"limits"},
		Short:   "Show or set how far below 0 an account may go",
		Long: `Show or set the limit of an account: how far below 0 its balance may go, such
as the overdraft (Dispo) of a current account or the limit of a credit card.
Limits are optional. YNAB does not know them: they are kept under limits in
config.yaml in the configuration directory (~/.config/ynab-cli), by the id of
the account. Written there by hand, a limit may go by the name as well, which
then counts in every plan.

Without AMOUNT, show the limits and what is left: by the balance in YNAB, and
by what the bank booked (cleared). --clear removes the limit of ACCOUNT.`,
		Example: `  ynab accounts limit
  ynab accounts limit Checking 3500
  ynab accounts limit Checking --clear`,
		Args:              cobra.MaximumNArgs(2),
		ValidArgsFunction: completeFirstArg(a.completeAccounts()),
		RunE: func(_ *cobra.Command, args []string) error {
			cfg, err := loadAppConfig()
			if err != nil {
				return err
			}
			if clear && len(args) != 1 {
				return errors.New("--clear takes ACCOUNT alone")
			}
			if clear || len(args) == 2 {
				return a.setLimit(cfg, args, clear)
			}
			limits, err := cfg.limitAmounts()
			if err != nil {
				return err
			}
			accounts, err := a.accounts()
			if err != nil {
				return err
			}
			found, unknown := limitsOf(accounts, limits)
			if len(args) == 1 {
				acc, err := a.findAccount(args[0])
				if err != nil {
					return err
				}
				found = slices.DeleteFunc(found, func(l accountLimit) bool { return l.AccountID != acc.ID })
			} else {
				for _, k := range unknown {
					if accountID.MatchString(k) {
						continue // of another plan
					}
					notice.Warnf("limits: the plan has no open account %q", k)
				}
			}
			if found == nil {
				found = []accountLimit{}
			}
			return a.emit(map[string]any{"limits": found}, func() error {
				if len(found) == 0 {
					notice.Infof("No limit set: ynab accounts limit ACCOUNT AMOUNT sets one")
					return nil
				}
				t := a.newTable(column{name: "name"},
					column{name: "limit", right: true, amount: true},
					column{name: "balance", right: true, amount: true},
					column{name: "left", right: true, amount: true},
					column{name: "cleared", right: true, amount: true},
					column{name: "left cleared", right: true, amount: true})
				for _, l := range found {
					t.Append(l.AccountName, ynab.FormatAmount(l.Limit, nil), ynab.FormatAmount(l.Balance, nil),
						ynab.FormatAmount(l.Left, nil), ynab.FormatAmount(l.ClearedBalance, nil), ynab.FormatAmount(l.LeftCleared, nil))
				}
				return t.Render()
			})
		},
	}
	cmd.Flags().BoolVar(&clear, "clear", false, "remove the limit of ACCOUNT")
	return cmd
}

// putLimit sets the limit of acc, one of accounts, or removes it where v is
// nil. It is kept by the id, with the name as a comment: other plans may have
// accounts of the same name. Removing it takes a limit by the name away too;
// other accounts of the plan that share the name keep it, by their ids.
func (c *appConfig) putLimit(accounts []ynab.Account, acc ynab.Account, v *int64) {
	limits := maps.Clone(c.Limits)
	if limits == nil {
		limits = map[string]string{}
	}
	if v != nil {
		for _, k := range limitKeys(limits, acc) {
			if k != acc.ID && strings.EqualFold(k, acc.ID) {
				delete(limits, k) // the id written by hand in other case
				delete(c.comments, limitPath(k))
			}
		}
		limits[acc.ID] = ynab.FormatAmount(*v, nil)
		c.nameLimit(acc)
		c.Limits = limits
		return
	}
	for _, other := range accounts {
		if other.ID == acc.ID || other.Deleted || other.Closed || !strings.EqualFold(other.Name, acc.Name) {
			continue
		}
		if keys := limitKeys(limits, other); len(keys) > 0 && !strings.EqualFold(keys[0], other.ID) {
			limits[other.ID] = limits[keys[0]]
			c.nameLimit(other)
		}
	}
	for _, k := range limitKeys(limits, acc) {
		delete(limits, k)
		delete(c.comments, limitPath(k))
	}
	c.Limits = limits
}

// limitPath is where the limit kept by key stands in config.yaml.
func limitPath(key string) string { return "$.limits." + key }

// nameLimit writes the name of acc beside its limit.
func (c *appConfig) nameLimit(acc ynab.Account) {
	if c.comments == nil {
		c.comments = yaml.CommentMap{}
	}
	c.comments[limitPath(acc.ID)] = []*yaml.Comment{yaml.LineComment(" " + term.PlainLine(acc.Name))}
}

// parseLimit reads a limit; -3500 is meant as 3500.
func parseLimit(text string) (int64, error) {
	v, err := ynab.ParseAmount(text)
	if v < 0 {
		v = -v
	}
	return v, err
}

// setLimit stores the limit args give for an account, or removes it.
func (a *app) setLimit(cfg appConfig, args []string, clear bool) error {
	acc, err := a.findAccount(args[0])
	if err != nil {
		return err
	}
	accounts, err := a.accounts()
	if err != nil {
		return err
	}
	what := "Limit of " + acc.Name + " removed from"
	if clear {
		if len(limitKeys(cfg.Limits, acc)) == 0 {
			notice.Infof("%s has no limit", acc.Name)
			return nil
		}
		cfg.putLimit(accounts, acc, nil)
	} else {
		v, err := parseLimit(args[1])
		if err != nil {
			return err
		}
		cfg.putLimit(accounts, acc, &v)
		what = fmt.Sprintf("Limit of %s, %s, stored in", acc.Name, ynab.FormatAmount(v, nil))
	}
	path, err := appConfigPath()
	if err != nil {
		return err
	}
	if a.dryRun {
		notice.Infof("Dry run, not done: %s %s", what, path)
		return nil
	}
	if _, err := saveAppConfig(cfg); err != nil {
		return err
	}
	notice.Successf("%s %s", what, path)
	return nil
}

// limitsGroup is the group of 'setup edit' that is not of the sync: it is
// kept in config.yaml, and there for every mode.
const limitsGroup, limitsAbout = "limits", "how far below 0 accounts may go: overdraft and card limits"

// stepLimits offers to enter the limits of the accounts.
func (s *setup) stepLimits() error {
	s.section("4. Limits of your accounts")
	cfg, err := loadAppConfig()
	if err != nil {
		return err
	}
	s.hint("Optional: with your overdraft and card limits, 'ynab accounts list' shows what is left of them.")
	ok, err := s.q.Confirm("Enter limits?", len(cfg.Limits) > 0)
	if err != nil || !ok {
		return err
	}
	if err := s.askLimits(&cfg); err != nil {
		return err
	}
	path, err := saveAppConfig(cfg)
	if err != nil {
		return err
	}
	s.say("Stored in %s.", path)
	return nil
}

// askLimits asks for the limit of each current account, card and line of
// credit.
func (s *setup) askLimits(cfg *appConfig) error {
	accounts, err := s.a.accounts()
	if err != nil {
		return err
	}
	s.hint(`Example: 3500 lets the account go down to -3500.00. "-" is for no limit known.`)
	for _, acc := range accounts {
		if acc.Deleted || acc.Closed {
			continue
		}
		prompt := "What is the credit limit of %s?"
		switch acc.Type {
		case "checking":
			prompt = "How far may %s be overdrawn (Dispo)?"
		case "creditCard", "lineOfCredit":
		default:
			if len(limitKeys(cfg.Limits, acc)) == 0 {
				continue
			}
			prompt = "How far below 0 may %s go?"
		}
		def := "-"
		if keys := limitKeys(cfg.Limits, acc); len(keys) > 0 {
			def = cfg.Limits[keys[0]]
		}
		for {
			text, err := s.q.Ask(fmt.Sprintf(prompt, acc.Name), def)
			if err != nil {
				return err
			}
			text = strings.TrimSpace(text)
			if text == def {
				break // as it is, however it is written
			}
			if text == "-" {
				cfg.putLimit(accounts, acc, nil)
				break
			}
			v, err := parseLimit(text)
			if err != nil {
				s.say(`Give an amount such as 3500, or "-" for none.`)
				continue
			}
			cfg.putLimit(accounts, acc, &v)
			break
		}
	}
	return nil
}
