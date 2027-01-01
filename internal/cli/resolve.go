package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mittwald/cli-kit/cobrax"
	"github.com/mittwald/cli-kit/pick"
	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// cache holds the lists name lookups need, fetched once per run.
type cache struct {
	plans      []ynab.PlanSummary
	accounts   []ynab.Account
	categories []ynab.CategoryGroupWithCategories
	payees     []ynab.Payee
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// isID reports whether s is written like an id of the API.
func isID(s string) bool { return uuidPattern.MatchString(s) }

// candidate is something a name may stand for.
type candidate struct {
	id string
	// names are the names it is known by, the first one shown.
	names []string
	// detail qualifies the name in a list of choices.
	detail string
}

// choose finds the candidate query names: by id, by a name equal to it
// ignoring case, or by a name containing it. When several match, a person at
// a terminal picks one; otherwise the error lists them.
func choose(kind, query string, cands []candidate) (string, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return "", fmt.Errorf("no %s given", kind)
	}
	for _, c := range cands {
		if strings.EqualFold(c.id, q) {
			return c.id, nil
		}
	}
	var exact, partial []candidate
	lower := strings.ToLower(q)
	for _, c := range cands {
		switch {
		case slices.ContainsFunc(c.names, func(n string) bool { return strings.EqualFold(n, q) }):
			exact = append(exact, c)
		case slices.ContainsFunc(c.names, func(n string) bool { return strings.Contains(strings.ToLower(n), lower) }):
			partial = append(partial, c)
		}
	}
	matches := exact
	if len(matches) == 0 {
		matches = partial
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("no %s matches %q", kind, q)
	case 1:
		return matches[0].id, nil
	}
	return pickOne(kind, q, matches)
}

// pickOne lets a person at a terminal choose among matches.
func pickOne(kind, query string, matches []candidate) (string, error) {
	items := make([]pick.Item, len(matches))
	for i, m := range matches {
		items[i] = pick.Item{Cells: []string{m.names[0], m.detail}, Detail: m.id}
	}
	i, err := pick.Select(os.Stdin, os.Stderr, pick.Options{
		Title:   "Which %s?",
		Subject: kind,
		Note:    fmt.Sprintf("%d match %q", len(matches), query),
		Items:   items,
	})
	if err == nil {
		return matches[i].id, nil
	}
	if !errors.Is(err, pick.ErrNotATerminal) {
		return "", err
	}
	names := make([]string, 0, len(matches))
	for i, m := range matches {
		if i == 8 {
			names = append(names, fmt.Sprintf("and %d more", len(matches)-i))
			break
		}
		names = append(names, fmt.Sprintf("%q", m.names[0]))
	}
	return "", fmt.Errorf("%q matches several %ss: %s; name one exactly or use its id",
		query, kind, strings.Join(names, ", "))
}

// planRef returns the plan to work on: an id, "last-used" or "default".
func (a *app) planRef() (string, error) {
	if a.planID != "" {
		return a.planID, nil
	}
	p := strings.TrimSpace(a.plan)
	if p == "" || p == ynab.LastUsedPlan || p == "default" || isID(p) {
		if p == "" {
			p = ynab.LastUsedPlan
		}
		a.planID = p
		return p, nil
	}
	id, err := a.findPlan(p)
	if err != nil {
		return "", err
	}
	a.planID = id
	return id, nil
}

// findPlan looks a plan up by name or id.
func (a *app) findPlan(query string) (string, error) {
	if q := strings.TrimSpace(query); q == ynab.LastUsedPlan || q == "default" || isID(q) {
		return q, nil
	}
	plans, err := a.plans()
	if err != nil {
		return "", err
	}
	cands := make([]candidate, len(plans))
	for i, p := range plans {
		cands[i] = candidate{id: p.ID, names: []string{p.Name}, detail: p.LastModifiedOn}
	}
	return choose("plan", query, cands)
}

func (a *app) plans() ([]ynab.PlanSummary, error) {
	if a.cache.plans != nil {
		return a.cache.plans, nil
	}
	c, err := a.api()
	if err != nil {
		return nil, err
	}
	res, err := c.GetPlans(a.ctx, false)
	if err != nil {
		return nil, err
	}
	a.cache.plans = res.Plans
	return res.Plans, nil
}

func (a *app) accounts() ([]ynab.Account, error) {
	if a.cache.accounts != nil {
		return a.cache.accounts, nil
	}
	c, err := a.api()
	if err != nil {
		return nil, err
	}
	plan, err := a.planRef()
	if err != nil {
		return nil, err
	}
	res, err := c.GetAccounts(a.ctx, plan, 0)
	if err != nil {
		return nil, err
	}
	a.cache.accounts = slices.DeleteFunc(res.Accounts, func(acc ynab.Account) bool { return acc.Deleted })
	return a.cache.accounts, nil
}

// findAccount looks an account up by name or id.
func (a *app) findAccount(query string) (ynab.Account, error) {
	accounts, err := a.accounts()
	if err != nil {
		return ynab.Account{}, err
	}
	cands := make([]candidate, 0, len(accounts))
	for _, acc := range accounts {
		detail := string(acc.Type)
		if acc.Closed {
			detail += ", closed"
		}
		cands = append(cands, candidate{id: acc.ID, names: []string{acc.Name}, detail: detail})
	}
	id, err := choose("account", query, cands)
	if err != nil {
		return ynab.Account{}, err
	}
	i := slices.IndexFunc(accounts, func(acc ynab.Account) bool { return acc.ID == id })
	return accounts[i], nil
}

