package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dgrieser/ynab-cli/internal/bankcsv"
	"github.com/dgrieser/ynab-cli/internal/ynab"
)

func TestMain(m *testing.M) {
	now = func() time.Time { return time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC) }
	os.Exit(m.Run())
}

func TestParseDate(t *testing.T) {
	for in, want := range map[string]string{
		"2026-01-31": "2026-01-31",
		"today":      "2026-12-05",
		"Yesterday":  "2026-12-04",
		"tomorrow":   "2026-12-06",
		"30d":        "2026-11-05",
		"0d":         "2026-12-05",
	} {
		if got, err := parseDate(in); err != nil || got != want {
			t.Errorf("parseDate(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "2026-13-01", "05.12.2026", "-3d", "d", "3x"} {
		if got, err := parseDate(in); err == nil {
			t.Errorf("parseDate(%q) = %q; want an error", in, got)
		}
	}
}

func TestParseMonth(t *testing.T) {
	for in, want := range map[string]string{
		"":           "current",
		"current":    "current",
		"previous":   "2026-11-01",
		"next":       "2027-01-01",
		"2026-02":    "2026-02-01",
		"2026-02-17": "2026-02-01",
	} {
		if got, err := parseMonth(in); err != nil || got != want {
			t.Errorf("parseMonth(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	// late on the last day of a month west of Greenwich, UTC is in the next one
	saved := now
	now = func() time.Time { return time.Date(2026, 11, 30, 22, 0, 0, 0, time.FixedZone("UTC-5", -5*3600)) }
	if first, last, err := monthRange("current"); err != nil || first != "2026-12-01" || last != "2026-12-31" {
		t.Errorf("monthRange(current) = %s, %s, %v", first, last, err)
	}
	if got, _ := parseMonth("previous"); got != "2026-11-01" {
		t.Errorf("parseMonth(previous) = %s", got)
	}
	now = saved
	if _, err := parseMonth("feb"); err == nil {
		t.Error("parseMonth(feb) succeeded")
	}
}

func TestChoose(t *testing.T) {
	cands := []candidate{
		{id: "11111111-1111-1111-1111-111111111111", names: []string{"Checking"}},
		{id: "22222222-2222-2222-2222-222222222222", names: []string{"Savings"}},
		{id: "33333333-3333-3333-3333-333333333333", names: []string{"Savings goal"}},
	}
	for in, want := range map[string]string{
		"checking":                             cands[0].id,
		"CHECK":                                cands[0].id,
		"savings":                              cands[1].id, // the exact name wins over the longer one
		"goal":                                 cands[2].id,
		"22222222-2222-2222-2222-222222222222": cands[1].id,
	} {
		if got, err := choose("account", in, cands); err != nil || got != want {
			t.Errorf("choose(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := choose("account", "nothing", cands); err == nil || !strings.Contains(err.Error(), "no account matches") {
		t.Errorf("choose(nothing) err = %v", err)
	}
	// stdin of a test is no terminal, so several matches are an error
	if _, err := choose("account", "s", cands); err == nil || !strings.Contains(err.Error(), "matches several accounts") {
		t.Errorf("choose(s) err = %v", err)
	}
}

func TestReadTransactions(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "tx.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	one, err := readTransactions(write(`{"account_id":"a","amount":-1000}`))
	if err != nil || one.Transaction == nil || *one.Transaction.Amount != -1000 {
		t.Errorf("bare transaction = %+v, %v", one, err)
	}
	wrapped, err := readTransactions(write(`{"transaction":{"account_id":"a","amount":5}}`))
	if err != nil || wrapped.Transaction == nil || *wrapped.Transaction.Amount != 5 {
		t.Errorf("wrapped transaction = %+v, %v", wrapped, err)
	}
	many, err := readTransactions(write(`[{"account_id":"a","amount":1},{"account_id":"a","amount":2}]`))
	if err != nil || len(many.Transactions) != 2 {
		t.Errorf("array = %+v, %v", many, err)
	}
	if _, err := readTransactions(write(`{"account_id":"a","amout":1}`)); err == nil {
		t.Error("unknown field accepted")
	}
	for _, bad := range []string{`{"account_id":"a","amount":1}]`, `{"account_id":"a"} {}`, `[{"account_id":"a"}] x`} {
		if _, err := readTransactions(write(bad)); err == nil {
			t.Errorf("trailing content accepted: %s", bad)
		}
	}
	if _, err := readTransactions(write(`{"transactions":[]}`)); err == nil {
		t.Error("empty list accepted")
	}
}

// fakeAPI serves a small plan and records the requests that change data.
type fakeAPI struct {
	t        *testing.T
	requests []string
	bodies   []map[string]any
	queries  []string
	// extra answers requests the fixed answers below do not, or differently:
	// it returns the data and true.
	extra func(method, path string) (string, bool)
}

const (
	checkingID  = "aaaaaaaa-0000-0000-0000-000000000001"
	savingsID   = "aaaaaaaa-0000-0000-0000-000000000002"
	transferID  = "bbbbbbbb-0000-0000-0000-000000000002"
	groceriesID = "cccccccc-0000-0000-0000-000000000001"
	rentID      = "cccccccc-0000-0000-0000-000000000002"
	reweID      = "dddddddd-0000-0000-0000-000000000001"
)

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer test-token" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"id":"401","name":"unauthorized","detail":"Unauthorized"}}`)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/v1")
	f.queries = append(f.queries, path+"?"+r.URL.RawQuery)
	if r.Method != http.MethodGet {
		f.requests = append(f.requests, r.Method+" "+path)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.bodies = append(f.bodies, body)
	}
	data := ""
	if f.extra != nil {
		if d, ok := f.extra(r.Method, path); ok {
			_, _ = io.WriteString(w, `{"data":`+d+`}`)
			return
		}
	}
	switch {
	case r.Method == http.MethodGet && path == "/user":
		data = `{"user":{"id":"u1"}}`
	case r.Method == http.MethodGet && path == "/plans":
		data = `{"plans":[{"id":"eeeeeeee-0000-0000-0000-000000000001","name":"Household"}]}`
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/accounts"):
		data = `{"accounts":[
			{"id":"` + checkingID + `","name":"Checking","type":"checking","on_budget":true,"balance":100000,"balance_formatted":"100,00 €","transfer_payee_id":"bbbbbbbb-0000-0000-0000-000000000001","deleted":false},
			{"id":"` + savingsID + `","name":"Savings","type":"savings","on_budget":true,"balance":-5000,"transfer_payee_id":"` + transferID + `","deleted":false},
			{"id":"aaaaaaaa-0000-0000-0000-000000000003","name":"Old","type":"cash","closed":true,"deleted":false}],
			"server_knowledge":1}`
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/categories"):
		data = `{"category_groups":[{"id":"ffffffff-0000-0000-0000-000000000001","name":"Everyday","categories":[
			{"id":"` + groceriesID + `","category_group_id":"ffffffff-0000-0000-0000-000000000001","name":"Groceries","budgeted":0,"activity":0,"balance":0},
			{"id":"` + rentID + `","category_group_id":"ffffffff-0000-0000-0000-000000000001","name":"Rent","budgeted":0,"activity":0,"balance":0}]}],
			"server_knowledge":1}`
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/scheduled_transactions"):
		data = `{"scheduled_transactions":[],"server_knowledge":1}`
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/payees"):
		data = `{"payees":[{"id":"` + reweID + `","name":"REWE","categorization":"history"}],"server_knowledge":1}`
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/transactions"):
		data = `{"transactions":[{"id":"t1","date":"2026-11-10","amount":-12500,"amount_formatted":"-12,50 €",
			"cleared":"cleared","approved":false,"account_id":"` + checkingID + `","account_name":"Checking",
			"payee_name":"REWE","category_name":"Split","subtransactions":[
			{"id":"s1","transaction_id":"t1","amount":-10000,"category_name":"Groceries"},
			{"id":"s2","transaction_id":"t1","amount":-2500,"category_name":"Rent"}]}],"server_knowledge":3}`
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/transactions"):
		data = `{"transaction_ids":["t9"],"transaction":{"id":"t9","date":"2026-12-05","amount":-4217,
			"account_name":"Checking","cleared":"uncleared","approved":true,"subtransactions":[]},"server_knowledge":4}`
	case strings.Contains(path, "/scheduled_transactions/"):
		data = `{"scheduled_transaction":{"id":"st1","date_first":"2027-01-01","date_next":"2027-01-01",
			"frequency":"never","amount":-23320,"account_id":"` + checkingID + `","account_name":"Checking",
			"payee_name":"Bank","category_name":"Split","deleted":false,"subtransactions":[
			{"id":"ss1","scheduled_transaction_id":"st1","amount":-6212,"category_id":"` + rentID + `","deleted":false},
			{"id":"ss2","scheduled_transaction_id":"st1","amount":-17108,"transfer_account_id":"` + savingsID + `","deleted":false}]}}`
	case r.Method == http.MethodPatch && strings.Contains(path, "/months/"):
		data = `{"category":{"id":"` + groceriesID + `","name":"Groceries","budgeted":450000},"server_knowledge":5}`
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_, _ = io.WriteString(w, `{"data":`+data+`}`)
}

// run runs the command line against the fake API and returns its output.
func run(t *testing.T, api *fakeAPI, args ...string) (string, error) {
	t.Helper()
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	t.Setenv(envBaseURL, srv.URL+"/v1")
	t.Setenv(envToken, "test-token")
	t.Setenv(envPlan, "")
	if os.Getenv("YNAB_SYNC_CONFIG") == "" {
		t.Setenv("YNAB_SYNC_CONFIG", "")
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	}
	root := Root()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestAccountsList(t *testing.T) {
	api := &fakeAPI{t: t}
	out, err := run(t, api, "accounts", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "100,00 €") || !strings.Contains(out, "-5.00") || strings.Contains(out, "Old") {
		t.Errorf("output:\n%s", out)
	}
	out, err = run(t, api, "accounts", "list", "--all", "-o", "csv")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Old (closed)") || !strings.HasPrefix(out, "name,type,") {
		t.Errorf("csv output:\n%s", out)
	}
}

func TestTransactionsListShowsSplits(t *testing.T) {
	api := &fakeAPI{t: t}
	out, err := run(t, api, "tx", "list", "--account", "check")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"-12,50 €", "cleared, unapproved", "↳ Groceries", "-10.00", "↳ Rent"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	out, err = run(t, api, "tx", "list", "-o", "json", "--all")
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Transactions    []map[string]any `json:"transactions"`
		ServerKnowledge int              `json:"server_knowledge"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.ServerKnowledge != 3 || len(res.Transactions) != 1 {
		t.Errorf("json output %q: %v", out, err)
	}
	// without a since date the API returns only the last year
	if last := api.queries[len(api.queries)-1]; !strings.HasSuffix(last, "/transactions?since_date="+allSince) {
		t.Errorf("--all request = %s", last)
	}
}

func TestTransactionsCreateResolvesNames(t *testing.T) {
	api := &fakeAPI{t: t}
	_, err := run(t, api, "--plan", "house", "tx", "create", "--account", "checking", "--payee", "rewe",
		"--category", "everyday: groceries", "--outflow", "4,217", "--memo", "weekly")
	if err != nil {
		t.Fatal(err)
	}
	if len(api.requests) != 1 || api.requests[0] != "POST /plans/eeeeeeee-0000-0000-0000-000000000001/transactions" {
		t.Fatalf("requests = %v", api.requests)
	}
	tx := api.bodies[0]["transaction"].(map[string]any)
	want := map[string]any{"account_id": checkingID, "payee_id": reweID, "category_id": groceriesID,
		"amount": -4217.0, "memo": "weekly", "date": "2026-12-05", "approved": true}
	for k, v := range want {
		if tx[k] != v {
			t.Errorf("%s = %v; want %v", k, tx[k], v)
		}
	}
}

func TestTransactionsCreateSplitAndTransfer(t *testing.T) {
	api := &fakeAPI{t: t}
	_, err := run(t, api, "tx", "create", "--account", "checking", "--payee", "New Shop",
		"--split", "-10:groceries", "--split", "-2.5:rent::a: memo")
	if err != nil {
		t.Fatal(err)
	}
	tx := api.bodies[0]["transaction"].(map[string]any)
	if id, ok := tx["payee_id"]; tx["amount"] != -12500.0 || tx["payee_name"] != "New Shop" || !ok || id != nil {
		t.Errorf("transaction = %v", tx)
	}
	subs := tx["subtransactions"].([]any)
	if len(subs) != 2 || subs[1].(map[string]any)["memo"] != "a: memo" || subs[1].(map[string]any)["category_id"] != rentID {
		t.Errorf("subtransactions = %v", subs)
	}

	_, err = run(t, api, "tx", "create", "--account", "checking", "--transfer-to", "savings", "--outflow", "20")
	if err != nil {
		t.Fatal(err)
	}
	if tx := api.bodies[1]["transaction"].(map[string]any); tx["payee_id"] != transferID {
		t.Errorf("transfer = %v", tx)
	}

	_, err = run(t, api, "tx", "create", "--account", "checking", "--payee", "New Shop",
		"--split", "-10:rent", "--split", "-5::>savings:to: savings")
	if err != nil {
		t.Fatal(err)
	}
	subs = api.bodies[2]["transaction"].(map[string]any)["subtransactions"].([]any)
	if sub := subs[1].(map[string]any); sub["payee_id"] != transferID || sub["memo"] != "to: savings" || sub["category_id"] != nil {
		t.Errorf("transfer part = %v", sub)
	}
	if _, err := run(t, api, "tx", "create", "--account", "checking", "--split", "-5::>nowhere"); err == nil {
		t.Error("split transfer to an unknown account succeeded")
	}

	_, err = run(t, api, "tx", "create", "--account", "checking", "--outflow", "3", "--split", "3:rent")
	if err == nil || !strings.Contains(err.Error(), "add up to") {
		t.Errorf("mismatched split err = %v", err)
	}
	if _, err := run(t, api, "tx", "create", "--payee", "x", "--amount", "1"); err == nil {
		t.Error("create without --account succeeded")
	}
}

func TestDryRunSendsNothing(t *testing.T) {
	api := &fakeAPI{t: t}
	out, err := run(t, api, "--dry-run", "categories", "assign", "groc", "450", "--month", "2027-01")
	if err == nil || !strings.Contains(err.Error(), "dry run") {
		t.Fatalf("err = %v", err)
	}
	if len(api.requests) != 0 {
		t.Errorf("dry run sent %v", api.requests)
	}
	if !strings.Contains(out, "PATCH ") || !strings.Contains(out, "/months/2027-01-01/categories/"+groceriesID) ||
		!strings.Contains(out, `"budgeted": 450000`) {
		t.Errorf("output:\n%s", out)
	}
}

func TestCategoriesAssign(t *testing.T) {
	api := &fakeAPI{t: t}
	if _, err := run(t, api, "categories", "assign", "groceries", "450"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(api.requests[0], "/months/current/categories/"+groceriesID) {
		t.Errorf("requests = %v", api.requests)
	}
}

func TestJSONRefusesFlags(t *testing.T) {
	api := &fakeAPI{t: t}
	p := filepath.Join(t.TempDir(), "tx.json")
	if err := os.WriteFile(p, []byte(`{"account_id":"a","amount":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := run(t, api, "tx", "create", "--json", p, "--memo", "x")
	if err == nil || !strings.Contains(err.Error(), "--memo") {
		t.Errorf("err = %v", err)
	}
	if _, err := run(t, api, "tx", "create", "--json", p); err != nil {
		t.Errorf("--json alone: %v", err)
	}
}

func TestUnauthorized(t *testing.T) {
	api := &fakeAPI{t: t}
	srv := httptest.NewServer(api)
	defer srv.Close()
	t.Setenv(envBaseURL, srv.URL+"/v1")
	t.Setenv(envToken, "wrong")
	root := Root()
	root.SetOut(io.Discard)
	root.SetArgs([]string{"user"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("err = %v", err)
	}
}

func TestTransactionsListMonthOfCategory(t *testing.T) {
	api := &fakeAPI{t: t}
	if _, err := run(t, api, "tx", "list", "--category", "groceries", "--month", "2026-02"); err != nil {
		t.Fatal(err)
	}
	want := "/categories/" + groceriesID + "/transactions?since_date=2026-02-01&until_date=2026-02-28"
	if last := api.queries[len(api.queries)-1]; !strings.HasSuffix(last, want) {
		t.Errorf("request = %s; want ...%s", last, want)
	}
	if _, err := run(t, api, "tx", "list", "--account", "checking", "--month", "current", "--since", "3d"); err == nil {
		t.Error("--month with --since succeeded")
	}
}

func TestJSONKeepsNull(t *testing.T) {
	api := &fakeAPI{t: t}
	p := filepath.Join(t.TempDir(), "cat.json")
	if err := os.WriteFile(p, []byte(`{"category":{"goal_target":null}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, api, "--dry-run", "categories", "update", "groceries", "--json", p)
	if err == nil || !strings.Contains(out, `"goal_target": null`) {
		t.Errorf("err = %v, output:\n%s", err, out)
	}
	out, err = run(t, api, "--dry-run", "categories", "update", "groceries", "--no-goal")
	if err == nil || !strings.Contains(out, `"goal_target": null`) {
		t.Errorf("--no-goal: err = %v, output:\n%s", err, out)
	}
	out, err = run(t, api, "--dry-run", "tx", "update", "t1", "--flag", "none")
	if err == nil || !strings.Contains(out, `"flag_color": null`) {
		t.Errorf("--flag none: err = %v, output:\n%s", err, out)
	}
}

func TestScheduledCreateFrequency(t *testing.T) {
	api := &fakeAPI{t: t}
	out, err := run(t, api, "--dry-run", "scheduled", "create", "--account", "checking", "--date", "2027-01-15", "--outflow", "5")
	if err == nil || !strings.Contains(err.Error(), "dry run") {
		t.Fatalf("err = %v", err)
	}
	// the API requires a frequency
	if !strings.Contains(out, `"frequency": "never"`) {
		t.Errorf("output:\n%s", out)
	}
}

func TestScheduledUpdateSplit(t *testing.T) {
	api := &fakeAPI{t: t}
	if _, err := run(t, api, "scheduled", "update", "st1", "--date", "2027-01-15", "--memo", "loan"); err != nil {
		t.Fatal(err)
	}
	got := api.bodies[0]["scheduled_transaction"].(map[string]any)
	want := map[string]any{"account_id": checkingID, "date": "2027-01-15", "memo": "loan"}
	if len(got) != len(want) {
		t.Errorf("body = %v, want only %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	for _, flag := range []string{"--outflow=5", "--category=rent"} {
		_, err := run(t, api, "scheduled", "update", "st1", flag)
		if err == nil || !strings.Contains(err.Error(), "split") {
			t.Errorf("%s on a split: err = %v", flag, err)
		}
	}
	if len(api.bodies) != 1 {
		t.Errorf("refused changes were sent: %v", api.requests)
	}
}

func TestImportTransactions(t *testing.T) {
	bookings := []bankcsv.Booking{
		{Date: "2026-11-20", Amount: -4000, Payee: "HOTELWESTFA"},
		{Date: "2026-11-20", Amount: -4000, Payee: "HOTELWESTFA"},
		{Date: "2026-11-16", Amount: -81390, Payee: "Lidl sagt Danke", Memo: "Lidl sagt Danke, Luebbecke"},
		{Date: "2026-11-21", Amount: -4000, Payee: "PICNIC GMBH PI"},
	}
	payees := []ynab.Payee{
		{ID: "p-lidl", Name: "Lidl"},
		{ID: "p-li", Name: "Li"},
		{ID: "p-picnic", Name: "Picnic"},
		{ID: "p-transfer", Name: "HOTELWESTFA", TransferAccountID: new("a")},
	}
	got := importTransactions(csvPrefix, "acc", [][]bankcsv.Booking{bookings, bookings[:2]}, "2026-11-17", false, payees)
	if len(got) != 3 {
		t.Fatalf("got %d transactions, want 3 (one before --since, two in both exports)", len(got))
	}
	hotel := "CSV:-4000:2026-11-20:" + idHash("HOTELWESTFA", "")
	for i, want := range []struct{ importID, payeeID, payeeName string }{
		{hotel + ":1", "", "HOTELWESTFA"},
		{hotel + ":2", "", "HOTELWESTFA"},
		{"CSV:-4000:2026-11-21:" + idHash("PICNIC GMBH PI", "") + ":1", "p-picnic", ""},
	} {
		id, _ := got[i].ImportID.Get()
		payeeID, _ := got[i].PayeeID.Get()
		payeeName, _ := got[i].PayeeName.Get()
		if id != want.importID || payeeID != want.payeeID || payeeName != want.payeeName {
			t.Errorf("transaction %d: import id %q, payee %q/%q; want %+v", i, id, payeeID, payeeName, want)
		}
		if *got[i].Cleared != "cleared" || *got[i].Approved || *got[i].AccountID != "acc" {
			t.Errorf("transaction %d: %+v", i, got[i])
		}
	}
	// A booking keeps its id when another export holds other bookings of
	// the same amount on the same day.
	other := importTransactions(csvPrefix, "acc", [][]bankcsv.Booking{{{Date: "2026-11-20", Amount: -4000, Payee: "Other"}, bookings[0]}}, "", false, nil)
	if a, b := other[1].ImportID, got[0].ImportID; a != b {
		t.Errorf("import id depends on other bookings: %v, %v", a, b)
	}
	for _, tx := range append(got, other...) {
		if id, _ := tx.ImportID.Get(); len(id) > 36 {
			t.Errorf("import id %q longer than the API allows", id)
		}
	}
	long := strings.Repeat("x", 600)
	twins := importTransactions(csvPrefix, "acc", [][]bankcsv.Booking{
		{{Date: "2026-11-20", Amount: -1, Payee: "P", Memo: long + "a"}},
		{{Date: "2026-11-20", Amount: -1, Payee: "P", Memo: long + "b"}}}, "", false, nil)
	if len(twins) != 2 {
		t.Errorf("bookings that differ after the memo limit: %d imported, want 2", len(twins))
	}
	if memo, _ := twins[0].Memo.Get(); len(memo) != maxMemo {
		t.Errorf("memo of %d characters sent", len(memo))
	}
	if p := knownPayee("Lidl sagt Danke", payees); p == nil || p.ID != "p-lidl" {
		t.Errorf("knownPayee(Lidl sagt Danke) = %v, want the longest match", p)
	}
	if p := knownPayee("Lidlsagt", payees); p != nil {
		t.Errorf("knownPayee matched inside a word: %v", p)
	}
}

func TestImportCSVDryRun(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/card.csv"
	data := "Belegdatum;Eingangstag;Verwendungszweck;Fremdwährung;Betrag;Kurs;Betrag;Währung\n" +
		"3.12.2026;4.12.2026;REWE Markt, Berlin;EUR;-12,5;1,00000;-12,5;EUR\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	api := &fakeAPI{t: t}
	out, err := run(t, api, "--dry-run", "tx", "import-csv", "--account", "checking", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{`"import_id": "CSV:-12500:2026-12-03:` + idHash("REWE Markt", "REWE Markt, Berlin") + `:1"`, `"payee_id": "` + reweID + `"`, `"approved": false`} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %s:\n%s", want, out)
		}
	}
	if len(api.requests) != 0 {
		t.Errorf("dry run sent %v", api.requests)
	}
}

func idHash(payee, memo string) string {
	sum := sha256.Sum256([]byte(payee + "\x00" + memo))
	return hex.EncodeToString(sum[:3])
}

func TestImportSummary(t *testing.T) {
	sent := []ynab.SaveTransaction{{ImportID: ynab.Value("CSV:a")}, {ImportID: ynab.Value("CSV:b")}}
	got := []ynab.TransactionDetail{
		{TransactionSummary: ynab.TransactionSummary{ID: "user", MatchedTransactionID: new("imp-a")}},
		{TransactionSummary: ynab.TransactionSummary{ID: "imp-a", ImportID: new("CSV:a"), MatchedTransactionID: new("user")}},
		{TransactionSummary: ynab.TransactionSummary{ID: "imp-b", ImportID: new("CSV:b")}},
	}
	imported, matched, shown := importSummary(sent, got)
	if imported != 2 || matched != 1 || len(shown) != 2 || shown[0].ID != "user" || shown[1].ID != "imp-b" {
		t.Errorf("imported %d, matched %d, shown %+v", imported, matched, shown)
	}
}

func TestUnimported(t *testing.T) {
	tx := func(date string, amount int64) ynab.SaveTransaction {
		return ynab.SaveTransaction{Date: new(date), Amount: new(amount), ImportID: ynab.Value("FTS:" + date)}
	}
	existing := func(date string, amount int64, importID *string, deleted bool) ynab.TransactionDetail {
		return ynab.TransactionDetail{TransactionSummary: ynab.TransactionSummary{
			Date: date, Amount: amount, ImportID: importID, Deleted: deleted}}
	}
	txs := []ynab.SaveTransaction{
		tx("2026-12-01", -4000), // imported two days later: in YNAB
		tx("2026-12-01", -4000), // its twin: new
		tx("2026-12-02", -1000), // only a hand-entered one: new, for YNAB to match
		tx("2026-12-03", -2000), // only a deleted import: new
		tx("2026-12-04", -3000), // imported ten days later: too far apart
		tx("2026-12-05", -5000), // CSV import on the same day
	}
	got := unimported(txs, []ynab.TransactionDetail{
		existing("2026-12-03", -4000, new("YNAB:-4000:2026-12-03:1"), false),
		existing("2026-12-02", -1000, nil, false),
		existing("2026-12-03", -2000, new("CSV:x"), true),
		existing("2026-12-14", -3000, new("CSV:y"), false),
		existing("2026-12-05", -5000, new("CSV:z"), false),
	}, 5, syncPrefix)
	var dates []string
	for _, g := range got {
		dates = append(dates, *g.Date)
	}
	if want := []string{"2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04"}; strings.Join(dates, " ") != strings.Join(want, " ") {
		t.Errorf("unimported = %v, want %v", dates, want)
	}
	// A new twin dated before an earlier synced booking must not take its
	// place: the synced one is known by its id.
	synced := tx("2026-12-10", -700)
	synced.ImportID = ynab.Value("FTS:synced")
	twin := tx("2026-12-09", -700)
	got = unimported([]ynab.SaveTransaction{twin, synced},
		[]ynab.TransactionDetail{existing("2026-12-10", -700, new("FTS:synced"), false)}, 5, syncPrefix)
	if len(got) != 1 || *got[0].Date != "2026-12-09" {
		t.Errorf("unimported = %+v, want the new twin", got)
	}
	// An earlier sync of another booking, before the dates fetched, is not
	// this one.
	got = unimported([]ynab.SaveTransaction{tx("2026-12-03", -900)},
		[]ynab.TransactionDetail{existing("2026-12-01", -900, new("FTS:-900:2026-12-01:abc:1"), false)}, 5, syncPrefix)
	if len(got) != 1 {
		t.Errorf("unimported = %+v, want the new booking", got)
	}
	// Overlapping windows: the 4th takes the 1st, so the 9th can take the 5th.
	got = unimported([]ynab.SaveTransaction{tx("2026-12-09", -800), tx("2026-12-04", -800)},
		[]ynab.TransactionDetail{existing("2026-12-05", -800, new("CSV:a"), false),
			existing("2026-12-01", -800, new("CSV:b"), false)}, 5, syncPrefix)
	if len(got) != 0 {
		t.Errorf("unimported = %+v, want none", got)
	}
	if gap := dayGap("2026-03-28", "2026-03-30"); gap != 2 {
		t.Errorf("dayGap across the change to summer time = %d", gap)
	}
	if d := addDays("2026-12-03", -5); d != "2026-11-28" {
		t.Errorf("addDays = %s", d)
	}
}

func TestSyncInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bookings.json")
	data := `{"since":"2026-11-20","until":"2026-12-05","accounts":[
		{"id":"DE00","kind":"giro","name":"Giro","ynab_account":"checking","bookings":[
			{"date":"2026-12-02","amount":-12500,"payee":"REWE Markt","memo":"REWE Markt, Berlin","reference":"R1"},
			{"date":"2026-11-19","amount":-100,"payee":"Old","memo":""}]},
		{"id":"5415","kind":"card","name":"Card","ynab_account":null,"bookings":[
			{"date":"2026-12-02","amount":-1,"payee":"X","memo":""}]}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	api := &fakeAPI{t: t}
	out, err := run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{`"payee_id": "` + reweID + `"`, `"cleared": "cleared"`, `"amount": -12500`} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, `"import_id"`) {
		t.Errorf("mode rules sent an import id:\n%s", out)
	}
	for _, unwanted := range []string{"2026-11-19", `"amount": -1,`} {
		if strings.Contains(out, unwanted) {
			t.Errorf("dry run holds %s, before --since or of an unmapped account:\n%s", unwanted, out)
		}
	}
	if !strings.Contains(strings.Join(api.queries, " "), "since_date=2026-10-06") {
		t.Errorf("existing transactions not read from 45 days before --since: %v", api.queries)
	}
}

func TestSyncFetcherMissing(t *testing.T) {
	_, err := run(t, &fakeAPI{t: t}, "tx", "sync", "--fetcher", filepath.Join(t.TempDir(), "none"))
	if err == nil || !strings.Contains(err.Error(), "uv tool install") {
		t.Errorf("err = %v", err)
	}
}

func TestSyncFetcherFails(t *testing.T) {
	dir := t.TempDir()
	fetcher := filepath.Join(dir, "fetcher")
	script := "#!/bin/sh\necho '{\"since\":\"2026-11-05\",\"accounts\":[]}'\nexit 1\n"
	if err := os.WriteFile(fetcher, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := run(t, &fakeAPI{t: t}, "tx", "sync", "--fetcher", fetcher)
	if err == nil || !strings.Contains(err.Error(), "exit status 1") {
		t.Errorf("err = %v, want the failure of the fetcher", err)
	}
}

func TestPassNegativeNumbers(t *testing.T) {
	root := Root()
	for _, c := range []struct{ in, want []string }{
		{[]string{"categories", "assign", "Lily", "-1259.57"}, []string{"categories", "assign", "--", "Lily", "-1259.57"}},
		{[]string{"-p", "Plan", "categories", "assign", "Lily", "-5", "--month", "next"},
			[]string{"-p", "Plan", "categories", "assign", "--month", "next", "--", "Lily", "-5"}},
		{[]string{"tx", "create", "--amount", "-12.50", "--account", "Konto"}, nil},
		{[]string{"categories", "assign", "--", "Lily", "-5"}, nil},
		{[]string{"categories", "assign", "Lily", "5"}, nil},
	} {
		want := c.want
		if want == nil {
			want = c.in
		}
		if got := passNegativeNumbers(root, c.in); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%q = %q, want %q", c.in, got, want)
		}
	}
	api := &fakeAPI{t: t}
	out, _ := run(t, api, passNegativeNumbers(Root(), []string{"--dry-run", "categories", "assign", "groc", "-4,50"})...)
	if !strings.Contains(out, `"budgeted": -4500`) {
		t.Errorf("output:\n%s", out)
	}
}

// TestSyncPlain: mode plain imports the bookings with import ids and the
// bank's payee names, leaves reservations out, starts after the newest
// booking YNAB holds from elsewhere, and changes nothing else.
func TestSyncPlain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bookings.json")
	data := `{"since":"2026-11-20","until":"2026-12-05","accounts":[
		{"id":"DE00","kind":"giro","name":"Giro","ynab_account":"checking","bookings":[
			{"date":"2026-12-02","amount":-12500,"payee":"REWE Markt","memo":"REWE Markt, Berlin"},
			{"date":"2026-11-28","amount":-3000,"payee":"Old","memo":""},
			{"date":"2026-12-03","amount":-700,"payee":"Baecker","memo":"","reserved":true}]}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "mode: plain\n"))
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	api := &fakeAPI{t: t, extra: func(method, path string) (string, bool) {
		if method == "GET" && strings.HasSuffix(path, "/accounts/"+checkingID+"/transactions") {
			// imported by YNAB's bank link up to 29 November
			return `{"transactions":[{"id":"y","date":"2026-11-29","amount":-3000,"cleared":"cleared",
				"import_id":"YNAB:-3000:2026-11-29:1","subtransactions":[]}],"server_knowledge":1}`, true
		}
		return "", false
	}}
	out, err := run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	for _, want := range []string{`"import_id": "FTS:-12500:2026-12-02:` + idHash("REWE Markt", "REWE Markt, Berlin") + `:1"`,
		`"payee_name": "REWE Markt"`, "POST "} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %s:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{`"payee_id"`, `"category_id"`, "-3000", "-700", "PATCH ", "PUT ", "DELETE "} {
		if strings.Contains(out, unwanted) {
			t.Errorf("dry run holds %s:\n%s", unwanted, out)
		}
	}
	// Settings of mode rules do not go with mode plain.
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "mode: plain\nmatch_days: 3\n"))
	if _, err := run(t, api, "--dry-run", "tx", "sync", "--input", path); err == nil || !strings.Contains(err.Error(), "match_days") {
		t.Errorf("err = %v", err)
	}
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "mode: plain\naccounts:\n  Checking:\n    mode: rules\n    planned:\n      tolerance: 5\n"))
	if _, err := run(t, api, "--dry-run", "tx", "sync", "--input", path); !errors.Is(err, ynab.ErrDryRun) {
		t.Errorf("an account by rules: err = %v", err)
	}
}

// TestSyncDropsScheduledCopies: an occurrence a booking was entered from,
// which YNAB entered on its own as well, goes again: the side still
// uncleared, not one the bank booked.
func TestSyncDropsScheduledCopies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bookings.json")
	data := `{"since":"2026-11-20","until":"2026-12-05","accounts":[
		{"id":"DE00","kind":"giro","name":"Giro","ynab_account":"checking","bookings":[
			{"date":"2026-12-02","amount":-12500,"payee":"REWE Markt","memo":"REWE Markt, Berlin"}]}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "mode: rules\n"))
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	dir := filepath.Join(state, appName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	entered := `[{"id":"sched","date":"2026-12-01","until":"2999-01-01"}]`
	if err := os.WriteFile(filepath.Join(dir, "sync-entered-"+checkingID+".json"), []byte(entered), 0o600); err != nil {
		t.Fatal(err)
	}
	api := &fakeAPI{t: t, extra: func(method, path string) (string, bool) {
		switch {
		case method == "GET" && strings.HasSuffix(path, "/transactions/sched_2026-12-01"):
			return `{"transaction":{"id":"sched_2026-12-01","date":"2026-12-01","amount":-50000,"cleared":"cleared",
				"account_id":"` + checkingID + `","subtransactions":[]}}`, true
		case method == "GET" && strings.HasSuffix(path, "/transactions/sched_t_2026-12-01"):
			return `{"transaction":{"id":"sched_t_2026-12-01","date":"2026-12-01","amount":50000,"cleared":"uncleared",
				"account_id":"` + savingsID + `","subtransactions":[]}}`, true
		}
		return "", false
	}}
	out, err := run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if !strings.Contains(out, "DELETE ") || !strings.Contains(out, "/transactions/sched_t_2026-12-01") {
		t.Errorf("the uncleared copy is not deleted:\n%s", out)
	}
	if strings.Contains(out, "/transactions/sched_2026-12-01\n") {
		t.Errorf("the booked side is deleted:\n%s", out)
	}
	// A copy whose other side the bank booked stays: deleting it would
	// delete that side too.
	api.extra = func(method, path string) (string, bool) {
		switch {
		case method == "GET" && strings.HasSuffix(path, "/transactions/sched_t_2026-12-01"):
			return `{"transaction":{"id":"sched_t_2026-12-01","date":"2026-12-01","amount":50000,"cleared":"uncleared",
				"account_id":"` + savingsID + `","transfer_account_id":"` + checkingID + `",
				"transfer_transaction_id":"sched_2026-12-01","subtransactions":[]}}`, true
		case method == "GET" && strings.HasSuffix(path, "/transactions/sched_2026-12-01"):
			return `{"transaction":{"id":"sched_2026-12-01","date":"2026-12-01","amount":-50000,"cleared":"cleared",
				"account_id":"` + checkingID + `","subtransactions":[]}}`, true
		}
		return "", false
	}
	out, err = run(t, api, "--dry-run", "tx", "sync", "--input", path)
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if strings.Contains(out, "DELETE ") {
		t.Errorf("a copy with its other side booked is deleted:\n%s", out)
	}
}

// TestSyncClearsGuessedCategory: a booking far off the payee's amounts is
// entered without a category, and the one YNAB gives it anyway goes again,
// for a reservation too.
func TestSyncClearsGuessedCategory(t *testing.T) {
	for _, reserved := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "bookings.json")
		data := `{"since":"2026-11-20","until":"2026-12-05","accounts":[
			{"id":"DE00","kind":"giro","name":"Giro","ynab_account":"checking","bookings":[
				{"date":"2026-12-02","amount":100000,"payee":"PayPal","memo":"INSTANT TRANSFER","reserved":` + strconv.FormatBool(reserved) + `}]}]}`
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "mode: rules\n"))
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		memo := "INSTANT TRANSFER"
		if reserved {
			memo = "Vorgemerkt: " + memo
		}
		api := &fakeAPI{t: t, extra: func(method, path string) (string, bool) {
			switch {
			case method == "GET" && strings.HasSuffix(path, "/accounts/"+checkingID+"/transactions"):
				return `{"transactions":[{"id":"ink","date":"2026-11-28","amount":-6990,"cleared":"cleared","account_id":"` + checkingID + `",
					"import_id":"YNAB:-6990:2026-11-28:1","payee_name":"PayPal (Europe)","category_id":"` + rentID + `","subtransactions":[]}],"server_knowledge":1}`, true
			case method == "POST" && strings.HasSuffix(path, "/transactions"):
				return `{"transaction_ids":["new"],"transactions":[{"id":"new","date":"2026-12-02","amount":100000,"cleared":"cleared",
					"account_id":"` + checkingID + `","payee_name":"PayPal","memo":"` + memo + `","category_id":"` + rentID + `","subtransactions":[]}],"server_knowledge":2}`, true
			case method == "PUT" && strings.HasSuffix(path, "/transactions/new"):
				return `{"transaction":{"id":"new","date":"2026-12-02","amount":100000,"cleared":"cleared","account_id":"` + checkingID + `","subtransactions":[]}}`, true
			}
			return "", false
		}}
		out, err := run(t, api, "tx", "sync", "--input", path)
		if err != nil {
			t.Fatalf("reserved %v: err = %v\n%s", reserved, err, out)
		}
		if len(api.requests) != 2 || !strings.HasPrefix(api.requests[0], "POST ") || !strings.HasSuffix(api.requests[1], "/transactions/new") {
			t.Fatalf("reserved %v: requests = %v", reserved, api.requests)
		}
		sent := api.bodies[0]["transactions"].([]any)[0].(map[string]any)
		put := api.bodies[1]["transaction"].(map[string]any)
		for what, body := range map[string]map[string]any{"entered": sent, "changed": put} {
			if cat, ok := body["category_id"]; !ok || cat != nil {
				t.Errorf("reserved %v: %s with category %v, %v", reserved, what, cat, ok)
			}
		}
	}
}

// TestSyncPayPalShop: a PayPal purchase at another shop does not book the
// schedule of a payee earlier paid with PayPal; one at its shop does, and so
// does one planned as a payment to PayPal.
func TestSyncPayPalShop(t *testing.T) {
	for _, c := range []struct {
		shop, scheduled string
		booksSchedule   bool
	}{
		{"Nintendo", "HP Ink", false},
		{"HP Deutschland GmbH", "HP Ink", true},
		{"Picnic GmbH", "PayPal", true},
	} {
		path := filepath.Join(t.TempDir(), "bookings.json")
		data := `{"since":"2026-11-20","until":"2026-12-24","accounts":[
			{"id":"DE00","kind":"giro","name":"Giro","ynab_account":"checking","bookings":[
				{"date":"2026-12-22","amount":-7190,"payee":"PayPal (Europe) S.a r.l.","memo":"1055 . ` + c.shop + `, Ihr Einkauf bei ` + c.shop + `"}]}]}`
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "mode: rules\npayees:\n  services:\n    - bank_name: '^paypal\\b'\n      shop: 'Ihr Einkauf bei (.+)'\n"))
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		earlier := func(id, bank string) string {
			return `{"id":"` + id + `","date":"2026-11-25","amount":-6990,"cleared":"cleared","account_id":"` + checkingID + `",
				"import_id":"YNAB:-6990:2026-11-25:` + id + `","payee_name":"HP Ink","import_payee_name_original":"` + bank + `","category_id":"` + rentID + `","subtransactions":[]}`
		}
		api := &fakeAPI{t: t, extra: func(method, path string) (string, bool) {
			switch {
			case method == "GET" && strings.HasSuffix(path, "/accounts/"+checkingID+"/transactions"):
				return `{"transactions":[` + earlier("1", "PayPal (Europe) S.a r.l.") + `,` + earlier("2", "HP Deutschland GmbH") + `],"server_knowledge":1}`, true
			case method == "GET" && strings.HasSuffix(path, "/scheduled_transactions"):
				return `{"scheduled_transactions":[{"id":"sched","date_first":"2026-12-25","date_next":"2026-12-25","frequency":"monthly","amount":-6990,
					"account_id":"` + checkingID + `","payee_id":"p","payee_name":"` + c.scheduled + `","category_id":"` + rentID + `","subtransactions":[]}],"server_knowledge":1}`, true
			}
			return "", false
		}}
		out, err := run(t, api, "--dry-run", "tx", "sync", "--input", path)
		if !errors.Is(err, ynab.ErrDryRun) {
			t.Fatalf("%s: err = %v\n%s", c.shop, err, out)
		}
		if got := strings.Contains(out, "/scheduled_transactions/sched"); got != c.booksSchedule {
			t.Errorf("%s, planned %s: schedule booked %v\n%s", c.shop, c.scheduled, got, out)
		}
		if c.booksSchedule {
			continue
		}
		if !strings.Contains(out, `"payee_name": "`+c.shop+`"`) {
			t.Errorf("%s: not entered to the shop:\n%s", c.shop, out)
		}
		// Configured aliases: the shop's goes before PayPal's.
		for _, a := range []struct{ aliases, want string }{
			{"    Online: [\"^PayPal\"]\n", "Online"},
			{"    Online: [\"^PayPal\"]\n    Games: [\"^" + c.shop + "\"]\n", "Games"},
		} {
			for _, reserved := range []bool{false, true} {
				if err := os.WriteFile(path, []byte(strings.Replace(data, `"amount":-7190,`, `"amount":-7190,"reserved":`+strconv.FormatBool(reserved)+`,`, 1)), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "mode: rules\npayees:\n  services:\n    - bank_name: '^paypal\\b'\n      shop: 'Ihr Einkauf bei (.+)'\n  aliases:\n"+a.aliases))
				out, err := run(t, api, "--dry-run", "tx", "sync", "--input", path)
				if !errors.Is(err, ynab.ErrDryRun) {
					t.Fatalf("err = %v\n%s", err, out)
				}
				if !strings.Contains(out, `"payee_name": "`+a.want+`"`) {
					t.Errorf("reserved %v: not entered to %s:\n%s", reserved, a.want, out)
				}
			}
		}
	}
}

// TestSyncPurpose: a planned transaction keeps its memo once booked, followed
// by the purpose of the bank, whether it is open or comes from a schedule.
func TestSyncPurpose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bookings.json")
	data := `{"since":"2026-11-20","until":"2026-12-05","accounts":[
		{"id":"DE00","kind":"giro","name":"Giro","ynab_account":"checking","bookings":[
			{"date":"2026-12-02","amount":-50000,"payee":"Stadtwerke","memo":"Abschlag 4711"}]}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, scheduled := range []bool{false, true} {
		for _, purpose := range []bool{true, false} {
			t.Setenv("YNAB_SYNC_CONFIG", writeConfig(t, "mode: rules\nmemo:\n  purpose: "+strconv.FormatBool(purpose)+"\n"))
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			api := &fakeAPI{t: t, extra: func(method, path string) (string, bool) {
				common := `"amount":-50000,"account_id":"` + checkingID + `","payee_id":"p","payee_name":"Stadtwerke","category_id":"` + rentID + `","memo":"Strom","subtransactions":[]}`
				switch {
				case method == "GET" && strings.HasSuffix(path, "/accounts/"+checkingID+"/transactions"):
					if scheduled {
						return `{"transactions":[],"server_knowledge":1}`, true
					}
					return `{"transactions":[{"id":"open","date":"2026-12-01","cleared":"uncleared",` + common + `],"server_knowledge":1}`, true
				case method == "GET" && strings.HasSuffix(path, "/scheduled_transactions"):
					if !scheduled {
						return `{"scheduled_transactions":[],"server_knowledge":1}`, true
					}
					return `{"scheduled_transactions":[{"id":"sched","date_first":"2026-12-03","date_next":"2026-12-03","frequency":"monthly",` + common + `],"server_knowledge":1}`, true
				}
				return "", false
			}}
			out, err := run(t, api, "--dry-run", "tx", "sync", "--input", path)
			if !errors.Is(err, ynab.ErrDryRun) {
				t.Fatalf("err = %v\n%s", err, out)
			}
			if got := strings.Contains(out, `"memo": "Strom; Abschlag 4711"`); got != purpose {
				t.Errorf("scheduled %v, purpose %v: added %v\n%s", scheduled, purpose, got, out)
			}
			if strings.Contains(out, `"memo": "Abschlag 4711"`) {
				t.Errorf("scheduled %v, purpose %v: entered as new\n%s", scheduled, purpose, out)
			}
		}
	}
}
