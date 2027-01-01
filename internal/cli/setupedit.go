package cli

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

func (a *app) setupEditCommand() *cobra.Command {
	names := make([]string, len(settingGroups))
	var list strings.Builder
	for i, g := range settingGroups {
		names[i] = g.name
		fmt.Fprintf(&list, "  %-10s %s\n", g.name, g.about)
	}
	return &cobra.Command{
		Use:   "edit [GROUP]",
		Short: "Change one group of the settings of the sync",
		Long: `Change settings of 'ynab transactions sync' without the other steps of setup.
Without GROUP it asks which group to change, until you are done. The groups:

` + list.String() + `
Enter keeps a value. The settings are stored once you are done; the file as it
was is kept as sync.yaml.bak. With --dry-run the new file is printed instead.
The token, the plan, the bank accounts and the timer are changed with
'ynab setup'.`,
		Example:   "  ynab setup edit\n  ynab setup edit cards",
		Args:      cobra.MatchAll(cobra.MaximumNArgs(1), cobra.OnlyValidArgs),
		ValidArgs: names,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := a.newSetup(cmd)
			if err != nil {
				return err
			}
			if _, err := a.api(); err != nil {
				return err
			}
			err = s.edit(args)
			if errors.Is(err, errSetupCancelled) {
				_, _ = fmt.Fprintln(a.out, "\nCancelled. The settings are as they were.")
				return nil
			}
			return err
		},
	}
}

// edit asks the settings of the group named, or of those picked one after
// another, and stores them.
func (s *setup) edit(group []string) error {
	path, err := syncConfigPath()
	if err != nil {
		return err
	}
	cfg, err := loadSyncSettings(path, false)
	if err != nil {
		return err
	}
	before, err := syncSettingsYAML(cfg)
	if err != nil {
		return err
	}
	if s.synced, err = s.syncedAccounts(cfg); err != nil {
		return err
	}
	s.finer = true
	s.hint("Enter keeps the value shown.")
	if len(group) > 0 {
		for _, g := range settingGroups {
			if g.name != group[0] {
				continue
			}
			if g.name != settingGroups[0].name && !cfg.anyRules() {
				return errors.New("YNAB matches the bookings (mode plain), so there is nothing to set here; change that with 'ynab setup edit matching'")
			}
			if err := g.ask(s, &cfg); err != nil {
				return err
			}
		}
	} else if err := s.editGroups(&cfg); err != nil {
		return err
	}
	if err := cfg.check(); err != nil {
		return err
	}
	after, err := syncSettingsYAML(cfg)
	if err != nil {
		return err
	}
	if bytes.Equal(before, after) {
		s.say("Nothing changed.")
		return nil
	}
	if s.a.dryRun {
		s.say("%s would be:\n\n%s", path, strings.TrimRight(string(after), "\n"))
		return nil
	}
	return s.saveSync(path, cfg)
}

// editGroups asks which group to change, until the user is done.
func (s *setup) editGroups(cfg *syncSettings) error {
	for {
		groups := settingGroups
		if !cfg.anyRules() {
			groups = groups[:1]
		}
		var options []string
		for _, g := range groups {
			options = append(options, g.name+": "+g.about)
		}
		options = append(options, "done: store the settings")
		s.say("")
		i, err := s.q.Choose("What do you want to change?", options, len(options)-1)
		if err != nil || i == len(groups) {
			return err
		}
		if err := groups[i].ask(s, cfg); err != nil {
			return err
		}
	}
}

// syncedAccounts are the YNAB accounts the settings fill, once each. A
// fetcher other than AqBanking has its own list of them, so with one every
// current account and card counts.
func (s *setup) syncedAccounts(cfg syncSettings) ([]syncedAccount, error) {
	accs, err := s.a.accounts()
	if err != nil {
		return nil, err
	}
	var out []syncedAccount
	for _, acc := range accs {
		if acc.Deleted || acc.Closed {
			continue
		}
		card := acc.Type == "creditCard"
		if cfg.Fetcher != fetcherAqbanking {
			if card || acc.Type == "checking" {
				out = append(out, syncedAccount{name: acc.Name, id: acc.ID, card: card})
			}
			continue
		}
		for _, name := range cfg.Aqbanking.Accounts {
			if strings.EqualFold(name, acc.Name) || name == acc.ID {
				out = append(out, syncedAccount{name: acc.Name, id: acc.ID, card: card})
				break
			}
		}
	}
	return out, nil
}