func (a *app) categoryGroups() ([]ynab.CategoryGroupWithCategories, error) {
	if a.cache.categories != nil {
		return a.cache.categories, nil
	}
	c, err := a.api()
	if err != nil {
		return nil, err
	}
	plan, err := a.planRef()
	if err != nil {
		return nil, err
	}
	res, err := c.GetCategories(a.ctx, plan, 0)
	if err != nil {
		return nil, err
	}
	a.cache.categories = res.CategoryGroups
	return res.CategoryGroups, nil
}

// findCategory looks a category up by name, "group: name" or id.
func (a *app) findCategory(query string) (string, error) {
	groups, err := a.categoryGroups()
	if err != nil {
		return "", err
	}
	var cands []candidate
	for _, g := range groups {
		if g.Deleted {
			continue
		}
		for _, cat := range g.Categories {
			if cat.Deleted {
				continue
			}
			full := g.Name + ": " + cat.Name
			cands = append(cands, candidate{id: cat.ID, names: []string{full, cat.Name}, detail: mark(cat.Hidden, "hidden")})
		}
	}
	return choose("category", query, cands)
}

// findCategoryGroup looks a category group up by name or id.
func (a *app) findCategoryGroup(query string) (string, error) {
	groups, err := a.categoryGroups()
	if err != nil {
		return "", err
	}
	var cands []candidate
	for _, g := range groups {
		if !g.Deleted {
			cands = append(cands, candidate{id: g.ID, names: []string{g.Name}, detail: mark(g.Hidden, "hidden")})
		}
	}
	return choose("category group", query, cands)
}

func (a *app) payeeList() ([]ynab.Payee, error) {
	if a.cache.payees != nil {
		return a.cache.payees, nil
	}
	c, err := a.api()
	if err != nil {
		return nil, err
	}
	plan, err := a.planRef()
	if err != nil {
		return nil, err
	}
	res, err := c.GetPayees(a.ctx, plan, 0)
	if err != nil {
		return nil, err
	}
	a.cache.payees = slices.DeleteFunc(res.Payees, func(p ynab.Payee) bool { return p.Deleted })
	return a.cache.payees, nil
}

// findPayee looks a payee up by name or id.
func (a *app) findPayee(query string) (string, error) {
	payees, err := a.payeeList()
	if err != nil {
		return "", err
	}
	cands := make([]candidate, 0, len(payees))
	for _, p := range payees {
		cands = append(cands, candidate{id: p.ID, names: []string{p.Name}, detail: mark(p.Hidden, "hidden")})
	}
	return choose("payee", query, cands)
}

// Shell completion of names. It gives up silently when the API cannot be
// reached.

// completionTTL is how long the names offered are kept: each list costs a
// request of the 200 an hour the API allows.
const completionTTL = 10 * time.Minute

// completeNames completes the names list gives, which are of kind. They are
// kept per token, API and plan.
func (a *app) completeNames(kind string, list func() ([]string, error)) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if a.client == nil {
			token, _, err := a.tokenResolver().Lookup()
			if err != nil {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			a.client = a.newClient(token)
		}
		plan := a.plan
		if kind == "plans" {
			plan = ""
		}
		cache := cobrax.CompletionCache[[]string]{App: appName, TTL: completionTTL,
			Keep: func(names []string) bool { return len(names) > 0 }}
		scope := strings.Join([]string{kind, plan, a.client.BaseURL, a.client.Token}, "\x00")
		names, err := cache.Get(a.ctx, scope, func(ctx context.Context) ([]string, error) {
			old := a.ctx
			defer func() { a.ctx = old }()
			a.ctx = ctx
			return list()
		})
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		var out []cobra.Completion
		lower := strings.ToLower(typed) // as names are matched
		for _, n := range names {
			if strings.HasPrefix(strings.ToLower(n), lower) {
				out = append(out, n)
			}
		}
		return cobrax.SafeCompletions(out), cobra.ShellCompDirectiveNoFileComp
	}
}

func (a *app) completePlans(cmd *cobra.Command, args []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
	return a.completeNames("plans", func() ([]string, error) {
		plans, err := a.plans()
		names := make([]string, len(plans))
		for i, p := range plans {
			names[i] = p.Name
		}
		return names, err
	})(cmd, args, typed)
}

func (a *app) completeAccounts() cobra.CompletionFunc {
	return a.completeNames("accounts", func() ([]string, error) {
		accounts, err := a.accounts()
		var names []string
		for _, acc := range accounts {
			if !acc.Closed {
				names = append(names, acc.Name)
			}
		}
		return names, err
	})
}

func (a *app) completeCategories() cobra.CompletionFunc {
	return a.completeNames("categories", func() ([]string, error) {
		groups, err := a.categoryGroups()
		var names []string
		for _, g := range groups {
			for _, c := range g.Categories {
				if !c.Deleted && !c.Hidden && !g.Hidden {
					names = append(names, c.Name)
				}
			}
		}
		return names, err
	})
}

func (a *app) completeCategoryGroups() cobra.CompletionFunc {
	return a.completeNames("category groups", func() ([]string, error) {
		groups, err := a.categoryGroups()
		var names []string
		for _, g := range groups {
			if !g.Deleted && !g.Hidden {
				names = append(names, g.Name)
			}
		}
		return names, err
	})
}

func (a *app) completePayees() cobra.CompletionFunc {
	return a.completeNames("payees", func() ([]string, error) {
		payees, err := a.payeeList()
		var names []string
		for _, p := range payees {
			if !p.Hidden {
				names = append(names, p.Name)
			}
		}
		return names, err
	})
}

// completeFirstArg completes only the first argument.
func completeFirstArg(f cobra.CompletionFunc) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return f(cmd, args, typed)
	}
}
