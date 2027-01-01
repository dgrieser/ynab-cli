package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

func planned(id, date, payee string, amount int64, flag, memo string) ynab.TransactionDetail {
	t := ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{
		ID: id, Date: date, Amount: amount, Cleared: "uncleared"}, PayeeName: new(payee)}
	if flag != "" {
		t.FlagColor = new(flag)
	}
	if memo != "" {
		t.Memo = new(memo)
	}
	return t
}

func booking(date string, amount int64) ynab.SaveTransaction {
	return ynab.SaveTransaction{Date: new(date), Amount: new(amount)}
}

func TestSameName(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"Stadtwerke", "Stadtwerke Luebbecke GmbH", true},
		{"Lidl sagt Danke", "Lidl", true},
		{"Tankstelle", "Shell Tankstelle", true},
		{"Tankstelle", "Shell", false},
		{"AB", "AB Shop", false}, // too short to tell
		{"", "x", false},
	} {
		if got := testRules.sameName(c.a, c.b); got != c.want {
			t.Errorf("sameName(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// The purpose YNAB's bank link appends to the bank name names no payee: an
// installment for a purchase at Lidl makes Lidl no alias of Klarna.
func TestAliasesIgnorePurpose(t *testing.T) {
	imported := func(payee, bank string) ynab.TransactionDetail {
		return ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{ID: payee, Cleared: "cleared",
			ImportID: new("YNAB:1"), ImportPayeeNameOriginal: new(bank)}, PayeeName: new(payee)}
	}
	existing := []ynab.TransactionDetail{
		imported("Transfer : Klarna", "Klarna Bank AB - Purchase at Lidl - IBAN: DE00"),
		imported("Kindergeld", "Bundesagentur für Arbeit - Familien kasse - KG1 - IBAN: DE00"),
		imported("Groceries", "LIDL 1234"),
	}
	for _, c := range []struct{ bank, want string }{
		{"LIDL SAGT DANKE", "LIDL SAGT DANKE,Groceries"},
		{"Klarna Bank AB", "Klarna Bank AB,Transfer : Klarna"},
		{"Bundesagentur für Arbeit - Familienkasse", "Bundesagentur für Arbeit - Familienkasse,Kindergeld"},
	} {
		if got := strings.Join(testRules.aliases(existing, c.bank), ","); got != c.want {
			t.Errorf("aliases(%q) = %s, want %s", c.bank, got, c.want)
		}
	}
}

func TestIsEstimate(t *testing.T) {
	if !testRules.isEstimate(planned("e", "2026-12-01", "Lidl", -55000, "orange", "")) {
		t.Error("orange flag is no estimate")
	}
	if !testRules.isEstimate(planned("e", "2026-12-01", "Lidl", -55000, "", "Abrechnung, Schätzung")) {
		t.Error("memo Schätzung is no estimate")
	}
	if testRules.isEstimate(planned("e", "2026-12-01", "Lidl", -55000, "red", "")) {
		t.Error("red flag is an estimate")
	}
	cleared := planned("e", "2026-12-01", "Lidl", -55000, "orange", "")
	cleared.Cleared = "cleared"
	if testRules.isEstimate(cleared) {
		t.Error("cleared transaction is an estimate")
	}
}

func TestPairPlanned(t *testing.T) {
	transfer := planned("pay", "2026-12-17", "Transfer : Mastercard", -1735340, "", "Abrechnung, inkl. Platzhalter")
	transfer.TransferAccountID = new("card")
	existing := []ynab.TransactionDetail{
		planned("stw", "2026-12-16", "Stadtwerke", -90000, "", ""),
		planned("kg", "2027-01-01", "Kindergeld", 534000, "", ""),
		transfer,
		planned("lidl", "2026-12-01", "Lidl", -55000, "orange", ""), // an estimate of spending: not paired
		planned("rent", "2026-12-07", "Miete", -1065000, "", ""),
	}
	bookings := []ynab.SaveTransaction{
		booking("2026-12-16", -92500),   // Stadtwerke, other amount
		booking("2027-01-02", 518000),   // Kindergeld from the Familienkasse, known from before
		booking("2026-12-17", -1745340), // the card payment
		booking("2026-12-02", -20000),   // Lidl: uses up the estimate instead
		booking("2026-12-07", -1065000), // rent as planned: same amount, whatever the payee
	}
	// Kindergeld: an earlier import of the Familienkasse was given the payee Kindergeld.
	earlier := ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{ID: "dec", Date: "2026-12-01",
		Amount: 518000, Cleared: "cleared", ImportID: new("YNAB:1"), ImportPayeeNameOriginal: new("Bundesagentur fuer Arbeit Familienkasse")},
		PayeeName: new("Kindergeld")}
	names := [][]string{{"Stadtwerke Luebbecke"}, testRules.aliases([]ynab.TransactionDetail{earlier}, "Bundesagentur fuer Arbeit Familienkasse"),
		{"Postbank"}, {"Lidl sagt Danke"}, {"Vermieter"}}
	got := testRules.pairPlanned(bookings, names, existing, 5, false, true)
	want := map[string]int64{"stw": -92500, "kg": 518000, "pay": -1745340, "rent": -1065000}
	if len(got) != len(want) {
		t.Fatalf("pairs = %+v", got)
	}
	for _, adj := range got {
		if want[adj.Tx.ID] != adj.Amount || adj.Date != *bookings[adj.Booking].Date || adj.Exact != (adj.Tx.ID == "rent") {
			t.Errorf("%s paired with %d on %s, exact %v", adj.Tx.ID, adj.Amount, adj.Date, adj.Exact)
		}
	}
	// Without adjust, only the same amount pairs.
	if got := testRules.pairPlanned(bookings, names, existing, 5, false, false); len(got) != 1 || got[0].Tx.ID != "rent" {
		t.Errorf("without adjust: %+v", got)
	}
	// A split of the amount is booked as it is.
	split := planned("sp", "2026-12-03", "Drogerie", -4000, "", "")
	split.Subtransactions = []ynab.SubTransaction{{Amount: -3000}, {Amount: -1000}}
	if got := testRules.pairPlanned([]ynab.SaveTransaction{booking("2026-12-04", -4000)}, [][]string{{"dm"}},
		[]ynab.TransactionDetail{split}, 5, false, true); len(got) != 1 || !got[0].Exact {
		t.Errorf("split: %+v", got)
	}
	// A close amount of another payee is not the same: no guess.
	got = testRules.pairPlanned([]ynab.SaveTransaction{booking("2026-12-06", -62000)}, [][]string{{"Tankstelle"}},
		[]ynab.TransactionDetail{planned("rest", "2026-12-05", "Restaurant", -65000, "", "")}, 5, false, true)
	if len(got) != 0 {
		t.Errorf("guessed %+v", got)
	}
	// A card payment planned as an estimate takes a booking within half of
	// it, not one far off.
	got = testRules.pairPlanned([]ynab.SaveTransaction{booking("2026-12-17", -92500)}, [][]string{{"Stadtwerke"}},
		[]ynab.TransactionDetail{transfer}, 5, false, true)
	if len(got) != 0 {
		t.Errorf("paired the card payment with %+v", got)
	}
	// Same payee, but 40 % off: not the same.
	got = testRules.pairPlanned([]ynab.SaveTransaction{booking("2026-12-16", -126000)}, [][]string{{"Stadtwerke"}},
		[]ynab.TransactionDetail{planned("stw", "2026-12-16", "Stadtwerke", -90000, "", "")}, 5, false, true)
	if len(got) != 0 {
		t.Errorf("paired %+v", got)
	}
}

func TestStatementEnd(t *testing.T) {
	for date, want := range map[string]string{
		"2026-12-01": "2026-12-10", "2026-12-10": "2026-12-10", "2026-12-11": "2027-01-10",
		"2026-01-31": "2026-02-10",
	} {
		if got := statementEnd(date, 10); got != want {
			t.Errorf("statementEnd(%s) = %s, want %s", date, got, want)
		}
	}
	if got := statementEnd("2026-02-15", 31); got != "2026-02-28" {
		t.Errorf("end of a short month = %s", got)
	}
}

func TestUseEstimates(t *testing.T) {
	cat := func(e ynab.TransactionDetail, c string) ynab.TransactionDetail { e.CategoryID = new(c); return e }
	existing := []ynab.TransactionDetail{
		cat(planned("fuel", "2026-12-01", "Tankstelle", -175000, "orange", ""), "sprit"),
		cat(planned("lidl", "2026-12-01", "Lidl", -55000, "orange", ""), "food"),
		cat(planned("picnic", "2026-12-01", "Picnic", -79320, "orange", ""), "food"),
		cat(planned("old", "2026-11-05", "Lidl", -30000, "orange", ""), "food"), // November's period
	}
	spends := []spend{
		{Date: "2026-12-05", Amount: -60000, Payees: []string{"Tankstelle Shell"}, CategoryID: "sprit"},
		{Date: "2026-12-04", Amount: -70000, Payees: []string{"Kaufland"}, CategoryID: "food"}, // uses Lidl up, then 15 of Picnic
		{Date: "2026-12-20", Amount: -10000, Payees: []string{"Lidl"}, CategoryID: "food"},     // after the period
	}
	p := periods{statementDay: 10, lastStatement: "2026-11-10", until: "2026-12-06", days: 5, settleDays: 3}
	got := map[string]estimateChange{}
	for _, ch := range testRules.useEstimates(spends, existing, p) {
		got[ch.Tx.ID] = ch
	}
	want := map[string]int64{"fuel": -115000, "lidl": 0, "picnic": -64320, "old": 0}
	if len(got) != len(want) {
		t.Fatalf("changes = %+v", got)
	}
	for id, amount := range want {
		if got[id].Amount != amount {
			t.Errorf("%s = %d, want %d (%s)", id, got[id].Amount, amount, got[id].Reason)
		}
	}
	if got["old"].Reason != "period over" {
		t.Errorf("old: %s", got["old"].Reason)
	}
	// A booking of a reservation uses up only the estimates dated before the
	// reservation: one made on its day or later counted it already.
	late := []ynab.TransactionDetail{
		cat(planned("before", "2026-12-02", "Lidl", -50000, "orange", ""), "food"),
		cat(planned("after", "2026-12-03", "Lidl", -50000, "orange", ""), "food"),
	}
	booked := []spend{{Date: "2026-12-05", Amount: -20000, Payees: []string{"Kaufland"}, CategoryID: "food", Reserved: "2026-12-03"}}
	got = map[string]estimateChange{}
	for _, ch := range testRules.useEstimates(booked, late, p) {
		got[ch.Tx.ID] = ch
	}
	if len(got) != 1 || got["before"].Amount != -30000 {
		t.Errorf("reservation booked: %+v", got)
	}
	booked[0].Reserved = "2026-12-02" // the reservation came first: neither estimate is used
	if got := testRules.useEstimates(booked, late, p); len(got) != 0 {
		t.Errorf("reservation booked before the estimates: %+v", got)
	}
	// Once the bank has made the statement, what is left goes.
	p.lastStatement = "2026-12-10"
	for _, ch := range testRules.useEstimates(nil, existing[:1], p) {
		if ch.Amount != 0 || ch.Reason != "period over" {
			t.Errorf("after the statement: %+v", ch)
		}
	}
}

func TestFindPayment(t *testing.T) {
	pay := planned("pay", "2026-12-17", "Transfer : Konto", 1735340, "", "")
	pay.TransferAccountID = new("konto")
	if p, ok := findPayment("card", "2026-12-10", 25, []ynab.TransactionDetail{pay}, nil, nil); !ok || p.Tx.ID != "pay" {
		t.Errorf("entered payment not found")
	}
	sched := []ynab.ScheduledTransactionDetail{
		{ID: "monthly", DateNext: "2027-01-18", Frequency: "monthly", Amount: -1000, AccountID: "konto", TransferAccountID: new("card")},
		{ID: "jan", DateNext: "2027-01-18", Frequency: "never", Amount: -1400000, AccountID: "konto", TransferAccountID: new("card")},
	}
	if p, ok := findPayment("card", "2027-01-10", 25, nil, sched, nil); !ok || p.Scheduled.ID != "jan" {
		t.Errorf("scheduled payment = %+v, %v", p, ok)
	}
	if _, ok := findPayment("card", "2026-12-10", 25, nil, sched, nil); ok {
		t.Error("January's payment taken for December")
	}
}

// TestSyncCard runs a sync of a card with --dry-run: estimates are used up
// and the planned payment takes what the card owes.
func TestSyncCard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bookings.json")
	data := `{"since":"2026-12-01","until":"2026-12-12","accounts":[
		{"id":"5415","kind":"card","name":"Card","ynab_account":"savings",
		 "statement":{"last_statement":"2026-11-10","next_statement":"2026-12-10"},
		 "bookings":[
			{"date":"2026-12-05","amount":-60000,"payee":"Tankstelle Shell","memo":"SHELL"},
			{"date":"2026-12-04","amount":-20000,"payee":"Lidl sagt Danke","memo":"LIDL"}]}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	api := &fakeAPI{t: t, extra: func(method, path string) (string, bool) {
		switch {
		case method == "GET" && strings.HasSuffix(path, "/accounts/"+savingsID+"/transactions"):
			return `{"transactions":[
				{"id":"fuel","date":"2026-12-01","amount":-175000,"cleared":"uncleared","flag_color":"orange",
				 "account_id":"` + savingsID + `","payee_name":"Tankstelle","subtransactions":[]},
				{"id":"lidl","date":"2026-12-01","amount":-55000,"cleared":"uncleared","memo":"Platzhalter",
				 "account_id":"` + savingsID + `","payee_name":"Lidl","subtransactions":[]}],"server_knowledge":1}`, true
		case method == "GET" && strings.HasSuffix(path, "/scheduled_transactions"):
			return `{"scheduled_transactions":[
				{"id":"pay","date_first":"2026-12-17","date_next":"2026-12-17","frequency":"never","amount":-1400000,
				 "account_id":"` + checkingID + `","account_name":"Checking","transfer_account_id":"` + savingsID + `",
				 "payee_id":"p","memo":"Schätzung","deleted":false}],"server_knowledge":1}`, true
		}
		return "", false
	}}
	out, err := run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	// The savings account stands in for the card: its balance is -5,00 €,
	// after the bookings and the estimates they lower still -5,00 €.
	for _, want := range []string{
		`"id": "fuel"`, `"amount": -115000`, // 175 less 60 of fuel
		`"id": "lidl"`, `"amount": -35000`, // 55 less 20 at Lidl
		"PUT ", `"amount": -5000`, // the payment of the statement on 10 December
		"estimate partly used", "card payment, estimate 2026-12-10 (scheduled)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, "moved from") {
		t.Errorf("payment moved without cards.payment_offset_days:\n%s", out)
	}
	// The bank takes the payment 5 days after the statement: on the 15th,
	// a Tuesday.
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "cards:\n  payment_offset_days: 5\n"))
	out, err = run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	for _, want := range []string{`"date": "2026-12-15"`, "moved from 2026-12-17"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %s:\n%s", want, out)
		}
	}
	// On a Saturday, it moves to the Monday after.
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "cards:\n  payment_offset_days: 9\n"))
	out, err = run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) || !strings.Contains(out, `"date": "2026-12-21"`) {
		t.Errorf("err = %v, output lacks the Monday:\n%s", err, out)
	}
	// A Sunday with the Monday still within cards.payment_days: the Monday.
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "cards:\n  payment_offset_days: 10\n  payment_days: 11\n"))
	out, err = run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) || !strings.Contains(out, `"date": "2026-12-21"`) {
		t.Errorf("err = %v, output lacks the Monday:\n%s", err, out)
	}
	// Where the Monday lies past cards.payment_days, the Friday before.
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "cards:\n  payment_offset_days: 9\n  payment_days: 10\n"))
	out, err = run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) || !strings.Contains(out, `"date": "2026-12-18"`) {
		t.Errorf("err = %v, output lacks the Friday:\n%s", err, out)
	}
}

func TestScheduledBy(t *testing.T) {
	sched := []ynab.ScheduledTransactionDetail{
		{DateNext: "2026-12-17", Amount: -1735340, AccountID: "konto", TransferAccountID: new("card")}, // pays the card
		{DateNext: "2027-01-01", Amount: -50000, AccountID: "card"},                                    // donation on the card
		{DateNext: "2027-01-16", Amount: -104730, AccountID: "card"},                                   // after the statement
		{DateNext: "2026-12-20", Amount: -34990, AccountID: "konto"},                                   // another account
		{DateNext: "2026-12-05", Amount: -1, AccountID: "card"},                                        // overdue, not entered yet
	}
	if got := scheduledBy("card", sched, "2027-01-10"); got != 1735340-50000-1 {
		t.Errorf("scheduledBy = %d", got)
	}
}

func TestPairPlannedReservesExact(t *testing.T) {
	// 100 is booked as planned; 110 must not take its plan.
	got := testRules.pairPlanned([]ynab.SaveTransaction{booking("2026-12-02", -110000), booking("2026-12-01", -100000)},
		[][]string{{"Shop"}, {"Shop"}}, []ynab.TransactionDetail{planned("p", "2026-12-01", "Shop", -100000, "", "")},
		5, false, true)
	if len(got) != 1 || got[0].Booking != 1 || !got[0].Exact {
		t.Errorf("paired %+v", got)
	}
	// On a card, the payment booked by the bank takes a planned transfer into
	// the card whatever its payee.
	pay := planned("pay", "2026-12-17", "Transfer : Konto", 1735340, "", "")
	pay.TransferAccountID = new("konto")
	got = testRules.pairPlanned([]ynab.SaveTransaction{booking("2026-12-17", 1745340)}, [][]string{{"Zahlung erhalten"}},
		[]ynab.TransactionDetail{pay}, 5, true, true)
	if len(got) != 1 || got[0].Amount != 1745340 {
		t.Errorf("card payment: %+v", got)
	}
}

// TestSyncFinishesPending: a sync stopped between importing and changing the
// estimates left the changes; the next sync makes those whose estimate is
// unchanged, and removes the file.
func TestSyncFinishesPending(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	path := filepath.Join(state, appName, "sync-pending-"+checkingID+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	// Of the two bookings, only the one at the Tankstelle was entered, as
	// the links tell.
	pending := `{"spends":[
		{"key":"FTS:-60000:2026-12-05:abc:1","spend":{"Date":"2026-12-05","Amount":-60000,"Payees":["Tankstelle"]}},
		{"key":"FTS:-40000:2026-12-05:def:1","spend":{"Date":"2026-12-05","Amount":-40000,"Payees":["Lidl"]}}],
		"rules":{"flag":"orange","min_word_length":3,"by_payee":true,"by_category":true,"delete_when_over":true},
		"periods":{"until":"2026-12-06","days":5,"settle_days":3},
		"estimates":[
		{"id":"fuel","date":"2026-12-01","amount":-175000,"cleared":"uncleared","payee_name":"Tankstelle","flag_color":"orange","subtransactions":[]},
		{"id":"lidl","date":"2026-12-01","amount":-55000,"cleared":"uncleared","payee_name":"Lidl","flag_color":"orange","subtransactions":[]}]}`
	links := filepath.Join(state, appName, "sync-links-"+checkingID+".json")
	if err := os.WriteFile(links, []byte(`{"b":["FTS:-60000:2026-12-05:abc:1"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(pending), 0o600); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(t.TempDir(), "bookings.json")
	if err := os.WriteFile(input, []byte(`{"since":"2026-12-01","until":"2026-12-06","accounts":[
		{"id":"DE00","kind":"giro","name":"Giro","ynab_account":"checking","bookings":[]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy := false
	api := &fakeAPI{t: t, extra: func(method, path string) (string, bool) {
		switch {
		case method == "GET" && strings.HasSuffix(path, "/accounts/"+checkingID+"/transactions"):
			if legacy {
				// imported by an earlier version
				return `{"transactions":[{"id":"b","date":"2026-12-05","amount":-60000,"cleared":"cleared",
					"import_id":"FTS:-60000:2026-12-05:abc:1","subtransactions":[]}]}`, true
			}
			return `{"transactions":[{"id":"b","date":"2026-12-05","amount":-60000,"cleared":"cleared","subtransactions":[]}]}`, true
		case method == "GET" && strings.HasSuffix(path, "/transactions/fuel"):
			return `{"transaction":{"id":"fuel","date":"2026-12-01","amount":-175000,"cleared":"uncleared","payee_name":"Tankstelle","flag_color":"orange"}}`, true
		case method == "GET" && strings.HasSuffix(path, "/transactions/lidl"):
			// changed by hand since: left alone
			return `{"transaction":{"id":"lidl","date":"2026-12-01","amount":-40000,"cleared":"uncleared","payee_name":"Lidl","flag_color":"orange"}}`, true
		case method == "PATCH" && strings.HasSuffix(path, "/transactions"):
			return `{"transaction_ids":["fuel"],"transactions":[]}`, true
		case method == "GET" && strings.HasSuffix(path, "/scheduled_transactions"):
			return `{"scheduled_transactions":[]}`, true
		}
		return "", false
	}}
	if _, err := run(t, api, "tx", "sync", "--input", input); err != nil {
		t.Fatal(err)
	}
	if len(api.requests) != 1 || api.requests[0] != "PATCH /plans/last-used/transactions" {
		t.Errorf("requests = %v", api.requests)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("pending changes not removed: %v", err)
	}
	// Stopped before the links were kept, and a file of an earlier version
	// that imported with import ids: the bookings are found in YNAB.
	for n, file := range []string{
		pending,
		`{"import_ids":["FTS:-60000:2026-12-05:abc:1"],"names":{"FTS:-60000:2026-12-05:abc:1":["Tankstelle"]},
		"rules":{"flag":"orange","min_word_length":3,"by_payee":true,"by_category":true,"delete_when_over":true},
		"periods":{"until":"2026-12-06","days":5,"settle_days":3},
		"estimates":[{"id":"fuel","date":"2026-12-01","amount":-175000,"cleared":"uncleared","payee_name":"Tankstelle","flag_color":"orange","subtransactions":[]}]}`,
	} {
		if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(links)
		api.requests, legacy = nil, n == 1
		if _, err := run(t, api, "tx", "sync", "--input", input); err != nil {
			t.Fatal(err)
		}
		if len(api.requests) != 1 || api.requests[0] != "PATCH /plans/last-used/transactions" {
			t.Errorf("requests = %v", api.requests)
		}
	} // The transaction was there before: not one entered.
	if err := os.WriteFile(path, []byte(strings.Replace(pending, `"spends":[`, `"before":["b"],"spends":[`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	api.requests, legacy = nil, false
	if _, err := run(t, api, "tx", "sync", "--input", input); err != nil {
		t.Fatal(err)
	}
	if len(api.requests) != 0 {
		t.Errorf("requests = %v", api.requests)
	}
}

// TestSyncBookedTransfer: a transfer the other account booked already takes
// a booking of its amount, keeping its date, but none of another amount:
// another plan takes that.
func TestSyncBookedTransfer(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "bookings.json")
	write := func(amount string) {
		data := `{"since":"2026-12-01","until":"2026-12-10","accounts":[
			{"id":"DE00","kind":"giro","name":"Giro","ynab_account":"checking","bookings":[
			{"date":"2026-12-04","amount":` + amount + `,"payee":"Umbuchung","memo":""}]}]}`
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	api := &fakeAPI{t: t, extra: func(method, path string) (string, bool) {
		switch {
		case method == "GET" && strings.HasSuffix(path, "/accounts/"+checkingID+"/transactions"):
			return `{"transactions":[{"id":"tr","date":"2026-12-03","amount":50000,"cleared":"uncleared","payee_name":"Transfer : Savings",
				"transfer_account_id":"` + savingsID + `","transfer_transaction_id":"other","subtransactions":[]},
				{"id":"p2","date":"2026-12-04","amount":50000,"cleared":"uncleared","payee_name":"Umbuchung","subtransactions":[]}]}`, true
		case method == "GET" && strings.HasSuffix(path, "/transactions/other"):
			return `{"transaction":{"id":"other","date":"2026-12-03","amount":-50000,"cleared":"cleared"}}`, true
		}
		return "", false
	}}
	write("50000")
	out, err := run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if !strings.Contains(out, `"id": "tr"`) || !strings.Contains(out, `"date": "2026-12-03"`) || strings.Contains(out, "POST ") {
		t.Errorf("not booked on its date:\n%s", out)
	}
	write("52000")
	out, err = run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	// The other plan of its payee takes it.
	if strings.Contains(out, `"id": "tr"`) || !strings.Contains(out, `"id": "p2"`) || !strings.Contains(out, `"amount": 52000`) {
		t.Errorf("transfer adjusted, or the plan not:\n%s", out)
	}
}

func TestPeriodsEndExplicit(t *testing.T) {
	p := periods{statementDay: 31, lastStatement: "2027-01-31", nextStatement: "2027-02-28"}
	for date, want := range map[string]string{
		"2027-01-30": "2027-01-31",
		"2027-02-01": "2027-02-28",
		"2027-02-28": "2027-02-28",
	} {
		if got := p.end(date); got != want {
			t.Errorf("end(%s) = %s, want %s", date, got, want)
		}
	}
}

func TestOccurrences(t *testing.T) {
	for _, tc := range []struct {
		freq, first, next, end string
		want                   []string
	}{
		{"never", "2026-12-12", "2026-12-12", "2027-01-10", []string{"2026-12-12"}},
		{"weekly", "2026-11-01", "2026-12-13", "2027-01-03", []string{"2026-12-13", "2026-12-20", "2026-12-27", "2027-01-03"}},
		{"monthly", "2026-10-31", "2026-11-30", "2027-01-31", []string{"2026-11-30", "2026-12-31", "2027-01-31"}},
		{"twiceAMonth", "2026-01-30", "2027-02-15", "2027-03-31", []string{"2027-02-15", "2027-02-28", "2027-03-15", "2027-03-30"}},
		{"yearly", "2026-03-01", "2027-03-01", "2027-02-28", nil},
	} {
		s := ynab.ScheduledTransactionDetail{}
		s.Frequency, s.DateFirst, s.DateNext = tc.freq, tc.first, tc.next
		if got := occurrences(s, tc.end); !slices.Equal(got, tc.want) {
			t.Errorf("%s: occurrences = %v, want %v", tc.freq, got, tc.want)
		}
	}
}

var testRules = defaultSyncSettings().rules()

func TestPeriodsEndShiftedLast(t *testing.T) {
	p := periods{statementDay: 31, lastStatement: "2027-02-26", nextStatement: "2027-03-31"}
	if got := p.end("2027-02-01"); got != "2027-02-26" {
		t.Errorf("end = %s, want the last statement", got)
	}
	if got := p.end("2027-01-20"); got != "2027-01-31" {
		t.Errorf("end = %s, want 2027-01-31", got)
	}
}

func TestMemoMatches(t *testing.T) {
	for _, c := range []struct {
		memo, text string
		want       bool
	}{
		{"match: aral|shell", "SHELL 1234 Luebbecke", true},
		{"Tanken; match: aral|shell; Schätzung", "Esso Station", false},
		{"Match: (bad", "x (BAD y", true}, // not a regular expression: literal text
		{"Vertrag 4711-998877", "Stadtwerke KD 998877 Abschlag", true},
		{"Vertrag 4711", "Kunde 4711", false}, // too short for a reference
		{"Abschlag Dezember", "Abschlag Dezember", false},
		{"", "anything", false},
	} {
		if got := testRules.memoMatches(c.memo, c.text); got != c.want {
			t.Errorf("memoMatches(%q, %q) = %v", c.memo, c.text, got)
		}
	}
	off := testRules
	off.MemoKey, off.MemoReferences = "", false
	if off.memoMatches("match: shell", "Shell") || off.memoMatches("998877", "998877") {
		t.Error("memo matching not turned off")
	}
}

// TestPairPlannedByMemo: a planned transaction of another payee name is
// paired by the reference in its memo.
func TestPairPlannedByMemo(t *testing.T) {
	b := booking("2026-12-15", -61000)
	b.Memo = ynab.Value("Abschlag Kundennr 20991234 Strom")
	got := testRules.pairPlanned([]ynab.SaveTransaction{b}, [][]string{{"E.ON Energie Deutschland"}},
		[]ynab.TransactionDetail{planned("strom", "2026-12-15", "Stromanbieter", -58000, "", "Kd 20991234")}, 5, false, true)
	if len(got) != 1 || got[0].Tx.ID != "strom" || got[0].Amount != -61000 {
		t.Errorf("got %+v", got)
	}
}

// TestUseEstimatesByMemo: a booking of another payee uses up the estimate
// whose memo picks it out.
func TestUseEstimatesByMemo(t *testing.T) {
	existing := []ynab.TransactionDetail{planned("fuel", "2026-12-01", "Tanken", -100000, "orange", "match: aral|shell")}
	spends := []spend{{Date: "2026-12-03", Amount: -40000, Payees: []string{"SHELL 4711"}, Memo: "Luebbecke"}}
	p := periods{statementDay: 10, until: "2026-12-06", settleDays: 3}
	got := testRules.useEstimates(spends, existing, p)
	if len(got) != 1 || got[0].Amount != -60000 {
		t.Errorf("got %+v", got)
	}
}

// TestPairPlannedMemoTolerance: a planned card payment whose memo key picks
// out the debit takes its amount, however far off, as memo.tolerance allows.
func TestPairPlannedMemoTolerance(t *testing.T) {
	pay := planned("jan", "2027-01-18", "Transfer : Mastercard", -1400000, "",
		"Abrechnung 10.01., Schätzung; match: kreditkarte.*9649")
	pay.TransferAccountID = new("card")
	b := booking("2027-01-17", -480000)
	b.Memo = ynab.Value("ABRECHNUNG KREDITKARTE - XXXXXXXXXXXX9649 GRIESER")
	names := [][]string{{"Postbank"}}
	if got := testRules.pairPlanned([]ynab.SaveTransaction{b}, names, []ynab.TransactionDetail{pay}, 5, false, true); len(got) != 0 {
		t.Errorf("paired beyond memo.tolerance: %+v", got)
	}
	far := testRules
	far.MemoTolerance = 1000
	got := far.pairPlanned([]ynab.SaveTransaction{b}, names, []ynab.TransactionDetail{pay}, 5, false, true)
	if len(got) != 1 || got[0].Amount != -480000 {
		t.Errorf("got %+v", got)
	}
	other := booking("2027-01-17", -480000)
	other.Memo = ynab.Value("ABRECHNUNG KREDITKARTE - XXXXXXXXXXXX1111")
	if got := far.pairPlanned([]ynab.SaveTransaction{other}, names, []ynab.TransactionDetail{pay}, 5, false, true); len(got) != 0 {
		t.Errorf("another card paired: %+v", got)
	}
}

// TestSyncReserved: what the bank only reserved is entered uncleared without
// import id, unless entered already; a reservation entered earlier that the
// bank dropped is deleted, one a booking takes is kept.
func TestSyncReserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bookings.json")
	data := `{"since":"2026-12-01","until":"2026-12-12","accounts":[
		{"id":"5415","kind":"card","name":"Card","ynab_account":"savings","reservations":true,
		 "bookings":[
			{"date":"2026-12-06","amount":-30000,"payee":"Kaufland","memo":"Kaufland, Luebbecke","reserved":true},
			{"date":"2026-12-05","amount":-12000,"payee":"Rossmann","memo":"Rossmann, Luebbecke","reserved":true},
			{"date":"2026-12-04","amount":-7000,"payee":"Baecker","memo":"Baecker, Luebbecke","reserved":true},
			{"date":"2026-12-07","amount":-1114,"payee":"Kaufland","memo":"Kaufland, Luebbecke","reserved":true},
			{"date":"2026-12-04","amount":-4500,"payee":"Apotheke","memo":"Apotheke, Luebbecke"},
			{"date":"2026-12-08","amount":-2000,"payee":"Bistro","memo":"Bistro, Luebbecke"},
			{"date":"2026-12-09","amount":-2000,"payee":"Bistro","memo":"Bistro, Luebbecke","reserved":true}]}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	tx := func(id, date string, amount int, memo string) string {
		return fmt.Sprintf(`{"id":%q,"date":%q,"amount":%d,"cleared":"uncleared","memo":%q,"account_id":%q,"subtransactions":[]}`,
			id, date, amount, memo, savingsID)
	}
	api := &fakeAPI{t: t, extra: func(method, path string) (string, bool) {
		if method == "GET" && strings.HasSuffix(path, "/accounts/"+savingsID+"/transactions") {
			return `{"transactions":[` + strings.Join([]string{
				tx("kept", "2026-12-05", -12000, "Vorgemerkt: Rossmann, Luebbecke"),
				tx("gone", "2026-12-03", -9000, "Vorgemerkt: Lidl, Luebbecke"),
				tx("old", "2026-11-20", -8000, "Vorgemerkt: Picnic"),
				tx("taken", "2026-12-02", -4500, "Vorgemerkt: Apotheke, Luebbecke"),
				tx("hand", "2026-12-04", -7000, "Brötchen"),
				strings.Replace(tx("cleared", "2026-12-07", -1114, ""), `"uncleared"`, `"cleared"`, 1),
				strings.Replace(tx("bistro", "2026-12-08", -2000, ""), `"uncleared"`, `"cleared"`, 1),
				tx("later", "2026-12-14", -6000, "Vorgemerkt: after the fetch"),
			}, ",") + `],"server_knowledge":1}`, true
		}
		if method == "GET" && strings.HasSuffix(path, "/scheduled_transactions") {
			return `{"scheduled_transactions":[],"server_knowledge":1}`, true
		}
		return "", false
	}}
	out, err := run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	for _, want := range []string{`"memo": "Vorgemerkt: Kaufland, Luebbecke"`, `"memo": "Vorgemerkt: Bistro, Luebbecke"`, `"cleared": "uncleared"`,
		"DELETE ", "/transactions/gone", "reservation the bank dropped", "reserved by the bank, entered uncleared"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %s:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"/transactions/kept", "/transactions/old", "/transactions/taken", "/transactions/hand", "/transactions/later",
		"/transactions/cleared", "-1114", `"memo": "Vorgemerkt: Rossmann`, `"memo": "Vorgemerkt: Baecker`} {
		if strings.Contains(out, unwanted) {
			t.Errorf("output holds %s:\n%s", unwanted, out)
		}
	}
	// The booking at the Apotheke books the reservation taken: cleared,
	// its memo without the mark. Nothing goes in with an import id.
	for _, want := range []string{`"id": "taken"`, `"memo": "Apotheke, Luebbecke"`, "reservation, booked"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %s:\n%s", want, out)
		}
	}
	if n := strings.Count(out, `"import_id"`); n != 0 {
		t.Errorf("%d import ids, want none:\n%s", n, out)
	}
	// Another memo: the reservations entered with the old one count as
	// entered by hand, and are not deleted.
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "reservations:\n  memo: 'Reserviert: '\n"))
	out, err = run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	for _, want := range []string{`"memo": "Reserviert: Kaufland, Luebbecke"`} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, "DELETE ") {
		t.Errorf("deleted a transaction of another memo:\n%s", out)
	}
	// Left out: nothing entered, nothing deleted.
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "reservations:\n  enabled: false\n"))
	out, err = run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if strings.Contains(out, "Vorgemerkt: Kaufland") || strings.Contains(out, "DELETE ") || strings.Contains(out, `"import_id"`) {
		t.Errorf("reservations not left out:\n%s", out)
	}
	t.Setenv("YNAB_SYNC_CONFIG", "")
	// A fetch that does not list every reservation deletes none.
	if err := os.WriteFile(path, []byte(strings.Replace(data, `"reservations":true,`, "", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if strings.Contains(out, "DELETE ") || !strings.Contains(out, `"memo": "Vorgemerkt: Kaufland, Luebbecke"`) {
		t.Errorf("incomplete fetch:\n%s", out)
	}
}

// TestSyncRules: mode rules books an open transaction of another amount,
// enters a booking due from a schedule from that schedule and moves it on,
// enters the rest without import id; a second run, with the links the first
// left, changes nothing.
func TestSyncRules(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	path := filepath.Join(t.TempDir(), "bookings.json")
	data := `{"since":"2026-12-01","until":"2026-12-17","accounts":[
		{"id":"DE00","kind":"giro","name":"Giro","ynab_account":"checking","bookings":[
			{"date":"2026-12-16","amount":-92500,"payee":"Stadtwerke Luebbecke","memo":"Abschlag"},
			{"date":"2026-12-05","amount":-1399,"payee":"NETFLIX.COM","memo":"Abo"},
			{"date":"2026-12-03","amount":-500,"payee":"Kiosk","memo":""}]}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	second := false
	api := &fakeAPI{t: t, extra: func(method, path string) (string, bool) {
		switch {
		case method == "GET" && strings.HasSuffix(path, "/accounts/"+checkingID+"/transactions"):
			if second {
				return `{"transactions":[
					{"id":"stw","date":"2026-12-16","amount":-92500,"cleared":"cleared","payee_name":"Stadtwerke","subtransactions":[]},
					{"id":"n1","date":"2026-12-05","amount":-1399,"cleared":"cleared","payee_name":"Netflix","subtransactions":[]},
					{"id":"k1","date":"2026-12-03","amount":-500,"cleared":"cleared","payee_name":"Kiosk","subtransactions":[]}]}`, true
			}
			return `{"transactions":[{"id":"stw","date":"2026-12-15","amount":-90000,"cleared":"uncleared",
				"payee_name":"Stadtwerke","subtransactions":[]}]}`, true
		case method == "GET" && strings.HasSuffix(path, "/scheduled_transactions"):
			if second {
				return `{"scheduled_transactions":[]}`, true
			}
			return `{"scheduled_transactions":[{"id":"nf","date_first":"2026-11-06","date_next":"2026-12-06","frequency":"monthly",
				"amount":-1399,"account_id":"` + checkingID + `","payee_id":"pn","payee_name":"Netflix","category_id":"` + rentID + `",
				"memo":"Abo","deleted":false}]}`, true
		case method == "PATCH" && strings.HasSuffix(path, "/transactions"):
			return `{"transaction_ids":["stw"],"transactions":[{"id":"stw","date":"2026-12-16","amount":-92500,"cleared":"cleared","subtransactions":[]}]}`, true
		case method == "POST" && strings.HasSuffix(path, "/transactions"):
			return `{"transaction_ids":["n1","k1"],"transactions":[
				{"id":"k1","date":"2026-12-03","amount":-500,"cleared":"cleared","payee_name":"Kiosk","subtransactions":[]},
				{"id":"n1","date":"2026-12-05","amount":-1399,"memo":"Abo","cleared":"cleared","payee_id":"pn","subtransactions":[]}]}`, true
		case method == "PUT" && strings.HasSuffix(path, "/scheduled_transactions/nf"):
			return `{"scheduled_transaction":{"id":"nf","date_next":"2027-01-06","frequency":"monthly","amount":-1399}}`, true
		}
		return "", false
	}}
	if _, err := run(t, api, "tx", "sync", "--input", path); err != nil {
		t.Fatal(err)
	}
	want := []string{"PATCH /plans/last-used/transactions", "POST /plans/last-used/transactions",
		"PUT /plans/last-used/scheduled_transactions/nf"}
	if strings.Join(api.requests, ",") != strings.Join(want, ",") {
		t.Fatalf("requests = %v", api.requests)
	}
	patch, _ := json.Marshal(api.bodies[0])
	for _, w := range []string{`"id":"stw"`, `"amount":-92500`, `"cleared":"cleared"`, `"date":"2026-12-16"`} {
		if !strings.Contains(string(patch), w) {
			t.Errorf("patch lacks %s: %s", w, patch)
		}
	}
	post, _ := json.Marshal(api.bodies[1])
	for _, w := range []string{`"payee_id":"pn"`, `"category_id":"` + rentID + `"`, `"payee_name":"Kiosk"`} {
		if !strings.Contains(string(post), w) {
			t.Errorf("post lacks %s: %s", w, post)
		}
	}
	if strings.Contains(string(post), "import_id") {
		t.Errorf("post holds an import id: %s", post)
	}
	put, _ := json.Marshal(api.bodies[2])
	if !strings.Contains(string(put), `"date":"2027-01-06"`) {
		t.Errorf("schedule not moved on: %s", put)
	}
	// The bank names are kept, for learning aliases.
	names, err := os.ReadFile(filepath.Join(state, appName, "sync-names-"+checkingID+".json"))
	if err != nil || !strings.Contains(string(names), `"n1":"NETFLIX.COM"`) {
		t.Errorf("bank names = %s, %v", names, err)
	}
	second, api.requests, api.bodies = true, nil, nil
	if _, err := run(t, api, "tx", "sync", "--input", path); err != nil {
		t.Fatal(err)
	}
	if len(api.requests) != 0 {
		t.Errorf("second run: %v", api.requests)
	}
	// A run stopped after entering the booking left its schedule: the next
	// one advances it, where it still stands at that occurrence.
	adv := `{"advances":[{"key":"FTS:-1399:2026-12-05:x:1","id":"nf","date_next":"2026-12-06","amount":-1399}],"before":[]}`
	advPath := filepath.Join(state, appName, "sync-schedules-"+checkingID+".json")
	if err := os.WriteFile(advPath, []byte(adv), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(state, appName, "sync-links-"+checkingID+".json")); err != nil {
		t.Fatal(err)
	}
	second, api.requests = false, nil
	sched := api.extra
	api.extra = func(method, path string) (string, bool) {
		if method == "GET" && strings.HasSuffix(path, "/accounts/"+checkingID+"/transactions") {
			return `{"transactions":[{"id":"n1","date":"2026-12-05","amount":-1399,"cleared":"cleared","subtransactions":[]}]}`, true
		}
		return sched(method, path)
	}
	if err := os.WriteFile(path, []byte(`{"since":"2026-12-01","until":"2026-12-17","accounts":[
		{"id":"DE00","kind":"giro","name":"Giro","ynab_account":"checking","bookings":[]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, api, "tx", "sync", "--input", path); err != nil {
		t.Fatal(err)
	}
	if len(api.requests) == 0 || api.requests[0] != "PUT /plans/last-used/scheduled_transactions/nf" {
		t.Errorf("schedule not advanced: %v", api.requests)
	}
	if _, err := os.Stat(advPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("schedules to advance not removed: %v", err)
	}
}

// TestSyncCardCreatesPayment: with cards.create_payments, a statement without
// a planned payment gets one, scheduled once from the paying account on the
// day the bank takes it, for what the card owes.
func TestSyncCardCreatesPayment(t *testing.T) {
	old := now
	now = func() time.Time { return time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = old })
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "cards:\n  create_payments: true\n  payment_account: Checking\n  payment_offset_days: 6\n"))
	path := filepath.Join(t.TempDir(), "bookings.json")
	data := `{"since":"2026-12-01","until":"2026-12-12","accounts":[
		{"id":"5415","kind":"card","name":"Card","ynab_account":"savings",
		 "statement":{"last_statement":"2026-12-10","next_statement":"2027-01-10"},"bookings":[]}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	api := &fakeAPI{t: t, extra: func(method, path string) (string, bool) {
		switch {
		case method == "GET" && strings.HasSuffix(path, "/accounts/"+savingsID+"/transactions"):
			return `{"transactions":[],"server_knowledge":1}`, true
		case method == "GET" && strings.HasSuffix(path, "/scheduled_transactions"):
			return `{"scheduled_transactions":[],"server_knowledge":1}`, true
		}
		return "", false
	}}
	out, err := run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	for _, want := range []string{"/scheduled_transactions\n", `"account_id": "` + checkingID + `"`,
		`"date": "2026-12-16"`, `"amount": -5000`, `"payee_id": "` + transferID + `"`, `"frequency": "never"`,
		`"memo": "Abrechnung 10.12."`} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %s:\n%s", want, out)
		}
	}
	if strings.Count(out, "POST ") != 1 {
		t.Errorf("more than the one payment:\n%s", out)
	}
	// Paid already: none planned.
	paid := api.extra
	api.extra = func(method, path string) (string, bool) {
		if method == "GET" && strings.HasSuffix(path, "/accounts/"+savingsID+"/transactions") {
			return `{"transactions":[{"id":"p","date":"2026-12-11","amount":5000,"cleared":"cleared","account_id":"` + savingsID + `",
				"transfer_account_id":"` + checkingID + `","subtransactions":[]}],"server_knowledge":1}`, true
		}
		return paid(method, path)
	}
	out, err = run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) && err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if strings.Contains(out, `"date": "2026-12-16"`) {
		t.Errorf("paid statement got a payment:\n%s", out)
	}
	// A monthly transfer into the card pays it too.
	api.extra = func(method, path string) (string, bool) {
		if method == "GET" && strings.HasSuffix(path, "/scheduled_transactions") {
			return `{"scheduled_transactions":[{"id":"m","date_first":"2026-11-15","date_next":"2026-12-15","frequency":"monthly",
				"amount":-5000,"account_id":"` + checkingID + `","transfer_account_id":"` + savingsID + `","deleted":false}],"server_knowledge":1}`, true
		}
		return paid(method, path)
	}
	out, err = run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) && err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if strings.Contains(out, "/scheduled_transactions\n") {
		t.Errorf("monthly payment duplicated:\n%s", out)
	}
}

// TestSyncReview: --review starts after the last transaction reconciled,
// asks which matches to make, and for a new booking whether to enter it,
// ignore it or let a transaction picked take it.
func TestSyncReview(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "bookings.json")
	data := `{"since":"2026-11-25","until":"2026-12-17","accounts":[
		{"id":"DE00","kind":"giro","name":"Giro","ynab_account":"checking","bookings":[
			{"date":"2026-12-16","amount":-92500,"payee":"Stadtwerke Luebbecke","memo":"Abschlag"},
			{"date":"2026-12-05","amount":-500,"payee":"Kiosk","memo":""},
			{"date":"2026-12-06","amount":-300,"payee":"Baecker","memo":""},
			{"date":"2026-12-01","amount":-700,"payee":"Old","memo":""}]}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	api := &fakeAPI{t: t, extra: func(method, path string) (string, bool) {
		switch {
		case method == "GET" && strings.HasSuffix(path, "/accounts/"+checkingID+"/transactions"):
			return `{"transactions":[
				{"id":"rec","date":"2026-12-02","amount":-1000,"cleared":"reconciled","payee_name":"Miete","subtransactions":[]},
				{"id":"stw","date":"2026-12-15","amount":-90000,"cleared":"uncleared","payee_name":"Stadtwerke","subtransactions":[]},
				{"id":"hand","date":"2026-12-06","amount":-320,"cleared":"uncleared","payee_name":"Brot","subtransactions":[]}]}`, true
		case method == "GET" && strings.HasSuffix(path, "/scheduled_transactions"):
			return `{"scheduled_transactions":[]}`, true
		}
		return "", false
	}}
	srv := newFakeServer(t, api)
	t.Setenv(envBaseURL, srv+"/v1")
	t.Setenv(envToken, "test-token")
	t.Setenv(envPlan, "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := Root()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	// Stadtwerke: book it; Kiosk: ignore; Baecker: link to "hand".
	root.SetIn(strings.NewReader("y\n2\n3\n"))
	root.SetArgs([]string{"--dry-run", "tx", "sync", "--input", path, "--review"})
	if err := root.Execute(); !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out.String())
	}
	got := out.String()
	for _, want := range []string{`"id": "stw"`, `"id": "hand"`, `"amount": -300`, "link: 2026-12-06  Brot"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %s:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"POST ", "-700", "Old  "} {
		if strings.Contains(got, unwanted) {
			t.Errorf("output holds %s:\n%s", unwanted, got)
		}
	}
}

// TestShopOf: a booking of a payment service goes by the shop it names, and
// the name of the service stands for no payee of an earlier booking.
func TestShopOf(t *testing.T) {
	s := defaultSyncSettings()
	s.Payees.Services = []paymentService{paypalService}
	rules := s.rules()
	const bank = "PayPal (Europe) S.a r.l. et Cie, S. C.A."
	for _, c := range []struct{ name, memo, want string }{
		{bank, "1055314107136 . Nintendo, Ihr Einkauf bei Nintendo", "Nintendo"},
		{bank, "1055428715981 PP.6694.PP . HP Deutschland GmbH, Ihr Einkauf bei HP Deutschland GmbH", "HP Deutschland GmbH"},
		{"PAYPAL", "INSTANT TRANSFER", ""},
		{"Nintendo", "Ihr Einkauf bei Nintendo", ""},
	} {
		if got := rules.shopOf(c.name, c.memo); got != c.want {
			t.Errorf("shopOf(%q, %q) = %q, want %q", c.name, c.memo, got, c.want)
		}
	}
	held := func(payee, name string) ynab.TransactionDetail {
		return ynab.TransactionDetail{PayeeName: new(payee), ImportPayeeNameOriginal: new(name)}
	}
	existing := []ynab.TransactionDetail{held("HP Ink", bank), held("HP Ink", "HP Deutschland GmbH")}
	if got := strings.Join(rules.aliases(existing, bank), ","); got != bank {
		t.Errorf("PayPal learned %s", got)
	}
	if got := strings.Join(rules.aliases(existing, "HP Deutschland GmbH"), ","); got != "HP Deutschland GmbH,HP Ink" {
		t.Errorf("the shop learned %s", got)
	}
	// Without services, none is known.
	if got := testRules.shopOf(bank, "Ihr Einkauf bei Nintendo"); got != "" {
		t.Errorf("no services: shop %q", got)
	}
}

func TestMemoWithPurpose(t *testing.T) {
	long := strings.Repeat("ä", maxMemo)
	for _, c := range []struct{ memo, purpose, want string }{
		{"Strom", "Abschlag 4711", "Strom; Abschlag 4711"},
		{"", "Abschlag 4711", "Abschlag 4711"},
		{"Strom", "", "Strom"},
		{"Strom; abschlag 4711", "Abschlag 4711", "Strom; abschlag 4711"},
		{long, "Abschlag", long},
		{"Strom", long, "Strom; " + strings.Repeat("ä", maxMemo-7)},
	} {
		if got := memoWithPurpose(c.memo, ynab.SaveTransaction{Memo: ynab.Value(c.purpose)}); got != c.want {
			t.Errorf("%q with %q = %q", c.memo, c.purpose, got)
		}
	}
	// What follows the memo key still ends where it did.
	memo := memoWithPurpose("match: aral", ynab.SaveTransaction{Memo: ynab.Value("Tanken")})
	if m := defaultSyncSettings().rules(); !m.memoKeyMatches(memo, "ARAL 12") {
		t.Errorf("%q matches no more", memo)
	}
}
