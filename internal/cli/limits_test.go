package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// TestAccountsLimit: a limit is stored in config.yaml beside the plan, shown
// with what is left, and removed again.
func TestAccountsLimit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("YNAB_SYNC_CONFIG", filepath.Join(dir, "none.yaml"))
	path := filepath.Join(dir, appName, "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	const plan = "plan: eeeeeeee-0000-0000-0000-000000000001\nplan_name: Household\n"
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	do := func(args ...string) string {
		t.Helper()
		out, err := run(t, &fakeAPI{t: t}, args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	limits := func() map[string]string {
		t.Helper()
		c, err := loadAppConfig()
		if err != nil {
			t.Fatal(err)
		}
		if c.PlanName != "Household" {
			t.Errorf("the plan is lost: %+v", c)
		}
		return c.Limits
	}
	write(plan)
	if out := do("accounts", "list"); strings.Contains(out, "LIMIT") {
		t.Errorf("a limit without one set:\n%s", out)
	}
	if out := do("accounts", "limit", "-o", "json"); !strings.Contains(out, `"limits": []`) {
		t.Errorf("none set: %s", out)
	}
	do("accounts", "limit", "Savings", "20", "--dry-run")
	if l := limits(); len(l) != 0 {
		t.Errorf("stored by a dry run: %v", l)
	}
	do("accounts", "limit", "Savings", "--", "-20,50") // the balance is -5
	if l := limits(); len(l) != 1 || l[savingsID] != "20.50" {
		t.Errorf("limits = %v", l)
	}
	for _, args := range [][]string{{"accounts", "list"}, {"accounts", "limit"}, {"accounts", "limit", "Savings"}} {
		if out := do(args...); !strings.Contains(out, "LIMIT") || !strings.Contains(out, "20.50") || !strings.Contains(out, "15.50") {
			t.Errorf("%v:\n%s", args, out)
		}
	}
	// The name stands beside it, and comments stay when the file is saved.
	write(plan + "# mine\nlimits:\n  " + savingsID + ": 20.50 # Savings\n")
	do("accounts", "limit", "Checking", "7")
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "# mine") ||
		!regexp.MustCompile(savingsID+`: .*# Savings\n`).Match(data) || !regexp.MustCompile(checkingID+`: .*# Checking\n`).Match(data) {
		t.Errorf("config.yaml:\n%s", data)
	}
	// Written by hand: numbers, in any case, or by id.
	write(plan + "limits:\n  savings: 3\n  " + checkingID + ": 1000.5\n")
	if out := do("accounts", "limit", "-o", "json"); !strings.Contains(out, `"left": -2000`) || !strings.Contains(out, `"left": 1100500`) {
		t.Errorf("by hand: %s", out)
	}
	do("accounts", "limit", "Savings", "4")
	if l := limits(); len(l) != 3 || l["savings"] != "3" || l[savingsID] != "4.00" {
		t.Errorf("limits = %v", l)
	}
	do("accounts", "limit", "Checking", "--clear")
	do("accounts", "limit", "Savings", "--clear")
	if l := limits(); len(l) != 0 {
		t.Errorf("not removed: %v", l)
	}
	for _, bad := range []string{"-5", "much"} {
		write(plan + "limits:\n  Savings: " + bad + "\n")
		if _, err := run(t, &fakeAPI{t: t}, "accounts", "limit"); err == nil || !strings.Contains(err.Error(), "Savings") {
			t.Errorf("%s: err = %v", bad, err)
		}
		if out := do("accounts", "list"); !strings.Contains(out, "Checking") || strings.Contains(out, "LIMIT") {
			t.Errorf("%s: accounts list:\n%s", bad, out)
		}
	}
}

// TestSetupLimits: 'setup edit limits' asks for the limits, in either mode,
// keeps those set on Enter, and stores nothing when cancelled or on a dry run.
func TestSetupLimits(t *testing.T) {
	const sync = "mode: plain\n"
	stored := func() map[string]string {
		t.Helper()
		c, err := loadAppConfig()
		if err != nil {
			t.Fatal(err)
		}
		return c.Limits
	}
	// editSetup starts with an empty configuration directory each time.
	got, out, err := editSetup(t, sync, "much\n3500\n", "limits")
	if l := stored(); err != nil || got != sync || len(l) != 1 || l[checkingID] != "3500.00" {
		t.Errorf("by name: %v, %v\n%s", err, l, out)
	}
	_, out, err = editSetup(t, sync, "2\n3500\n\n") // the menu: limits, then done
	if l := stored(); err != nil || l[checkingID] != "3500.00" {
		t.Errorf("by the menu: %v, %v\n%s", err, l, out)
	}
	_, out, err = editSetup(t, sync, "3500\n", "limits", "--dry-run")
	if l := stored(); err != nil || len(l) != 0 || !strings.Contains(out, "3500.00") {
		t.Errorf("dry run: %v, %v\n%s", err, l, out)
	}
	_, out, err = editSetup(t, sync, "2\n3500\n") // ends before done
	if l := stored(); err != nil || len(l) != 0 {
		t.Errorf("cancelled: %v, %v\n%s", err, l, out)
	}
	_, out, err = editSetup(t, sync, "\n", "limits")
	if l := stored(); err != nil || len(l) != 0 || !strings.Contains(out, "Nothing changed.") {
		t.Errorf("Enter: %v, %v\n%s", err, l, out)
	}
}

// TestPutLimit: accounts of one name keep a limit each, by id.
func TestPutLimit(t *testing.T) {
	accounts := []ynab.Account{{ID: "1", Name: "Card"}, {ID: "2", Name: "Card"}, {ID: "3", Name: "Giro"}}
	cfg := appConfig{Limits: map[string]string{"card": "7", "3": "8"}}
	for i, v := range []int64{1000, 2000, 3000} {
		cfg.putLimit(accounts, accounts[i], &v)
	}
	amounts, err := cfg.limitAmounts()
	if err != nil {
		t.Fatal(err)
	}
	if found, _ := limitsOf(accounts, amounts); len(found) != 3 || found[0].Limit != 1000 || found[1].Limit != 2000 || found[2].Limit != 3000 {
		t.Errorf("%v: %+v", cfg.Limits, found)
	}
	cfg.putLimit(accounts, accounts[2], nil)
	if keys := limitKeys(cfg.Limits, accounts[2]); len(keys) != 0 {
		t.Errorf("not removed: %v", keys)
	}
	// An id in capitals is replaced, not kept beside the new one.
	upper := appConfig{Limits: map[string]string{"AB": "7"}}
	five := int64(5000)
	upper.putLimit(accounts, ynab.Account{ID: "ab", Name: "Other"}, &five)
	if len(upper.Limits) != 1 || upper.Limits["ab"] != "5.00" {
		t.Errorf("id in capitals: %v", upper.Limits)
	}
	// A limit both share stays that of the other, unless it has its own.
	for _, c := range []struct {
		limits map[string]string
		want   string
	}{
		{map[string]string{"Card": "7"}, "7"},
		{map[string]string{"Card": "7", "2": "9"}, "9"},
	} {
		cfg := appConfig{Limits: c.limits}
		cfg.putLimit(accounts, accounts[0], nil)
		if len(cfg.Limits) != 1 || cfg.Limits["2"] != c.want {
			t.Errorf("%v: after removing one: %v", c.limits, cfg.Limits)
		}
	}
}

func TestLimitsOf(t *testing.T) {
	accounts := []ynab.Account{{ID: "1", Name: "Giro", Balance: -300}, {ID: "2", Name: "Old", Closed: true}}
	found, unknown := limitsOf(accounts, map[string]int64{"giro": 100, "1": 200, "Old": 5, "Gone": 5})
	if len(found) != 1 || found[0].Limit != 200 || found[0].Left != -100 || strings.Join(unknown, ",") != "Gone,Old" {
		t.Errorf("found %+v, unknown %v", found, unknown)
	}
}
