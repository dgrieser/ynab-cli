package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
)

// syncSettings are the settings of 'transactions sync'. They come from the
// built-in defaults, then the configuration file, then, for one account, its
// section under accounts, and last the flags given.
type syncSettings struct {
	// Fetcher fetches the bookings: "aqbanking" runs aqbanking-cli as the
	// section aqbanking says; anything else is a program that prints what
	// 'ynab-fints fetch' prints, such as ynab-fints.
	Fetcher string `yaml:"fetcher"`
	// Aqbanking tells how to run AqBanking and where its accounts go.
	Aqbanking aqbankingSettings `yaml:"aqbanking"`
	// Approved approves the bookings instead of leaving them for review.
	Approved bool `yaml:"approved"`
	// MatchDays is how many days apart a booking and a transaction in YNAB
	// may be dated to count as one: an import of the bank link or of
	// import-csv, or a planned transaction of another amount.
	MatchDays int `yaml:"match_days"`
	// LookBackDays is how far before the first booking the transactions of
	// the account are read: the planned ones and the estimates.
	LookBackDays int `yaml:"look_back_days"`
	// YNABMatchDays is how far apart YNAB itself matches an import to a
	// planned transaction of the same amount.
	YNABMatchDays int `yaml:"ynab_match_days"`

	Payees    payeeSettings    `yaml:"payees"`
	Memo      memoSettings     `yaml:"memo"`
	Planned   plannedSettings  `yaml:"planned"`
	Estimates estimateSettings `yaml:"estimates"`
	Cards     cardSettings     `yaml:"cards"`
	// Reservations tells what to do with what the bank has only reserved.
	Reservations reservationSettings `yaml:"reservations"`

	// Accounts holds settings of single accounts, by the name of the YNAB
	// account: any of the settings above but fetcher and aqbanking.
	Accounts map[string]any `yaml:"accounts,omitempty"`
}

type payeeSettings struct {
	// MinWordLength is the length of the first word of a name that must be
	// a word of another name for both to name the same payee.
	MinWordLength int `yaml:"min_word_length"`
	// LearnAliases lets a bank name stand for the YNAB payees earlier
	// imports of it got.
	LearnAliases bool `yaml:"learn_aliases"`
	// Aliases give, by YNAB payee, the bank names that stand for it, as
	// regular expressions matched without regard to case. A booking whose
	// bank name matches is imported to that payee.
	Aliases map[string][]string `yaml:"aliases"`
}

// memoSettings tell how the memo of a planned transaction picks out the
// booking it stands for, besides the payee.
type memoSettings struct {
	// Key starts a regular expression in the memo, up to a ";" or the end,
	// matched without regard to case against the bank name and memo of the
	// bookings, as in "match: Aral|Shell"; "" for none.
	Key string `yaml:"key"`
	// References lets a reference both hold match: a word of at least
	// ReferenceLength letters and digits with a digit in it, such as a
	// customer or contract number.
	References      bool `yaml:"references"`
	ReferenceLength int  `yaml:"reference_length"`
	// Tolerance is how far, in percent of its amount, a planned transaction
	// whose Key picks out a booking may be from it, where that is more than
	// planned.tolerance or planned.payment_tolerance allow.
	Tolerance int `yaml:"tolerance"`
}

type plannedSettings struct {
	// Adjust lets a planned transaction take the amount and date the bank
	// booked.
	Adjust bool `yaml:"adjust"`
	// Tolerance is how far, in percent of its amount, a planned transaction
	// may be from the booking of its payee.
	Tolerance int `yaml:"tolerance"`
	// PaymentTolerance is the same for a planned payment: a transfer.
	PaymentTolerance int `yaml:"payment_tolerance"`
}

type estimateSettings struct {
	// Enabled lets bookings use up estimates.
	Enabled bool `yaml:"enabled"`
	// Flag is the flag color that marks an estimate; "" for none.
	Flag string `yaml:"flag"`
	// MemoWords mark an estimate where its memo holds one of them,
	// without regard to case.
	MemoWords []string `yaml:"memo_words"`
	// Days is how long an estimate stands in an account without card
	// statements.
	Days int `yaml:"days"`
	// ByPayee and ByCategory tell which bookings use up an estimate: those
	// of its payee, then those of its category.
	ByPayee    bool `yaml:"by_payee"`
	ByCategory bool `yaml:"by_category"`
	// DeleteWhenOver deletes what is left of an estimate once its period
	// is over.
	DeleteWhenOver bool `yaml:"delete_when_over"`
	// SettleDays is how many days after the end of a period without a
	// statement of the bank its bookings are taken to be all fetched.
	SettleDays int `yaml:"settle_days"`
}

