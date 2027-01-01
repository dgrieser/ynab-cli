package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

func editSetup(t *testing.T, config, answers string, args ...string) (string, string, error) {
	t.Helper()
	path := writeConfig(t, config)
	t.Setenv("YNAB_SYNC_CONFIG", path)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(envBaseURL, newFakeServer(t, &fakeAPI{t: t})+"/v1")
	t.Setenv(envToken, "test-token")
	root := Root()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetIn(strings.NewReader(answers))
	root.SetArgs(append([]string{"setup", "edit"}, args...))
	err := root.Execute()
	data, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	return string(data), out.String(), err
}

// TestSetupEdit: one group is changed without the other settings, stored once
// done, and not at all where nothing changed, on a dry run or when cancelled.
func TestSetupEdit(t *testing.T) {
	const config = "aqbanking:\n  accounts:\n    DE00: Checking\nmatch_days: 7\naccounts:\n  Checking:\n    memo:\n      tolerance: 1000\n"
	// shops: PayPal, no other service, factor 4, refunds as they are; then done
	got, out, err := editSetup(t, config, "3\ny\n-\n4\n\n\n")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"match_days: 7", "tolerance: 1000", "max_factor: 4", "^paypal", "DE00: Checking"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in:\n%s\n%s", want, got, out)
		}
	}
	if old, err := os.ReadFile(os.Getenv("YNAB_SYNC_CONFIG") + ".bak"); err != nil || string(old) != config {
		t.Errorf("backup: %q, %v", old, err)
	}
	// the group named; Enter keeps what is set
	got, out, err = editSetup(t, config, "\n\n\n\n\n\n\n", "bills")
	if err != nil || got != config || !strings.Contains(out, "Nothing changed.") {
		t.Errorf("unchanged: %v\n%s\n%s", err, got, out)
	}
	got, out, err = editSetup(t, config, "9\n\n\n\n\n\n\n", "bills", "--dry-run")
	if err != nil || got != config || !strings.Contains(out, "match_days: 9") {
		t.Errorf("dry run: %v\n%s\n%s", err, got, out)
	}
	got, out, err = editSetup(t, config, "9\n", "bills")
	if err != nil || got != config || !strings.Contains(out, "Cancelled.") {
		t.Errorf("cancelled: %v\n%s\n%s", err, got, out)
	}
	// A no to PayPal is kept, and offered as the answer the next time.
	got, out, err = editSetup(t, config, "n\n\n\n\n", "shops")
	if err != nil || !strings.Contains(got, "services: []") {
		t.Fatalf("no PayPal: %v\n%s\n%s", err, got, out)
	}
	again, out, err := editSetup(t, got, "\n\n\n\n", "shops")
	if err != nil || again != got || !strings.Contains(out, "Nothing changed.") {
		t.Errorf("Enter after a no: %v\n%s\n%s", err, again, out)
	}
	// An external fetcher knows its accounts itself.
	a := &app{}
	a.cache.accounts = []ynab.Account{{ID: "1", Name: "Card", Type: "creditCard"}, {ID: "2", Name: "Loan", Type: "otherDebt"}}
	cfg := defaultSyncSettings()
	cfg.Fetcher = "ynab-fints"
	if accs, err := (&setup{a: a}).syncedAccounts(cfg); err != nil || len(accs) != 1 || !accs[0].card {
		t.Errorf("external fetcher: %+v, %v", accs, err)
	}
	// One account by mode rules under mode plain has settings to edit.
	const mixed = "mode: plain\naccounts:\n  Checking:\n    mode: rules\n"
	got, out, err = editSetup(t, mixed, "9\n\n\n\n\n\n\n", "bills")
	if err != nil || !strings.Contains(got, "match_days: 9") || !strings.Contains(got, "mode: plain") || !strings.Contains(got, "mode: rules") {
		t.Errorf("mixed modes: %v\n%s\n%s", err, got, out)
	}
	// The settings of a card kept by its id are shown and changed there.
	a = &app{}
	a.cache.accounts = []ynab.Account{{ID: "card-id", Name: "Card", Type: "creditCard"}}
	cfg = defaultSyncSettings()
	cfg.Aqbanking.Accounts = map[string]string{"5232": "card-id"}
	cfg.Accounts = map[string]any{"card-id": map[string]any{"cards": map[string]any{"statement_day": 20}}}
	var text bytes.Buffer
	s := &setup{a: a, w: &text, q: newLineAsker(strings.NewReader("\n\n\n5\n\n\n\n\n\n"), &text), history: map[string]accountHistory{}}
	if s.synced, err = s.syncedAccounts(cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.askCards(&cfg); err != nil {
		t.Fatalf("%v\n%s", err, text.String())
	}
	eff, err := cfg.forAccount("card-id")
	if err != nil || len(cfg.Accounts) != 1 || eff.Cards.StatementDay != 20 || eff.Cards.PaymentOffsetDays != 4 {
		t.Errorf("by id: %v, %+v\n%s", err, cfg.Accounts, text.String())
	}
	if _, _, err := editSetup(t, config, "", "nonsense"); err == nil {
		t.Error("an unknown group is accepted")
	}
	if _, _, err := editSetup(t, "mode: plain\n", "", "bills"); err == nil || !strings.Contains(err.Error(), "matching") {
		t.Errorf("mode plain: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(os.Getenv("YNAB_SYNC_CONFIG")), "sync.yaml.bak")); err == nil {
		t.Error("a backup without a change")
	}
}
