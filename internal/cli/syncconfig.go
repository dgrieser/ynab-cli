package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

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
	// Mode is how bookings go into YNAB: "plain" imports them with import
	// ids and leaves all the rest to YNAB, as an import of a file; "rules"
	// matches them to the transactions and schedules in YNAB by the
	// settings below and changes those, without YNAB matching anything.
	Mode string `yaml:"mode"`
	// Approved approves the bookings instead of leaving them for review.
	Approved bool `yaml:"approved"`
	// MatchDays is how many days apart a booking and a transaction in YNAB
	// may be dated to count as one: an import of the bank link or of
	// import-csv, or a planned transaction of another amount.
	MatchDays int `yaml:"match_days"`
	// LookBackDays is how far before the first booking the transactions of
	// the account are read: the planned ones and the estimates.
	LookBackDays int `yaml:"look_back_days"`

	Payees     payeeSettings    `yaml:"payees"`
	Categories categorySettings `yaml:"categories"`
	Memo       memoSettings     `yaml:"memo"`
	Planned    plannedSettings  `yaml:"planned"`
	Estimates  estimateSettings `yaml:"estimates"`
	Cards      cardSettings     `yaml:"cards"`
	// Reservations tells what to do with what the bank has only reserved.
	Reservations reservationSettings `yaml:"reservations"`
	// LegacyExactDays is planned.exact_days by its name of earlier
	// versions, ynab_match_days.
	LegacyExactDays *int `yaml:"ynab_match_days,omitempty"`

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
	// Services are the payment services whose bank name stands for any
	// shop, such as PayPal. Null means nobody was asked yet: sync then
	// points out PayPal bookings, and setup offers it.
	Services serviceList `yaml:"services"`
}

// serviceList tells a list never set, null, from an empty one.
type serviceList []paymentService

// MarshalYAML keeps the two apart.
func (l serviceList) MarshalYAML() (any, error) {
	if l == nil {
		return nil, nil
	}
	return []paymentService(l), nil
}

// paymentService tells the shop a booking of a payment service paid. Both
// are regular expressions matched without regard to case.
type paymentService struct {
	// BankName matches the bank name of the service.
	BankName string `yaml:"bank_name"`
	// Shop finds the shop in the memo of the booking: its first group.
	Shop string `yaml:"shop"`
}

// paypalService is PayPal as German banks book it, as in "1055314107136 .
// Nintendo, Ihr Einkauf bei Nintendo". 'ynab setup' offers it.
var paypalService = paymentService{BankName: `^paypal\b`, Shop: `Ihr\s+Einkauf\s+bei\s+(\S.*)`}