type cardSettings struct {
	// StatementDay is the day of the month statements close on, where the
	// bank does not say.
	StatementDay int `yaml:"statement_day"`
	// PaymentDays is how many days after a statement its payment may be
	// planned.
	PaymentDays int `yaml:"payment_days"`
	// SettlePayments sets the planned payments of the statements to what
	// the card owes.
	SettlePayments bool `yaml:"settle_payments"`
	// UnbilledToNext counts bookings the bank has not billed yet for the
	// next statement.
	UnbilledToNext bool `yaml:"unbilled_to_next"`
	// PaymentOffsetDays is how many days after a statement the bank takes
	// its payment: sync moves the planned payment of a statement there, or
	// to the next working day; 0 leaves its date as it is.
	PaymentOffsetDays int `yaml:"payment_offset_days"`
}

type reservationSettings struct {
	// Enabled enters what the bank has only reserved as uncleared
	// transactions; without it, reservations are left out.
	Enabled bool `yaml:"enabled"`
	// Memo starts the memo of those transactions: sync knows its own by
	// it. Transactions entered with another memo are not known any more.
	Memo string `yaml:"memo"`
}

func defaultSyncSettings() syncSettings {
	return syncSettings{
		Fetcher:       fetcherAqbanking,
		Aqbanking:     aqbankingSettings{Command: "aqbanking-cli", Accounts: map[string]string{}},
		MatchDays:     5,
		LookBackDays:  45,
		YNABMatchDays: 10,
		Payees:        payeeSettings{MinWordLength: 3, LearnAliases: true},
		Memo:          memoSettings{Key: "match:", References: true, ReferenceLength: 6, Tolerance: 50},
		Planned:       plannedSettings{Adjust: true, Tolerance: 30, PaymentTolerance: 50},
		Estimates: estimateSettings{Enabled: true, Flag: "orange",
			MemoWords: []string{"schätzung", "schaetzung", "platzhalter", "estimate"},
			Days:      5, ByPayee: true, ByCategory: true, DeleteWhenOver: true, SettleDays: 3},
		Cards:        cardSettings{StatementDay: 10, PaymentDays: 25, SettlePayments: true, UnbilledToNext: true},
		Reservations: reservationSettings{Enabled: true, Memo: "Vorgemerkt: "},
	}
}

