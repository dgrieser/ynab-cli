// Package cli is the command line of ynab.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/mittwald/cli-kit/buildinfo"
	"github.com/mittwald/cli-kit/cobrax"
	"github.com/mittwald/cli-kit/format"
	"github.com/mittwald/cli-kit/notice"
	"github.com/mittwald/cli-kit/secret"
	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

const long = `ynab reads and changes your YNAB plans (budgets) through the YNAB API.

Every operation of the API has a command. Accounts, categories, category
groups, payees and plans can be named by their name or their id: a name
matches exactly, ignoring case, or else by the part of it you type. Amounts
are decimal numbers in the plan's currency, such as 12.50 or -3,99; outflows
are negative.

The access token comes from --token-file, the environment variable
YNAB_TOKEN, or the keyring after 'ynab auth login'. Create a personal access
token at https://app.ynab.com/settings/developer.

The plan is --plan, the environment variable YNAB_PLAN, the default plan set
with 'ynab plans use' or 'ynab setup', or else the plan you used last.

'ynab setup' walks through all of it: the token, the default plan, and the
sync of bank accounts with AqBanking.`

// Environment variables the command line reads.
const (
	envToken   = "YNAB_TOKEN"
	envPlan    = "YNAB_PLAN"
	envBaseURL = "YNAB_BASE_URL"
)

// appName names the keyring service and the file store of the token.
const appName = "ynab-cli"

// app holds what the commands share during one run.
type app struct {
	plan      string
	output    format.Format
	dryRun    bool
	tokenFile string

	out io.Writer
	ctx context.Context

	client *ynab.Client
	planID string
	cache  cache
}

// verbose shows the debug notices.
var verbose bool

// newNotices prints the notices: with dates, paths, percentages and the like
// in the color of what they are.
func newNotices(debug bool) *notice.Printer {
	return notice.New(notice.Options{Theme: notice.Line.WithAutoHighlight(), Debug: debug})
}

// Root returns the command line.
func Root() *cobra.Command {
	a := &app{ctx: context.Background()}
	root := &cobra.Command{
		Use:           "ynab",
		Short:         "Command line for the YNAB API",
		Long:          long,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(cmd *cobra.Command, _ []string) {
			a.out = cmd.OutOrStdout()
			notice.Use(newNotices(verbose))
			a.ctx = cmd.Context()
			if a.ctx == nil {
				a.ctx = context.Background()
			}
		},
	}
	defaultPlan := os.Getenv(envPlan)
	if defaultPlan == "" {
		cfg, err := loadAppConfig()
		if err != nil {
			notice.Warnf("%v", err)
		}
		defaultPlan = cfg.Plan
	}
	if defaultPlan == "" {
		defaultPlan = ynab.LastUsedPlan
	}
	flags := root.PersistentFlags()
	flags.StringVarP(&a.plan, "plan", "p", defaultPlan,
		`plan (budget) by name or id, "last-used" or "default" (env `+envPlan+`)`)
	flags.VarP(format.NewValue(&a.output, format.Text, format.Default), "output", "o",
		"output format: "+format.Default.String())
	flags.BoolVar(&a.dryRun, "dry-run", false, "print the requests that would change data instead of sending them")
	flags.StringVar(&a.tokenFile, "token-file", "", `read the access token from this file, or "-" for stdin`)
	flags.BoolVarP(&verbose, "verbose", "v", false, "show debug output, such as the log of AqBanking")
	_ = root.RegisterFlagCompletionFunc("output", cobra.FixedCompletions(format.Default.Names(), cobra.ShellCompDirectiveNoFileComp))
	_ = root.RegisterFlagCompletionFunc("plan", a.completePlans)
	cobrax.AddColorFlag(root, "when to use color: auto, always or never")
	cobrax.SetVersion(root, buildinfo.Get())

	root.AddGroup(
		&cobra.Group{ID: "plan", Title: "Plans and accounts:"},
		&cobra.Group{ID: "budget", Title: "Budgeting:"},
		&cobra.Group{ID: "tx", Title: "Transactions:"},
		&cobra.Group{ID: "setup", Title: "Setup:"},
	)
	for _, c := range []struct {
		group string
		cmd   *cobra.Command
	}{
		{"plan", a.plansCommand()},
		{"plan", a.accountsCommand()},
		{"plan", a.userCommand()},
		{"budget", a.categoriesCommand()},
		{"budget", a.categoryGroupsCommand()},
		{"budget", a.monthsCommand()},
		{"budget", a.moneyMovementsCommand()},
		{"tx", a.transactionsCommand()},
		{"tx", a.scheduledCommand()},
		{"tx", a.payeesCommand()},
		{"tx", a.payeeLocationsCommand()},
		{"plan", a.serveCommand()},
		{"setup", a.setupCommand()},
		{"setup", a.authCommand()},
		{"setup", cobrax.NewVersionCommand(buildinfo.Get())},
	} {
		c.cmd.GroupID = c.group
		root.AddCommand(c.cmd)
	}
	root.SetCompletionCommandGroupID("setup")
	root.SetHelpCommandGroupID("setup")
	cobrax.AddCompletionInstall(cobrax.HardenCompletion(root))
	return root
}

// Execute runs the command line and returns the exit code.
func Execute() int {
	root := Root()
	root.SetArgs(passNegativeNumbers(root, cobrax.JoinSpacedBoolValues(root, os.Args[1:])))
	err := root.Execute()
	if err == nil || errors.Is(err, ynab.ErrDryRun) {
		return 0
	}
	notice.Error(err)
	return 1
}

// tokenResolver finds the access token.
func (a *app) tokenResolver() *secret.Resolver {
	var store secret.Store
	files, err := secret.NewFileStore(appName)
	if err != nil {
		store = secret.Fallback(secret.Keyring{Service: appName, Timeout: 30 * time.Second}, secret.Unavailable(err))
	} else {
		store = secret.Fallback(secret.Keyring{Service: appName, Timeout: 30 * time.Second}, files)
	}
	return &secret.Resolver{
		Name:      "access token",
		Label:     "YNAB personal access token",
		Account:   "token",
		Store:     store,
		Env:       envToken,
		File:      a.tokenFile,
		FileFlag:  "--token-file",
		StdinBusy: a.tokenFile != "-",
		TrimSpace: true,
		Hint:      "Create a personal access token at https://app.ynab.com/settings/developer",
	}
}

// api returns the API client, resolving the token on first use.
func (a *app) api() (*ynab.Client, error) {
	if a.client != nil {
		return a.client, nil
	}
	token, _, err := a.tokenResolver().Resolve()
	if err != nil {
		return nil, fmt.Errorf("%w (set %s or run 'ynab auth login')", err, envToken)
	}
	a.client = a.newClient(token)
	return a.client, nil
}

func (a *app) newClient(token string) *ynab.Client {
	c := &ynab.Client{
		BaseURL:   os.Getenv(envBaseURL),
		Token:     token,
		UserAgent: "ynab-cli/" + buildinfo.Get().Version,
	}
	if a.dryRun {
		c.DryRun = a.out
	}
	return c
}
