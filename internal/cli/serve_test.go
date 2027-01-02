package cli

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dgrieser/ynab-cli/internal/web"
	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// webAPI answers what the snapshot asks for; the card is the savings account.
func webAPI(t *testing.T) *fakeAPI {
	month := time.Now().Format("2006-01")
	return &fakeAPI{t: t, extra: func(_, path string) (string, bool) {
		switch {
		case strings.HasSuffix(path, "/accounts"):
			return `{"accounts":[{"id":"` + checkingID + `","name":"Checking","balance":100000},{"id":"` + savingsID + `","name":"Visa","balance":-20000}]}`, true
		case strings.HasSuffix(path, "/settings"):
			return `{"settings":{"currency_format":{"iso_code":"EUR","currency_symbol":"€","decimal_digits":2}}}`, true
		case strings.Contains(path, "/months/"):
			return `{"month":{"month":"` + month + `-01","categories":[{"id":"` + groceriesID + `","name":"Groceries / Drinks","balance":30000},{"id":"` + rentID + `","name":"Rent","balance":0}]}}`, true
		case strings.HasSuffix(path, "/scheduled_transactions"):
			return `{"scheduled_transactions":[{"id":"s1","date_first":"` + month + `-28","date_next":"` + month + `-28","frequency":"monthly","amount":-20000,"account_id":"` + checkingID +
				`","transfer_account_id":"` + savingsID + `","payee_name":"Transfer : Visa"},{"id":"s2","date_first":"` + month + `-28","date_next":"` + month + `-28","frequency":"never","amount":-700,"account_id":"other","category_id":"` + groceriesID + `"}]}`, true
		case strings.HasSuffix(path, "/transactions"):
			return `{"transactions":[{"id":"t1","date":"` + month + `-01","amount":-5000,"account_id":"` + savingsID + `","payee_name":"Shop","category_name":"Split","subtransactions":[` +
				`{"id":"p1","amount":-3000,"category_id":"` + groceriesID + `"},{"id":"p2","amount":-2000,"category_id":"` + rentID + `"}]},` +
				`{"id":"t2","date":"` + month + `-01","amount":-1,"account_id":"other"}]}`, true
		}
		return "", false
	}}
}

// syncNothing runs a sync without bookings, with config.yaml as given, and
// returns the path of the snapshot.
func syncNothing(t *testing.T, api *fakeAPI, config string, args ...string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("YNAB_SYNC_CONFIG", filepath.Join(dir, "sync.yaml"))
	for name, data := range map[string]string{"sync.yaml": "mode: plain\n", "input.json": `{"accounts":[]}`, "ynab-cli/config.yaml": config} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := run(t, api, append([]string{"transactions", "sync", "--input", filepath.Join(dir, "input.json")}, args...)...); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, appName, "web.json")
}

func TestSyncWritesWebSnapshot(t *testing.T) {
	path := syncNothing(t, webAPI(t), "limits:\n  Checking: \"500\"\nweb:\n  account: checking\n  card: Visa\n  spending: [Groceries]\n")
	s, err := web.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Bank.Limit == nil || *s.Bank.Limit != 500000 || s.Card.Limit != nil || len(s.Months) != 1 || s.Months[0].Available["Groceries"] != 30000 {
		t.Errorf("%+v", s)
	}
	if len(s.Entered) != 1 || s.Entered[0].Spending["Groceries"] != -3000 || !s.Entered[0].Card {
		t.Errorf("entered %+v", s.Entered)
	}
	if len(s.Elsewhere) != 1 || s.Elsewhere[0].Spending["Groceries"] != -700 {
		t.Errorf("elsewhere %+v", s.Elsewhere)
	}
	// The payment counts on both sides.
	if len(s.Planned) != 2 || s.Planned[0].Transfer != "Visa" || s.Planned[0].ToCard != -20000 || s.Planned[1].Transfer != "Checking" || s.Planned[1].Amount != 20000 {
		t.Errorf("planned %+v", s.Planned)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", fi, err)
	}
}

// Without web settings, on a dry run and with wrong settings there is no
// snapshot, and the sync succeeds all the same.
func TestSyncWithoutWebSnapshot(t *testing.T) {
	for _, config := range []string{"", "web:\n  account: Checking\n  card: Nope\n", "web:\n  account: Checking\n  card: Visa\n  spending: [X]\n",
		"web:\n  account: Checking\n  card: Visa\n  until_statement: {2027-01: \"5\"}\n"} {
		if _, err := os.Stat(syncNothing(t, webAPI(t), config)); err == nil {
			t.Errorf("%q wrote a snapshot", config)
		}
	}
}

func TestOnePerPair(t *testing.T) {
	tx := func(id, date string, imported bool, matched string) ynab.TransactionDetail {
		d := ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{ID: id, Date: date}}
		if imported {
			d.ImportID = new("YNAB:" + id)
		}
		if matched != "" {
			d.MatchedTransactionID = &matched
		}
		return d
	}
	got := onePerPair([]ynab.TransactionDetail{
		tx("booking", "2027-01-05", true, "plan"), tx("plan", "2027-01-03", false, "booking"),
		tx("alone", "2027-01-06", true, "older"), tx("cash", "2027-01-07", false, ""),
	})
	var ids []string
	for _, d := range got {
		ids = append(ids, d.ID+" "+d.Date)
	}
	if s := strings.Join(ids, ", "); s != "plan 2027-01-05, alone 2027-01-06, cash 2027-01-07" {
		t.Error(s)
	}
}

func TestSyncDryRunKeepsWebSnapshot(t *testing.T) {
	if _, err := os.Stat(syncNothing(t, webAPI(t), "web:\n  account: Checking\n  card: Visa\n", "--dry-run")); err == nil {
		t.Error("a dry run wrote a snapshot")
	}
}

func TestServe(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, web.Handler(filepath.Join(t.TempDir(), "web.json"), "")) }()
	res, err := http.Get("http://" + l.Addr().String() + "/style.css")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("status %d", res.StatusCode)
	}
	stop()
	if err := <-done; err != nil {
		t.Errorf("stopped with %v", err)
	}
	if _, err := run(t, &fakeAPI{t: t}, "serve", "--base-path", "ynab"); err == nil {
		t.Error("took a base path without a slash")
	}
}