// categorySettings tell when a new transaction takes the category of the
// payee's latest one.
type categorySettings struct {
	// MaxFactor is how many times the largest amount of the payee in that
	// category the new one may be; 0 for any amount.
	MaxFactor int `yaml:"max_factor"`
	// RefundFactor is the same for an amount the other way round.
	RefundFactor int `yaml:"refund_factor"`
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
	// Purpose adds the purpose the bank gives to the memo of a planned
	// transaction once it is booked. Bookings nobody planned always have it.
	Purpose bool `yaml:"purpose"`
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
	// ExactDays is how far apart a booking and an open transaction of the
	// same amount may be dated to count as one, whatever their payees.
	ExactDays int `yaml:"exact_days"`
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

// The least a payment of a statement still open is planned at.
const (
	estimateNone    = "none"
	estimateAverage = "average"
	estimateMedian  = "median"
)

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
	// PaymentDay is the day of the month the bank takes the payment of a
	// statement, the first such day after it; 0 to go by PaymentOffsetDays.
	PaymentDay int `yaml:"payment_day"`
	// EstimateMinimum is the least the payment of a statement still open is
	// planned at: "average" or "median" of what the card was used for in the
	// last EstimateMonths statements; "" or "none" for what is booked so far.
	EstimateMinimum string `yaml:"estimate_minimum"`
	// EstimateMonths is how many statements EstimateMinimum looks back on.
	EstimateMonths int `yaml:"estimate_months"`
	// CreatePayments plans the payment of a statement where none is
	// planned: once from PaymentAccount, on the day of the payment, for
	// what the card owes; settling makes it grow with the bookings after.
	CreatePayments bool `yaml:"create_payments"`
	// PaymentAccount is the YNAB account that pays the card; "" for the
	// one that paid it last.
	PaymentAccount string `yaml:"payment_account"`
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
		Fetcher:      fetcherAqbanking,
		Mode:         modeRules,
		Aqbanking:    aqbankingSettings{Command: "aqbanking-cli", Accounts: map[string]string{}},
		MatchDays:    5,
		LookBackDays: 45,
		Payees:       payeeSettings{MinWordLength: 3, LearnAliases: true},
		Categories:   categorySettings{MaxFactor: 3, RefundFactor: 1},
		Memo:         memoSettings{Key: "match:", References: true, ReferenceLength: 6, Tolerance: 50, Purpose: true},
		Planned:      plannedSettings{Adjust: true, Tolerance: 30, PaymentTolerance: 50, ExactDays: 10},
		Estimates: estimateSettings{Enabled: true, Flag: "orange",
			MemoWords: []string{"schätzung", "schaetzung", "platzhalter", "estimate"},
			Days:      5, ByPayee: true, ByCategory: true, DeleteWhenOver: true, SettleDays: 3},
		Cards: cardSettings{StatementDay: 10, PaymentDays: 25, SettlePayments: true, UnbilledToNext: true,
			EstimateMonths: 6},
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
	s.migrate()
	if err := s.check(); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	if err := checkModeKeys(raw); err != nil {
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
	out.migrate()
	if out.Fetcher != s.Fetcher || len(out.Accounts) != len(s.Accounts) || !reflect.DeepEqual(out.Aqbanking, s.Aqbanking) {
		return s, fmt.Errorf("accounts: %s: fetcher, aqbanking and accounts are settings of all accounts", names[0])
	}
	if err := out.check(); err != nil {
		return s, fmt.Errorf("accounts: %s: %w", names[0], err)
	}
	return out, nil
}

// anyRules tells whether an account goes by mode rules: all do, or one has
// it in its section.
func (s syncSettings) anyRules() bool {
	if s.Mode == modeRules {
		return true
	}
	for _, sec := range s.Accounts {
		if m, ok := sec.(map[string]any); ok && m["mode"] == modeRules {
			return true
		}
	}
	return false
}

// migrate takes over settings by their names of earlier versions.
func (s *syncSettings) migrate() {
	if s.LegacyExactDays != nil {
		s.Planned.ExactDays, s.LegacyExactDays = *s.LegacyExactDays, nil
	}
}

const (
	modePlain = "plain"
	modeRules = "rules"
)

// rulesKeys are the settings only mode rules follows.
var rulesKeys = []string{"match_days", "look_back_days", "payees", "categories", "memo", "planned", "estimates", "cards", "reservations", "ynab_match_days"}

// checkModeKeys refuses settings of mode rules where the file sets mode
// plain: the two do not mix. raw is the file as read; settings of all
// accounts are refused only where no account goes by mode rules.
func checkModeKeys(raw map[string]any) error {
	mode := func(m map[string]any, def string) string {
		if v, ok := m["mode"].(string); ok {
			return v
		}
		return def
	}
	set := func(m map[string]any) []string {
		var out []string
		for _, k := range rulesKeys {
			if _, ok := m[k]; ok {
				out = append(out, k)
			}
		}
		return out
	}
	top := mode(raw, modeRules)
	anyRules := top == modeRules
	var errs []error
	accounts, _ := raw["accounts"].(map[string]any)
	names := make([]string, 0, len(accounts))
	for name := range accounts {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		sec, _ := accounts[name].(map[string]any)
		m := mode(sec, top)
		if m == modeRules {
			anyRules = true
		} else if keys := set(sec); len(keys) > 0 {
			errs = append(errs, fmt.Errorf("accounts: %s: mode %s takes none of %s", name, modePlain, strings.Join(keys, ", ")))
		}
	}
	if keys := set(raw); !anyRules && len(keys) > 0 {
		errs = append(errs, fmt.Errorf("mode %s takes none of %s", modePlain, strings.Join(keys, ", ")))
	}
	return errors.Join(errs...)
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
		"planned.exact_days": s.Planned.ExactDays, "planned.tolerance": s.Planned.Tolerance,
		"planned.payment_tolerance": s.Planned.PaymentTolerance, "estimates.days": s.Estimates.Days,
		"estimates.settle_days": s.Estimates.SettleDays, "payees.min_word_length": s.Payees.MinWordLength,
		"memo.reference_length": s.Memo.ReferenceLength, "memo.tolerance": s.Memo.Tolerance,
		"categories.max_factor": s.Categories.MaxFactor, "categories.refund_factor": s.Categories.RefundFactor,
		"cards.payment_offset_days": s.Cards.PaymentOffsetDays} {
		if v < 0 {
			errs = append(errs, fmt.Errorf("%s must not be negative", name))
		}
	}
	if s.Mode != modePlain && s.Mode != modeRules {
		errs = append(errs, fmt.Errorf("mode must be %q or %q", modePlain, modeRules))
	}
	if s.Reservations.Enabled && strings.TrimSpace(s.Reservations.Memo) == "" {
		errs = append(errs, errors.New("reservations.memo must not be empty"))
	}
	if s.Cards.PaymentDay < 0 || s.Cards.PaymentDay > 31 {
		errs = append(errs, errors.New("cards.payment_day must be a day of the month, or 0"))
	}
	if s.Cards.PaymentDay != 0 && s.Cards.PaymentOffsetDays != 0 {
		errs = append(errs, errors.New("cards.payment_day and cards.payment_offset_days must not both be set"))
	}
	switch s.Cards.EstimateMinimum {
	case "", estimateNone, estimateAverage, estimateMedian:
	default:
		errs = append(errs, fmt.Errorf("cards.estimate_minimum must be %q, %q or %q", estimateNone, estimateAverage, estimateMedian))
	}
	if s.Cards.EstimateMonths < 1 {
		errs = append(errs, errors.New("cards.estimate_months must be positive"))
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
	if _, err := s.Payees.serviceRules(); err != nil {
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

// serviceRule is a payment service with its expressions compiled.
type serviceRule struct {
	bankName, shop *regexp.Regexp
}

// serviceRules are the payment services, in their order.
func (p payeeSettings) serviceRules() ([]serviceRule, error) {
	var out []serviceRule
	for i, sv := range p.Services {
		r, err := sv.rule()
		if err != nil {
			return nil, fmt.Errorf("payees.services: %d: %w", i+1, err)
		}
		out = append(out, r)
	}
	return out, nil
}

func (sv paymentService) rule() (serviceRule, error) {
	if sv.BankName == "" || sv.Shop == "" {
		return serviceRule{}, errors.New("bank_name and shop must not be empty")
	}
	name, err := regexp.Compile("(?i)" + sv.BankName)
	if err != nil {
		return serviceRule{}, fmt.Errorf("bank_name: %w", err)
	}
	shop, err := regexp.Compile("(?i)" + sv.Shop)
	if err != nil {
		return serviceRule{}, fmt.Errorf("shop: %w", err)
	}
	if shop.NumSubexp() < 1 {
		return serviceRule{}, errors.New(`shop needs a group for the name of the shop, as in "purchase at (.+)"`)
	}
	return serviceRule{bankName: name, shop: shop}, nil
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
	ExactDays           int      `json:"exact_days"`
	// Of use only while bookings are matched: a pending file, which
	// keeps the rules for the estimates, leaves them out.
	Services     []serviceRule `json:"-"`
	MaxFactor    int           `json:"-"`
	RefundFactor int           `json:"-"`
	// ReservedMemo starts the memo of the reservations sync entered; ""
	// where reservations are left out.
	ReservedMemo   string `json:"reserved_memo"`
	ByPayee        bool   `json:"by_payee"`
	ByCategory     bool   `json:"by_category"`
	DeleteWhenOver bool   `json:"delete_when_over"`
}

func (s syncSettings) rules() matchRules {
	services, _ := s.Payees.serviceRules() // checked when they were read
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
		ExactDays:           s.Planned.ExactDays,
		Services:            services,
		MaxFactor:           s.Categories.MaxFactor,
		RefundFactor:        s.Categories.RefundFactor,
		ReservedMemo:        reservedMemoOf(s),
		ByPayee:             s.Estimates.ByPayee,
		ByCategory:          s.Estimates.ByCategory,
		DeleteWhenOver:      s.Estimates.DeleteWhenOver,
	}
}

// reservedMemoOf is reservations.memo where reservations are entered, else "".
func reservedMemoOf(s syncSettings) string {
	if !s.Reservations.Enabled {
		return ""
	}
	return s.Reservations.Memo
}

// showSettings is the YAML of the settings, every key, as a file to start
// from. With mode plain, the settings of mode rules are left out: such a file
// takes none of them, but in the section of an account by mode rules.
func showSettings(s syncSettings) ([]byte, error) {
	data, err := yaml.Marshal(s)
	if err != nil || s.Mode != modePlain {
		return data, err
	}
	// An account by mode rules takes them from here.
	for _, sec := range s.Accounts {
		if m, ok := sec.(map[string]any); ok && m["mode"] == modeRules {
			return data, nil
		}
	}
	var ms yaml.MapSlice
	if err := yaml.UnmarshalWithOptions(data, &ms, yaml.UseOrderedMap()); err != nil {
		return nil, err
	}
	var out yaml.MapSlice
	for _, item := range ms {
		if !slices.Contains(rulesKeys, fmt.Sprint(item.Key)) {
			out = append(out, item)
		}
	}
	return yaml.Marshal(out)
}

// paymentGap is the most days a payment on day of the month lies after a
// statement on statementDay, over the months of a common and a leap year,
// short months taking their last day for a later one.
func paymentGap(statementDay, day int) int {
	most := 0
	for m := 0; m < 24; m++ {
		end := monthDay(2027, time.January+time.Month(m), statementDay)
		d, _ := dueDate(end.Format(time.DateOnly), 0, day)
		most = max(most, int(d.Sub(end).Hours()/24+0.5))
	}
	return most
}
