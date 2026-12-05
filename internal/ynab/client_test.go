package ynab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// recorder is a fake API that answers with a fixed body and records the
// request it got.
type recorder struct {
	status int
	body   string

	method, path, query, auth, contentType string
	request                                []byte
}

func (r *recorder) serve(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.method, r.path, r.query = req.Method, req.URL.EscapedPath(), req.URL.RawQuery
		r.auth, r.contentType = req.Header.Get("Authorization"), req.Header.Get("Content-Type")
		r.request, _ = io.ReadAll(req.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(r.status)
		_, _ = io.WriteString(w, r.body)
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL + "/v1", Token: "secret-token"}
}

func TestGetAccountsDecodesEnvelope(t *testing.T) {
	r := &recorder{status: 200, body: `{"data":{"accounts":[{"id":"a1","name":"Checking","type":"checking",
		"balance":12340,"balance_formatted":"12,34 €","note":null,"debt_interest_rates":{"2026-01-01":3500}}],
		"server_knowledge":7}}`}
	c := r.serve(t)
	res, err := c.GetAccounts(context.Background(), "last-used", 5)
	if err != nil {
		t.Fatal(err)
	}
	if r.method != "GET" || r.path != "/v1/plans/last-used/accounts" || r.query != "last_knowledge_of_server=5" {
		t.Errorf("request = %s %s?%s", r.method, r.path, r.query)
	}
	if r.auth != "Bearer secret-token" {
		t.Errorf("Authorization = %q", r.auth)
	}
	if res.ServerKnowledge != 7 || len(res.Accounts) != 1 {
		t.Fatalf("result = %+v", res)
	}
	acc := res.Accounts[0]
	if acc.Name != "Checking" || acc.Balance != 12340 || acc.BalanceFormatted != "12,34 €" ||
		acc.Note != nil || acc.DebtInterestRates["2026-01-01"] != 3500 {
		t.Errorf("account = %+v", acc)
	}
}

func TestPathSegmentsAreEscaped(t *testing.T) {
	r := &recorder{status: 200, body: `{"data":{"transaction":{"id":"x"},"server_knowledge":1}}`}
	c := r.serve(t)
	if _, err := c.GetTransaction(context.Background(), "plan", "a/../b"); err != nil {
		t.Fatal(err)
	}
	if r.path != "/v1/plans/plan/transactions/a%2F..%2Fb" {
		t.Errorf("path = %q", r.path)
	}
}

func TestTransactionFilterQuery(t *testing.T) {
	r := &recorder{status: 200, body: `{"data":{"transactions":[],"server_knowledge":1}}`}
	c := r.serve(t)
	_, err := c.GetTransactionsByAccount(context.Background(), "p", "acc",
		TransactionFilter{SinceDate: "2026-01-01", UntilDate: "2026-01-31", Type: "unapproved"})
	if err != nil {
		t.Fatal(err)
	}
	if r.path != "/v1/plans/p/accounts/acc/transactions" ||
		r.query != "since_date=2026-01-01&type=unapproved&until_date=2026-01-31" {
		t.Errorf("request = %s?%s", r.path, r.query)
	}
}

func TestCreateTransactionSendsBody(t *testing.T) {
	r := &recorder{status: 201, body: `{"data":{"transaction_ids":["t1"],"transaction":{"id":"t1","amount":-1000,
		"account_name":"Checking","subtransactions":[]},"server_knowledge":2}}`}
	c := r.serve(t)
	res, err := c.CreateTransactions(context.Background(), "p", PostTransactionsWrapper{
		Transaction: &SaveTransaction{AccountID: new("acc"), Amount: new(int64(-1000)),
			CategoryID: Null[string](), Memo: Value("")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.method != "POST" || r.contentType != "application/json" {
		t.Errorf("request = %s, Content-Type %q", r.method, r.contentType)
	}
	want := `{"transaction":{"account_id":"acc","amount":-1000,"category_id":null,"memo":""}}`
	if string(r.request) != want {
		t.Errorf("body = %s; want %s", r.request, want)
	}
	if res.Transaction == nil || res.Transaction.ID != "t1" || res.Transaction.AccountName != "Checking" {
		t.Errorf("result = %+v", res)
	}
}

func TestAPIError(t *testing.T) {
	r := &recorder{status: 404, body: `{"error":{"id":"404.2","name":"resource_not_found","detail":"Resource not found"}}`}
	c := r.serve(t)
	_, err := c.GetAccount(context.Background(), "p", "missing")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.ID != "404.2" || !IsNotFound(err) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "Resource not found") || strings.Contains(err.Error(), "secret-token") {
		t.Errorf("message = %q", err)
	}

	r.status, r.body = 401, `not json`
	_, err = c.GetUser(context.Background())
	if !errors.As(err, &apiErr) || apiErr.Status != 401 || !strings.Contains(err.Error(), "access token") {
		t.Errorf("err = %v", err)
	}
}

func TestDryRunSendsOnlyReads(t *testing.T) {
	r := &recorder{status: 200, body: `{"data":{"user":{"id":"u1"}}}`}
	c := r.serve(t)
	var out bytes.Buffer
	c.DryRun = &out
	if _, err := c.GetUser(context.Background()); err != nil {
		t.Fatalf("GET under dry run: %v", err)
	}
	r.method = ""
	_, err := c.UpdateMonthCategory(context.Background(), "p", "2026-12-01", "cat",
		MonthCategoryWrapper{Category: SaveMonthCategory{Budgeted: 5000}})
	if !errors.Is(err, ErrDryRun) {
		t.Fatalf("err = %v", err)
	}
	if r.method != "" {
		t.Errorf("dry run sent %s", r.method)
	}
	got := out.String()
	if !strings.HasPrefix(got, "PATCH "+c.BaseURL+"/plans/p/months/2026-12-01/categories/cat\n") ||
		!strings.Contains(got, `"budgeted": 5000`) {
		t.Errorf("dry run output = %q", got)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(got[strings.Index(got, "\n")+1:]), &body); err != nil {
		t.Errorf("dry run body is no JSON: %v", err)
	}
}

func TestNullableKeepsNullApartFromAbsent(t *testing.T) {
	var c SaveCategory
	if err := json.Unmarshal([]byte(`{"goal_target":null,"note":"x"}`), &c); err != nil {
		t.Fatal(err)
	}
	if !c.GoalTarget.IsNull() || c.Name.IsZero() == false {
		t.Errorf("decoded = %+v", c)
	}
	if note, ok := c.Note.Get(); !ok || note != "x" {
		t.Errorf("note = %q, %v", note, ok)
	}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"note":"x","goal_target":null}` {
		t.Errorf("encoded = %s", data)
	}
	if got := FromPtr[string](nil); !got.IsNull() {
		t.Errorf("FromPtr(nil) = %+v", got)
	}
}
