package cli

import (
	"bytes"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/mittwald/cli-kit/secret"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

func aqLine(fields ...string) string { return aqStart + strings.Join(fields, aqSep) + aqEnd }

func TestParseAqbanking(t *testing.T) {
	accs, err := parseAqAccounts([]byte("       \tBankcode\tAccountnumber\n" +
		aqLine("ACC", "7", "bank", "DE12 1001 0010 0000 0000 01", "1", "Girokonto", "Max", "10010010") + "\n" +
		aqLine("ACC", "8", "creditcard", "", "5232 XXXX 9649", "Mastercard", "Max", "10010010") + "\n"))
	if err != nil || len(accs) != 2 || accs[0].ID() != "DE12100100100000000001" || accs[0].Kind() != "giro" ||
		accs[1].ID() != "5232XXXX9649" || accs[1].Kind() != "card" {
		t.Fatalf("accounts = %+v", accs)
	}
	s := aqbankingSettings{Accounts: map[string]string{"de12 1001 0010 0000 0000 01": "Konto", "5232XXXX9649": "Mastercard"}}
	if got := s.ynabAccount(accs[0]); got != "Konto" {
		t.Errorf("giro maps to %q", got)
	}
	if got := s.ynabAccount(accs[1]); got != "Mastercard" {
		t.Errorf("card maps to %q", got)
	}

	txs, err := parseAqTransactions([]byte(
		aqLine("TX", "7", "DE12100100100000000001", "1", "02.12.2026", "-12.50", "REWE\nMarkt", "REWE SAGT\nDANKE  1234", "Lastschrift", "") + "\n" +
			aqLine("TX", "8", "", "5232XXXX9649", "03.12.2026", "-4.99", "", "Kreditkartenumsatz\n40476 DXsseldorf, 00\nDEU\nPAYPAL *PICNIC GMBH PI", "", "PAYPAL *PICNIC GMBH PI") + "\n" +
			aqLine("TX", "8", "", "5232XXXX9649", "04.12.2026", "-3.86", "", "Vorgemerkt 323120000 Luebbecke DEU Lidl sagt Danke", "", "") + "\n" +
			aqLine("TX", "7", "DE12100100100000000001", "1", "04.12.2026", "1500.00", "", "Gehalt Dezember", "Gutschrift", "") + "\n"))
	if err != nil || len(txs) != 4 {
		t.Fatalf("transactions = %+v, %v", txs, err)
	}
	if _, err := parseAqTransactions([]byte(aqLine("TX", "7", "too few"))); err == nil {
		t.Error("a record with too few fields accepted")
	}
	if _, err := parseAqTransactions([]byte(aqStart + "TX" + aqSep + "no end")); err == nil {
		t.Error("a record without its end accepted")
	}
	if got := aqAnswered([]byte("accountInfoList {\n  accountInfo {\n    int  accountId=\"7\"\n    transactionList {\n      transaction {\n        uniqueAccountId=\"8\"\n")); !got["7"] || got["8"] {
		t.Errorf("answered = %v", got)
	}
	q := &aqbanking{s: s}
	f, err := q.assemble(accs, txs, "2026-12-01", "2026-12-05")
	if err != nil {
		t.Fatal(err)
	}
	giro, card := f.Accounts[0], f.Accounts[1]
	if giro.YNABAccount != "Konto" || len(giro.Bookings) != 2 || card.YNABAccount != "Mastercard" || len(card.Bookings) != 2 {
		t.Fatalf("fetched = %+v", f)
	}
	if b := giro.Bookings[0]; b.Date != "2026-12-02" || b.Amount != -12500 || b.Payee != "REWE Markt" || b.Memo != "REWE SAGT DANKE 1234" {
		t.Errorf("giro booking = %+v", b)
	}
	if b := giro.Bookings[1]; b.Payee != "Gutschrift" || b.Amount != 1500000 {
		t.Errorf("booking without remote name = %+v", b)
	}
	if b := card.Bookings[0]; b.Payee != "PICNIC GMBH PI" || b.Amount != -4990 ||
		b.Memo != "PAYPAL *PICNIC GMBH PI, 40476 DXsseldorf, 00, DEU" || b.Reserved {
		t.Errorf("card booking = %+v", b)
	}
	if b := card.Bookings[1]; !b.Reserved || b.Amount != -3860 || b.Memo != "323120000 Luebbecke DEU Lidl sagt Danke" {
		t.Errorf("reserved card booking = %+v", b)
	}
	if _, err := q.assemble(accs, []aqTransaction{{AccountID: "99", IBAN: "DE99", Date: "01.12.2026", Value: "1"}}, "2026-12-01", ""); err == nil {
		t.Error("booking of an unknown account accepted")
	}
	if _, err := q.assemble(accs, []aqTransaction{{AccountID: "7", Date: "2026-12-01", Value: "1"}}, "2026-12-01", ""); err == nil {
		t.Error("bad date accepted")
	}
}

func TestAqbankingRequests(t *testing.T) {
	dir := t.TempDir()
	tool := filepath.Join(dir, "aqhbci-tool4")
	script := "#!/bin/sh\necho 'User 0: Bank: de/100/a User Id: a Customer Id: a Unique Id: 1'\n" +
		"echo 'User 1: Bank: de/200 User Id: b Customer Id: b Unique Id: 2'\necho 'User 2: Bank: de/200 User Id: c Customer Id: c Unique Id: 3'\n"
	if err := os.WriteFile(tool, []byte(strings.ReplaceAll(script, "de/100/a", "de/100")), 0o700); err != nil {
		t.Fatal(err)
	}
	accs := []aqAccount{{UniqueID: "1", IBAN: "DE01", BankCode: "100"}, {UniqueID: "2", IBAN: "DE02", BankCode: "200"},
		{UniqueID: "3", IBAN: "DE03", BankCode: "100"}, {UniqueID: "4", IBAN: "DE04", BankCode: "200"},
		{UniqueID: "5", IBAN: "DE05", BankCode: "300"}}
	q := &aqbanking{s: aqbankingSettings{Command: filepath.Join(dir, "aqbanking-cli"),
		Accounts: map[string]string{"DE03": "A", "DE01": "B", "DE02": "C"}}}
	var got []string
	for _, r := range q.requests(t.Context(), accs) {
		ids := []string{}
		for _, a := range r.accounts {
			ids = append(ids, a.UniqueID)
		}
		got = append(got, r.selector+":"+strings.Join(ids, ","))
	}
	// bank 100 has one login: one request; bank 200 two: by account
	if strings.Join(got, " ") != "--bank=100:1,3 --aid=2:2" {
		t.Errorf("requests = %v", got)
	}
	q.s.Accounts = map[string]string{}
	if got := q.requests(t.Context(), accs); len(got) != 0 {
		t.Errorf("requests = %v without mapped accounts", got)
	}
}

func TestAqbankingVersion(t *testing.T) {
	v, s, err := parseAqVersion([]byte("Versions:\n AqBanking-CLI: 6.9.2\n Gwenhywfar   : 5.14.4.0\n AqBanking    : 6.9.2.0\n"))
	if err != nil || s != "6.9.2" || !versionAtLeast(v, aqbankingMinVersion) {
		t.Errorf("version = %v %q %v", v, s, err)
	}
	if v, _, _ := parseAqVersion([]byte("AqBanking: 6.2.10")); versionAtLeast(v, aqbankingMinVersion) {
		t.Error("6.2.10 taken as new enough")
	}
	if !versionAtLeast([3]int{6, 5, 6}, aqbankingMinVersion) || versionAtLeast([3]int{6, 5, 5}, aqbankingMinVersion) {
		t.Error("versionAtLeast is off at the minimum")
	}
	if _, _, err := parseAqVersion([]byte("nothing")); err == nil {
		t.Error("missing version accepted")
	}
}

func TestParseAqhbciTool(t *testing.T) {
	users := parseAqUsers([]byte("User 0: Bank: de/10010010 User Id: maxmuster Customer Id: maxmuster Unique Id: 42\n"))
	if len(users) != 1 || users[0] != (aqUser{BankCode: "10010010", UserID: "maxmuster", CustomerID: "maxmuster", UniqueID: "42"}) {
		t.Errorf("users = %+v", users)
	}
	methods := parseTanMethods([]byte("TAN Methods\n" +
		"- 6920 (F920/V6/P2): 920 (BestSign) ZKA-ID=Decoupled [available]\n" +
		"- 6930 (F930/V6/P2): 930 (mobileTAN) [not available]\n" +
		"- 6940 (F940/V6/P2): 940 (chipTAN) [available and selected]\n"))
	if len(methods) != 3 || methods[0].ID != "6920" || !methods[0].Available || methods[0].Selected ||
		methods[1].Available || !methods[2].Selected || !strings.Contains(methods[0].Name, "BestSign") {
		t.Errorf("methods = %+v", methods)
	}
}

// fakeAqbanking writes scripts that stand for aqbanking-cli and
// aqhbci-tool4 to dir; aqbanking-cli writes its arguments to dir/args.
func fakeAqbanking(t *testing.T, dir string) string {
	t.Helper()
	cli := filepath.Join(dir, "aqbanking-cli")
	script := `#!/bin/sh
S=$(printf '\037'); R=$(printf '\036'); E=$(printf '\035')
echo "$@" >> "` + filepath.Join(dir, "args") + `"
for a in "$@"; do
	case "$a" in
	--ctxfile=*) ctx="${a#--ctxfile=}" ;;
	esac
done
for a in "$@"; do
	case "$a" in
	versions) printf 'Versions:\n AqBanking-CLI: 6.9.2\n AqBanking    : 6.9.2.0\n'; exit 0 ;;
	listaccs) echo header; printf '%s\n' "${R}ACC${S}7${S}bank${S}DE00${S}1${S}Giro${S}Max${S}10010010${E}"
		printf '%s\n' "${R}ACC${S}8${S}creditcard${S}${S}5232XXXX9649${S}Card${S}Max${S}10010010${E}"; exit 0 ;;
	request) [ -n "$AQ_FAIL" ] && exit 3
		if [ -n "$AQ_NOANSWER" ]; then echo 'accountInfoList {' > "$ctx"; else
		printf 'accountInfoList {\n  accountInfo {\n    accountId="7"\n  }\n  accountInfo {\n    accountId="8"\n  }\n}\n' > "$ctx"; fi
		exit 0 ;;
	listtrans) printf '%s\n' "${R}TX${S}7${S}DE00${S}1${S}02.12.2026${S}-12.50${S}REWE Markt${S}REWE Markt, Berlin${S}${S}${E}"
		printf '%s\n' "${R}TX${S}8${S}${S}5232XXXX9649${S}03.12.2026${S}-4.99${S}${S}Kreditkartenumsatz Berlin${S}${S}SHOP${E}"; exit 0 ;;
	accountcmds) echo "Account 7: IBAN: DE00"; [ -n "$AQ_NOTX" ] || echo "  getTransactions"; echo "  getBalance"; exit 0 ;;
	listtrans) echo "TX${S}7${S}DE00${S}1${S}02.12.2026${S}-12.50${S}REWE Markt${S}REWE Markt, Berlin${S}"
		echo "TX${S}8${S}${S}5232XXXX9649${S}03.12.2026${S}-4.99${S}${S}SHOP, Berlin${S}"; exit 0 ;;
	esac
done
exit 2
`
	tool := `#!/bin/sh
echo "$@" >> "` + filepath.Join(dir, "toolargs") + `"
case "$*" in
*adduser*) : > "` + filepath.Join(dir, "user") + `" ;;
*listusers*)
	if [ -n "$AQ_NOUSERS" ] && [ ! -e "` + filepath.Join(dir, "user") + `" ]; then
		echo "3:2026/12/07 aqhbci-tool(1):listusers.c:78: No users found." >&2
		echo "3:2026/12/07 aqhbci-tool(1):aqhbci-tool.c:242: Error calling control function (3)" >&2
		exit 3
	fi
	echo "User 0: Bank: de/10010010 User Id: maxmuster Customer Id: maxmuster Unique Id: 42" ;;
*listitanmodes*) printf 'TAN Methods\n- 6920 (F920/V6/P2): 920 (BestSign) [available and selected]\n' ;;
esac
`
	for name, content := range map[string]string{cli: script, filepath.Join(dir, "aqhbci-tool4"): tool} {
		if err := os.WriteFile(name, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return cli
}

func newFakeServer(t *testing.T, api *fakeAPI) string {
	t.Helper()
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestSyncAqbanking(t *testing.T) {
	dir := t.TempDir()
	cli := fakeAqbanking(t, dir)
	config := filepath.Join(dir, "sync.yaml")
	data := "aqbanking:\n  command: " + cli + "\n  pin_file: ~/pin\n  accounts:\n    DE00: Checking\n"
	if err := os.WriteFile(config, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YNAB_SYNC_CONFIG", config)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	out, err := run(t, &fakeAPI{t: t}, "--dry-run", "tx", "sync", "--since", "2026-11-20")
	if !errors.Is(err, ynab.ErrDryRun) {
		t.Fatalf("err = %v", err)
	}
	// Mode rules: entered without import id, so YNAB matches nothing.
	if !strings.Contains(out, `"amount": -12500`) || strings.Contains(out, `"import_id"`) {
		t.Errorf("dry run lacks the booking, or holds an import id:\n%s", out)
	}
	if strings.Contains(out, "-4990") {
		t.Errorf("booking of the unmapped card imported:\n%s", out)
	}
	args, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	for _, want := range []string{"request --transactions --ignoreUnsupported --fromdate=20261120", "--bank=10010010", "--noninteractive",
		"--pinfile=" + filepath.Join(home, "pin"), "listtrans", "--transactiontype=statement"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("aqbanking-cli was not run with %s:\n%s", want, args)
		}
	}
}

func TestSyncAqbankingFails(t *testing.T) {
	dir := t.TempDir()
	cli := fakeAqbanking(t, dir)
	config := filepath.Join(dir, "sync.yaml")
	if err := os.WriteFile(config, []byte("aqbanking:\n  command: "+cli+"\n  accounts:\n    DE00: Checking\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YNAB_SYNC_CONFIG", config)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AQ_FAIL", "1")
	api := &fakeAPI{t: t}
	_, err := run(t, api, "tx", "sync")
	if err == nil || !strings.Contains(err.Error(), "nothing imported") {
		t.Errorf("err = %v", err)
	}
	if len(api.requests) > 0 {
		t.Errorf("changed data after a failed fetch: %v", api.requests)
	}
}

func TestPairImportsAcrossFetchers(t *testing.T) {
	tx := ynab.SaveTransaction{ImportID: ynab.Value("AQB:-900:2026-12-01:abc:1"), Date: new("2026-12-01"), Amount: new(int64(-900))}
	fts := ynab.TransactionDetail{ID: "e1", Date: "2026-12-01", Amount: -900, ImportID: new("FTS:-900:2026-12-01:def:1")}
	if got := pairImports([]ynab.SaveTransaction{tx}, []ynab.TransactionDetail{fts}, 5, aqbankingPrefix, nil); got[0] != 0 {
		t.Errorf("a booking of AqBanking did not pair with the one ynab-fints imported: %v", got)
	}
	aqb := fts
	aqb.ImportID = new("AQB:-900:2026-12-01:def:1")
	if got := pairImports([]ynab.SaveTransaction{tx}, []ynab.TransactionDetail{aqb}, 5, aqbankingPrefix, nil); got[0] != -1 {
		t.Errorf("a booking paired with another booking of the same fetcher: %v", got)
	}
	// Entered by hand and matched to an import of YNAB's bank link, which
	// the API leaves out: YNAB would not match the booking to it again.
	matched := ynab.TransactionDetail{ID: "e2", Date: "2026-12-02", Amount: -900, MatchedTransactionID: new("hidden")}
	if got := pairImports([]ynab.SaveTransaction{tx}, []ynab.TransactionDetail{matched}, 5, aqbankingPrefix, nil); got[0] != 0 {
		t.Errorf("a booking did not pair with a transaction matched to YNAB's import: %v", got)
	}
	// Where the import is listed too, the pair is one booking.
	imported := ynab.TransactionDetail{ID: "hidden", Date: "2026-12-01", Amount: -900, ImportID: new("YNAB:-900:2026-12-01:1"),
		MatchedTransactionID: new("e2")}
	twin := tx
	twin.ImportID = ynab.Value("AQB:-900:2026-12-01:abc:2")
	if got := pairImports([]ynab.SaveTransaction{tx, twin}, []ynab.TransactionDetail{matched, imported}, 5, aqbankingPrefix, nil); got[0] < 0 || got[1] != -1 {
		t.Errorf("a matched pair held two bookings: %v", got)
	}
	// Entered by hand and not matched: YNAB matches the import itself.
	manual := ynab.TransactionDetail{ID: "e3", Date: "2026-12-01", Amount: -900}
	if got := pairImports([]ynab.SaveTransaction{tx}, []ynab.TransactionDetail{manual}, 5, aqbankingPrefix, nil); got[0] != -1 {
		t.Errorf("a booking paired with a transaction YNAB matches itself: %v", got)
	}
	// Entered by hand and cleared by the user: it is the booking.
	cleared := manual
	cleared.Cleared = "cleared"
	if got := pairImports([]ynab.SaveTransaction{tx}, []ynab.TransactionDetail{cleared}, 5, aqbankingPrefix, nil); got[0] != 0 {
		t.Errorf("a booking did not pair with a transaction entered by hand and cleared: %v", got)
	}
	// Once it holds a booking, it holds no other of the same amount.
	held := map[string][]string{"e3": {"AQB:-900:2026-11-29:xyz:1"}}
	if got := pairImports([]ynab.SaveTransaction{tx}, []ynab.TransactionDetail{cleared}, 5, aqbankingPrefix, held); got[0] != -1 {
		t.Errorf("a booking paired with a transaction holding another one: %v", got)
	}
	held["e3"] = []string{"FTS:-900:2026-12-01:def:1"}
	if got := pairImports([]ynab.SaveTransaction{tx}, []ynab.TransactionDetail{cleared}, 5, aqbankingPrefix, held); got[0] != 0 {
		t.Errorf("a booking did not pair with a transaction holding it for another fetcher: %v", got)
	}
	imp, _ := tx.ImportID.Get()
	held["e3"] = withHeld(held["e3"], imp)
	if got := pairImports([]ynab.SaveTransaction{tx}, []ynab.TransactionDetail{cleared}, 0, aqbankingPrefix, held); got[0] != 0 {
		t.Errorf("a booking did not pair with the transaction holding it: %v", got)
	}
}

func TestSyncAqbankingNoAnswer(t *testing.T) {
	dir := t.TempDir()
	cli := fakeAqbanking(t, dir)
	config := filepath.Join(dir, "sync.yaml")
	if err := os.WriteFile(config, []byte("aqbanking:\n  command: "+cli+"\n  accounts:\n    DE00: Checking\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YNAB_SYNC_CONFIG", config)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AQ_NOANSWER", "1")
	api := &fakeAPI{t: t}
	_, err := run(t, api, "tx", "sync")
	if err == nil || !strings.Contains(err.Error(), "sent no bookings of DE00") {
		t.Errorf("err = %v", err)
	}
	if len(api.requests) > 0 {
		t.Errorf("changed data without an answer of the bank: %v", api.requests)
	}
}

func TestSyncAqbankingUnsupported(t *testing.T) {
	dir := t.TempDir()
	cli := fakeAqbanking(t, dir)
	config := filepath.Join(dir, "sync.yaml")
	if err := os.WriteFile(config, []byte("aqbanking:\n  command: "+cli+"\n  accounts:\n    DE00: Checking\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YNAB_SYNC_CONFIG", config)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AQ_NOTX", "1")
	_, err := run(t, &fakeAPI{t: t}, "tx", "sync")
	if err == nil || !strings.Contains(err.Error(), "offers no bookings of DE00") {
		t.Errorf("err = %v", err)
	}
}

func TestSetupSyncArgs(t *testing.T) {
	s := &setup{a: &app{tokenFile: "tok"}, plan: "p1", syncConfig: "/c/sync.yaml", tokenSource: secret.SourceFile}
	got := strings.Join(s.syncArgs("/t", "--dry-run"), " ")
	if got != "--plan=p1 --token-file=/t transactions sync --config=/c/sync.yaml --dry-run" {
		t.Errorf("args = %s", got)
	}
}

func TestSyncSettingsYAML(t *testing.T) {
	cfg := defaultSyncSettings()
	cfg.Approved = true
	cfg.Cards.StatementDay = 15
	cfg.Aqbanking.Accounts = map[string]string{"DE00": "Konto"}
	cfg.Accounts = map[string]any{"Konto": map[string]any{"memo": map[string]any{"tolerance": 1000}}}
	data, err := syncSettingsYAML(cfg)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"approved: true", "statement_day: 15", "DE00: Konto", "tolerance: 1000"} {
		if !strings.Contains(text, want) {
			t.Errorf("YAML lacks %s:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"match_days", "fetcher", "payment_days", "flag"} {
		if strings.Contains(text, unwanted+":") {
			t.Errorf("YAML holds the default %s:\n%s", unwanted, text)
		}
	}
	path := filepath.Join(t.TempDir(), "sync.yaml")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	back, err := loadSyncSettings(path, true)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := yaml.Marshal(back)
	b, _ := yaml.Marshal(cfg)
	if !bytes.Equal(a, b) {
		t.Errorf("read back:\n%s\nwant:\n%s", a, b)
	}
	empty, err := syncSettingsYAML(defaultSyncSettings())
	if err != nil || string(empty) != syncYAMLHeader {
		t.Errorf("defaults give %q, %v", empty, err)
	}
}

func TestSetup(t *testing.T) {
	dir := t.TempDir()
	cli := fakeAqbanking(t, dir)
	confDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", confDir)
	t.Setenv("YNAB_SYNC_CONFIG", "")
	syncPath := filepath.Join(confDir, appName, "sync.yaml")
	if err := os.MkdirAll(filepath.Dir(syncPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(syncPath, []byte("aqbanking:\n  command: "+cli+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	answers := strings.Join([]string{
		"1",                         // plan: Household
		"y",                         // set up the sync
		"1",                         // the login known
		"n",                         // do not fetch again
		"1",                         // Giro goes to Checking
		"3",                         // the card to none
		"1",                         // sync matches
		"y",                         // approve
		"y",                         // the finer settings
		"3",                         // days early or late
		"",                          // correct the amount
		"",                          // percent off the plan
		"n",                         // no purpose in planned memos
		"",                          // exact days
		"-",                         // no memo key
		"",                          // PayPal by the shop
		"^klarna", "Purchase at .+", // a service whose shop has no group
		"^klarna", "Purchase at (.+)", // again
		"-", // no other service
		"5", // times the highest amount
		"",  // refunds
		"n", // no estimates
		"",  // reservations
		"3", // first sync: skip
		"n", // no timer
		"y", // limits
		"2500",
	}, "\n") + "\n"
	srv := newFakeServer(t, &fakeAPI{t: t})
	t.Setenv(envBaseURL, srv+"/v1")
	t.Setenv(envToken, "test-token")
	t.Setenv(envPlan, "")
	root := Root()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetIn(strings.NewReader(answers))
	root.SetArgs([]string{"setup"})
	if err := root.Execute(); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	cfg, err := loadAppConfig()
	if err != nil || cfg.Plan != "eeeeeeee-0000-0000-0000-000000000001" || cfg.PlanName != "Household" ||
		cfg.Limits[checkingID] != "2500.00" {
		t.Errorf("config = %+v, %v\n%s", cfg, err, out.String())
	}
	s, err := loadSyncSettings(syncPath, true)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Approved || s.MatchDays != 3 || s.Memo.Key != "" || s.Memo.Purpose || s.Estimates.Enabled || s.Aqbanking.Command != cli ||
		len(s.Aqbanking.Accounts) != 1 || s.Aqbanking.Accounts["DE00"] != "Checking" ||
		!slices.Equal(s.Payees.Services, []paymentService{paypalService, {BankName: "^klarna", Shop: "Purchase at (.+)"}}) ||
		s.Categories != (categorySettings{MaxFactor: 5, RefundFactor: 1}) {
		t.Errorf("sync settings = %+v\n%s", s, out.String())
	}
	if _, err := os.Stat(syncPath + ".bak"); err != nil {
		t.Errorf("no backup of the old sync.yaml: %v", err)
	}
}

func TestSetupFirstLogin(t *testing.T) {
	dir := t.TempDir()
	cli := fakeAqbanking(t, dir)
	confDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", confDir)
	t.Setenv("YNAB_SYNC_CONFIG", "")
	t.Setenv("AQ_NOUSERS", "1")
	t.Setenv("AQ_NOTX", "1")
	syncPath := filepath.Join(confDir, appName, "sync.yaml")
	if err := os.MkdirAll(filepath.Dir(syncPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(syncPath, []byte("aqbanking:\n  command: "+cli+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	answers := strings.Join([]string{
		"2",         // plan: none
		"y",         // set up the sync
		"",          // bank code: Postbank
		"",          // server: Postbank
		"maxmuster", // Postbank ID
		"",          // customer id: the same
		"y",         // run adduser
		"y",         // run getsysid
		"1",         // TAN method BestSign, selected already
		"Pixel 8",   // TAN medium
		"y",         // run setTanMediumId
		"y",         // run getaccounts
		"n",         // skip getaccsepa
		"1",         // giro to Checking, which AqBanking fetches no bookings of
		"y",         // set preferCamtDownload, which does not help here
		"3",         // card to none
		"", "", "",  // sync matches, no approval, no finer settings
		"", "", "", "", "", "", "", "", "", // the groups as they are
		"3", "n", // first sync: skip, no timer
		"", // no limits
	}, "\n") + "\n"
	t.Setenv(envBaseURL, newFakeServer(t, &fakeAPI{t: t})+"/v1")
	t.Setenv(envToken, "test-token")
	t.Setenv(envPlan, "")
	root := Root()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetIn(strings.NewReader(answers))
	root.SetArgs([]string{"setup"})
	if err := root.Execute(); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	args, err := os.ReadFile(filepath.Join(dir, "toolargs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"adduser --tokentype=pintan --bank=10010010 --user=maxmuster --customer=maxmuster --server=" + postbankServer,
		"getsysid --user=42", "listitanmodes --user=42", "setTanMediumId --user=42 --tanmediumid=Pixel 8", "getaccounts --user=42",
		"addaccountflags --account=7 --flags=preferCamtDownload"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("aqhbci-tool4 was not run with %s:\n%s\n%s", want, args, out.String())
		}
	}
	if strings.Contains(string(args), "getaccsepa") {
		t.Errorf("a step said no to ran:\n%s", args)
	}
	if !strings.Contains(out.String(), "a giro account") || !strings.Contains(out.String(), "AqBanking offers no bookings of DE00") {
		t.Errorf("setup output:\n%s", out.String())
	}
	if data, _ := os.ReadFile(syncPath); strings.Contains(string(data), "Checking") {
		t.Errorf("an account without bookings mapped:\n%s", data)
	}
}

func TestAbsolutePaths(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "aqbanking-cli"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Chdir(dir)
	s := aqbankingSettings{Command: "aqbanking-cli", ConfigDir: "conf", PinFile: "~/pin"}
	if err := absolutePaths(&s); err != nil {
		t.Fatal(err)
	}
	if s.Command != filepath.Join(dir, "aqbanking-cli") || s.ConfigDir != filepath.Join(dir, "conf") || s.PinFile != "~/pin" {
		t.Errorf("settings = %+v", s)
	}
}

func TestPinFileContent(t *testing.T) {
	old := "PIN_10010010_max = \"1111\"\nPIN_20020020_eva = \"2222\"\n"
	got := pinFileContent(old, "10010010", "max", "9999")
	if got != "PIN_20020020_eva = \"2222\"\nPIN_10010010_max = \"9999\"\n" {
		t.Errorf("PIN file:\n%s", got)
	}
	if got := pinFileContent("", "1", "u", "p"); got != "PIN_1_u = \"p\"\n" {
		t.Errorf("new PIN file:\n%s", got)
	}
}

func TestSystemdUnits(t *testing.T) {
	unit := syncServiceUnit("/opt/my tools/ynab", []string{"--plan=p1", "--token-file=/home/x/.config/ynab-cli/token", "transactions", "sync"},
		[]string{"XDG_STATE_HOME=/home/x/state"})
	if !strings.Contains(unit, `ExecStart="/opt/my tools/ynab" --plan=p1 --token-file=/home/x/.config/ynab-cli/token transactions sync`) ||
		!strings.Contains(unit, `Environment="XDG_STATE_HOME=/home/x/state"`+"\n") {
		t.Errorf("service:\n%s", unit)
	}
	if got := systemdQuote(`a%b$c"d`); got != `"a%%b$$c\"d"` {
		t.Errorf("systemdQuote = %s", got)
	}
	if got := systemdEnvQuote(`X=/a$b%c`); got != `"X=/a$b%%c"` {
		t.Errorf("systemdEnvQuote = %s", got)
	}
	if timer := syncTimerUnit("*-*-* 06:00:00"); !strings.Contains(timer, "OnCalendar=*-*-* 06:00:00") ||
		!strings.Contains(timer, "WantedBy=timers.target") {
		t.Errorf("timer:\n%s", timer)
	}
}

func TestPlansUse(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("YNAB_SYNC_CONFIG", "x")
	api := &fakeAPI{t: t}
	if _, err := run(t, api, "plans", "use", "House"); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadAppConfig()
	if err != nil || cfg.Plan != "eeeeeeee-0000-0000-0000-000000000001" {
		t.Fatalf("config = %+v, %v", cfg, err)
	}
	if _, err := run(t, api, "accounts", "list"); err != nil {
		t.Fatal(err)
	}
	if q := strings.Join(api.queries, " "); !strings.Contains(q, "/plans/eeeeeeee-0000-0000-0000-000000000001/accounts") {
		t.Errorf("the default plan was not used: %s", q)
	}
	if _, err := run(t, api, "plans", "use", "--clear"); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := loadAppConfig(); cfg.Plan != "" {
		t.Errorf("plan not cleared: %+v", cfg)
	}
}
