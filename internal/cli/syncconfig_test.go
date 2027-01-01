package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

func writeConfig(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sync.yaml")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSyncSettings(t *testing.T) {
	path := writeConfig(t, `
match_days: 7
estimates:
  flag: purple
  memo_words: [Reserve]
cards:
  payment_days: 20
accounts:
  mastercard:
    cards:
      statement_day: 11
    estimates:
      by_category: false
`)
	s, err := loadSyncSettings(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if s.MatchDays != 7 || s.Estimates.Flag != "purple" || s.Cards.StatementDay != 10 || !s.Estimates.ByPayee {
		t.Errorf("settings = %+v", s)
	}
	card, err := s.forAccount("Mastercard")
	if err != nil {
		t.Fatal(err)
	}
	if card.Cards.StatementDay != 11 || card.Cards.PaymentDays != 20 || card.Estimates.ByCategory ||
		card.Estimates.Flag != "purple" || card.MatchDays != 7 {
		t.Errorf("account settings = %+v", card)
	}
	if s.Cards.StatementDay != 10 || !s.Estimates.ByCategory {
		t.Errorf("account section changed the others: %+v", s)
	}
	m := card.rules()
	if !m.isEstimate(planned("e", "2026-12-01", "Lidl", -1, "", "reserve for Lidl")) ||
		m.isEstimate(planned("e", "2026-12-01", "Lidl", -1, "", "Schätzung")) {
		t.Errorf("memo words not followed")
	}

	if _, err := loadSyncSettings(filepath.Join(t.TempDir(), "none.yaml"), false); err != nil {
		t.Errorf("missing file: %v", err)
	}
	if _, err := loadSyncSettings(filepath.Join(t.TempDir(), "none.yaml"), true); err == nil {
		t.Errorf("missing named file: no error")
	}
	for _, bad := range []string{"match_dayz: 3", "cards:\n  statement_day: 32", "accounts:\n  X:\n    fetcher: foo",
		"payees:\n  aliases:\n    Kindergeld: ['(']", "accounts:\n  X:\n    planned:\n      tolerence: 3",
		"reservations:\n  memo: ' '", "cards:\n  payment_offset_days: -1", "cards:\n  payment_offset_days: 30"} {
		if _, err := loadSyncSettings(writeConfig(t, bad), true); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	// ynab_match_days of earlier versions is planned.exact_days.
	if s, err := loadSyncSettings(writeConfig(t, "ynab_match_days: 7\n"), true); err != nil || s.Planned.ExactDays != 7 {
		t.Errorf("ynab_match_days: %v, %d", err, s.Planned.ExactDays)
	}
	// The settings shown for mode plain load again.
	plain, err := loadSyncSettings(writeConfig(t, "mode: plain\n"), true)
	if err != nil {
		t.Fatal(err)
	}
	shown, err := showSettings(plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loadSyncSettings(writeConfig(t, string(shown)), true); err != nil || strings.Contains(string(shown), "match_days") {
		t.Errorf("shown settings of mode plain: %v\n%s", err, shown)
	}
	mixed, err := loadSyncSettings(writeConfig(t, "mode: plain\nplanned:\n  tolerance: 5\naccounts:\n  Card:\n    mode: rules\n"), true)
	if err != nil {
		t.Fatal(err)
	}
	if shown, err := showSettings(mixed); err != nil || !strings.Contains(string(shown), "tolerance: 5") {
		t.Errorf("shown settings of an account by rules lost: %v\n%s", err, shown)
	}
	if _, err := loadSyncSettings(writeConfig(t, "mode: plain\nynab_match_days: 7\n"), true); err == nil {
		t.Errorf("ynab_match_days with mode plain: no error")
	}
}

func TestSyncShowConfig(t *testing.T) {
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "estimates:\n  flag: purple\n"))
	out, err := run(t, &fakeAPI{t: t}, "tx", "sync", "--show-config", "--payment-days", "9")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"flag: purple", "payment_days: 9", "statement_day: 10", "memo_words:"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
}

// TestSyncAliases: a configured alias imports a booking to its payee.
func TestSyncAliases(t *testing.T) {
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "payees:\n  aliases:\n    Kindergeld: ['^bundesagentur.*familienkasse']\n"))
	input := filepath.Join(t.TempDir(), "bookings.json")
	if err := os.WriteFile(input, []byte(`{"since":"2026-12-01","until":"2026-12-06","accounts":[
		{"id":"DE00","kind":"giro","name":"Giro","ynab_account":"checking","bookings":[
			{"date":"2026-12-02","amount":259000,"payee":"Bundesagentur fuer Arbeit - Familienkasse","memo":"KG"}]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, &fakeAPI{t: t}, "--dry-run", "tx", "sync", "--input", input)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out, `"payee_name": "Kindergeld"`) {
		t.Errorf("alias not used:\n%s", out)
	}
}

// TestAccountSection: the section of a card holds the statement settings
// that differ from those of all accounts, and keeps the others it had.
func TestAccountSection(t *testing.T) {
	top := defaultSyncSettings()
	eff := top
	eff.Cards.StatementDay, eff.Cards.PaymentOffsetDays = 20, 6
	sec, err := accountSection(top, eff, map[string]any{"cards": map[string]any{"payment_days": 7}, "match_days": 3})
	if err != nil {
		t.Fatal(err)
	}
	cards, _ := sec["cards"].(map[string]any)
	if fmt.Sprint(cards["statement_day"]) != "20" || fmt.Sprint(cards["payment_offset_days"]) != "6" ||
		cards["payment_days"] != nil || fmt.Sprint(sec["match_days"]) != "3" {
		t.Errorf("section = %v", sec)
	}
	if sec, _ := accountSection(top, top, nil); len(sec) != 0 {
		t.Errorf("section of no changes = %v", sec)
	}
}

// TestSyncServices: payment services and the limits of categories are
// settings of all accounts or of one, and checked.
func TestSyncServices(t *testing.T) {
	path := writeConfig(t, `payees:
  services:
    - bank_name: '^paypal'
      shop: 'bei (.+)'
accounts:
  Card:
    categories:
      max_factor: 0
    payees:
      services:
        - bank_name: '^klarna'
          shop: 'at (.+)'
  Cash:
    payees:
      services: []
`)
	s, err := loadSyncSettings(path, true)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]struct{ paypal, klarna string }{"Giro": {"Nintendo", ""}, "Card": {"", "Lidl"}, "Cash": {"", ""}} {
		eff, err := s.forAccount(name)
		if err != nil {
			t.Fatal(err)
		}
		m := eff.rules()
		if p, k := m.shopOf("PayPal (Europe)", "bei Nintendo"), m.shopOf("Klarna Bank", "Purchase at Lidl"); p != want.paypal || k != want.klarna {
			t.Errorf("%s: shops %q, %q, want %+v", name, p, k, want)
		}
		if max := map[bool]int{true: 0, false: 3}[name == "Card"]; m.MaxFactor != max || m.RefundFactor != 1 {
			t.Errorf("%s: factors %d, %d", name, m.MaxFactor, m.RefundFactor)
		}
	}
	if len(defaultSyncSettings().Payees.Services) != 0 {
		t.Error("services by default")
	}
	for _, bad := range []string{
		"payees:\n  services:\n    - bank_name: '^paypal'\n      shop: 'bei .+'\n",
		"payees:\n  services:\n    - bank_name: '('\n      shop: '(.+)'\n",
		"payees:\n  services:\n    - shop: '(.+)'\n",
		"categories:\n  max_factor: -1\n",
	} {
		if _, err := loadSyncSettings(writeConfig(t, bad), true); err == nil {
			t.Errorf("accepted:\n%s", bad)
		}
	}
}

// TestServicesNull: never set and none are told apart, through a file and
// through the settings of an account.
func TestServicesNull(t *testing.T) {
	for config, unset := range map[string]bool{
		"accounts:\n  Card:\n    match_days: 3\n":                            true,
		"payees:\n  services: []\naccounts:\n  Card:\n    match_days: 3\n":   false,
		"accounts:\n  Card:\n    payees:\n      services: []\n":              false,
		"payees:\n  services: null\naccounts:\n  Card:\n    match_days: 3\n": true,
	} {
		s, err := loadSyncSettings(writeConfig(t, config), true)
		if err != nil {
			t.Fatal(err)
		}
		eff, err := s.forAccount("Card")
		if err != nil {
			t.Fatal(err)
		}
		if (eff.Payees.Services == nil) != unset {
			t.Errorf("%s: %#v", config, eff.Payees.Services)
		}
	}
}