// syncConfigPath is the configuration file: $YNAB_SYNC_CONFIG, or sync.yaml
// in the configuration directory of ynab-cli.
func syncConfigPath() (string, error) {
	if p := os.Getenv("YNAB_SYNC_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "sync.yaml"), nil
}

// loadSyncSettings reads the configuration file over the defaults. A file
// that is missing is no error, unless it was named.
func loadSyncSettings(path string, named bool) (syncSettings, error) {
	s := defaultSyncSettings()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && !named {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := yaml.UnmarshalWithOptions(data, &s, yaml.Strict()); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	if err := s.check(); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	for name := range s.Accounts {
		if _, err := s.forAccount(name); err != nil {
			return s, fmt.Errorf("%s: %w", path, err)
		}
	}
	return s, nil
}

// forAccount is the settings of the YNAB account of that name: those of its
// section under accounts over the others.
func (s syncSettings) forAccount(names ...string) (syncSettings, error) {
	var section any
	for key, v := range s.Accounts {
		for _, name := range names {
			if name != "" && strings.EqualFold(key, name) {
				section = v
			}
		}
	}
	if section == nil {
		return s, nil
	}
	// a deep copy, so the section changes nothing the others share
	base, err := yaml.Marshal(s)
	if err != nil {
		return s, err
	}
	var out syncSettings
	if err := yaml.Unmarshal(base, &out); err != nil {
		return s, err
	}
	data, err := yaml.Marshal(section)
	if err != nil {
		return s, err
	}
	if err := yaml.UnmarshalWithOptions(data, &out, yaml.Strict()); err != nil {
		return s, fmt.Errorf("accounts: %s: %w", names[0], err)
	}
	if out.Fetcher != s.Fetcher || len(out.Accounts) != len(s.Accounts) || !reflect.DeepEqual(out.Aqbanking, s.Aqbanking) {
		return s, fmt.Errorf("accounts: %s: fetcher, aqbanking and accounts are settings of all accounts", names[0])
	}
	if err := out.check(); err != nil {
		return s, fmt.Errorf("accounts: %s: %w", names[0], err)
	}
	return out, nil
}

func (s syncSettings) check() error {
	var errs []error
	if s.Fetcher == "" {
		errs = append(errs, errors.New("fetcher must not be empty"))
	}
	if s.Fetcher == fetcherAqbanking && s.Aqbanking.Command == "" {
		errs = append(errs, errors.New("aqbanking.command must not be empty"))
	}
	for name, v := range map[string]int{"match_days": s.MatchDays, "look_back_days": s.LookBackDays,
		"ynab_match_days": s.YNABMatchDays, "planned.tolerance": s.Planned.Tolerance,
		"planned.payment_tolerance": s.Planned.PaymentTolerance, "estimates.days": s.Estimates.Days,
		"estimates.settle_days": s.Estimates.SettleDays, "payees.min_word_length": s.Payees.MinWordLength,
		"memo.reference_length": s.Memo.ReferenceLength, "memo.tolerance": s.Memo.Tolerance,
		"cards.payment_offset_days": s.Cards.PaymentOffsetDays} {
		if v < 0 {
			errs = append(errs, fmt.Errorf("%s must not be negative", name))
		}
	}
	if s.Reservations.Enabled && strings.TrimSpace(s.Reservations.Memo) == "" {
		errs = append(errs, errors.New("reservations.memo must not be empty"))
	}
	if s.Cards.PaymentOffsetDays > s.Cards.PaymentDays {
		errs = append(errs, errors.New("cards.payment_offset_days must not be more than cards.payment_days"))
	}
	if s.Cards.PaymentDays < 1 {
		errs = append(errs, errors.New("cards.payment_days must be positive"))
	}
	if s.Cards.StatementDay < 1 || s.Cards.StatementDay > 31 {
		errs = append(errs, errors.New("cards.statement_day must be a day of the month"))
	}
	if _, err := s.Payees.aliasRules(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// aliasRule imports the bookings whose bank name matches to a payee.
type aliasRule struct {
	payee string
	re    *regexp.Regexp
}

// aliasRules are the aliases, in the order of the payees.
func (p payeeSettings) aliasRules() ([]aliasRule, error) {
	var out []aliasRule
	for payee, patterns := range p.Aliases {
		for _, pat := range patterns {
			re, err := regexp.Compile("(?i)" + pat)
			if err != nil {
				return nil, fmt.Errorf("payees.aliases: %s: %w", payee, err)
			}
			out = append(out, aliasRule{payee: payee, re: re})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].payee < out[j].payee })
	return out, nil
}

// matchRules are the settings the rules of reconcile.go follow.
type matchRules struct {
	Flag                string   `json:"flag"`
	MemoWords           []string `json:"memo_words"`
	MinWordLength       int      `json:"min_word_length"`
	LearnAliases        bool     `json:"learn_aliases"`
	MemoKey             string   `json:"memo_key"`
	MemoReferences      bool     `json:"memo_references"`
	MemoReferenceLength int      `json:"memo_reference_length"`
	MemoTolerance       int      `json:"memo_tolerance"`
	PlannedPct          int      `json:"planned_pct"`
	PaymentPct          int      `json:"payment_pct"`
	YNABMatchDays       int      `json:"ynab_match_days"`
	ByPayee             bool     `json:"by_payee"`
	ByCategory          bool     `json:"by_category"`
	DeleteWhenOver      bool     `json:"delete_when_over"`
}

func (s syncSettings) rules() matchRules {
	return matchRules{
		Flag:                s.Estimates.Flag,
		MemoWords:           s.Estimates.MemoWords,
		MinWordLength:       s.Payees.MinWordLength,
		LearnAliases:        s.Payees.LearnAliases,
		MemoKey:             s.Memo.Key,
		MemoReferences:      s.Memo.References,
		MemoReferenceLength: s.Memo.ReferenceLength,
		MemoTolerance:       s.Memo.Tolerance,
		PlannedPct:          s.Planned.Tolerance,
		PaymentPct:          s.Planned.PaymentTolerance,
		YNABMatchDays:       s.YNABMatchDays,
		ByPayee:             s.Estimates.ByPayee,
		ByCategory:          s.Estimates.ByCategory,
		DeleteWhenOver:      s.Estimates.DeleteWhenOver,
	}
}
