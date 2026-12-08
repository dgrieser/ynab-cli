package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mittwald/cli-kit/term"

	"github.com/dgrieser/ynab-cli/internal/bankcsv"
	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// fetcherAqbanking is the fetcher that runs aqbanking-cli instead of a program
// that prints what 'ynab-fints fetch' prints.
const fetcherAqbanking = "aqbanking"

// aqbankingSettings tell how to run AqBanking and which YNAB account each of
// its accounts goes to.
type aqbankingSettings struct {
	// Command is the aqbanking-cli program.
	Command string `yaml:"command"`
	// ConfigDir is the configuration folder of AqBanking; "" for its own
	// default, ~/.aqbanking.
	ConfigDir string `yaml:"config_dir"`
	// PinFile holds the PIN for runs without a terminal, such as the systemd
	// service; "" to ask for it.
	PinFile string `yaml:"pin_file"`
	// Accounts give, by IBAN or account or card number, the YNAB account the
	// bookings of an account of AqBanking go to.
	Accounts map[string]string `yaml:"accounts"`
}

// aqbankingMinVersion is the first version of AqBanking that waits for an
// approval in the banking app (decoupled TAN), as BestSign wants.
var aqbankingMinVersion = [3]int{6, 5, 6}

// aqStart, aqSep and aqEnd start, separate and end the fields of the records
// of the templates: characters no bank text holds.
const aqStart, aqSep, aqEnd = "\x1e", "\x1f", "\x1d"

// aqAccount is an account of AqBanking.
type aqAccount struct {
	UniqueID      string
	Type          string
	IBAN          string
	AccountNumber string
	Name          string
	Owner         string
	BankCode      string
}

// ID is the IBAN of the account, or else its account or card number.
func (a aqAccount) ID() string {
	if a.IBAN != "" {
		return normalizeAccountID(a.IBAN)
	}
	return normalizeAccountID(a.AccountNumber)
}

// Kind is "card" for a credit card and "giro" for the others.
func (a aqAccount) Kind() string {
	if strings.EqualFold(a.Type, "creditcard") {
		return "card"
	}
	return "giro"
}

// kindLabel names the kind of the account for the user.
func (a aqAccount) kindLabel() string {
	switch strings.ToLower(a.Type) {
	case "creditcard":
		return "card"
	case "credit":
		return "loan"
	case "savings", "moneymarket":
		return "savings"
	}
	return "giro"
}

// aqAccountMatches tells whether key, an IBAN, account or card number or
// unique id, names the account.
func aqAccountMatches(acc aqAccount, key string) bool {
	k := normalizeAccountID(key)
	return k != "" && (k == normalizeAccountID(acc.IBAN) || k == normalizeAccountID(acc.AccountNumber) || k == acc.UniqueID)
}

func normalizeAccountID(s string) string {
	return strings.ToUpper(strings.Join(strings.Fields(s), ""))
}

// ynabAccount is the YNAB account the settings map an account to, "" for none.
func (s aqbankingSettings) ynabAccount(a aqAccount) string {
	for key, name := range s.Accounts {
		if aqAccountMatches(a, key) {
			return name
		}
	}
	return ""
}

// aqbanking runs the programs of AqBanking.
type aqbanking struct {
	s aqbankingSettings
	// interactive lets AqBanking ask for the PIN and approvals at the
	// terminal; else it runs with --noninteractive.
	interactive bool
	// stderr gets what AqBanking says while it works with the bank.
	stderr io.Writer
}

func newAqbanking(s aqbankingSettings) *aqbanking {
	return &aqbanking{s: s, interactive: term.Interactive(os.Stdin, os.Stderr), stderr: os.Stderr}
}

// command is aqbanking-cli with the global options of the settings.
func (q *aqbanking) command(ctx context.Context, args ...string) *exec.Cmd {
	global := []string{"--charset=UTF-8", "--acceptvalidcerts"}
	if q.s.ConfigDir != "" {
		global = append(global, "--cfgdir="+expandHome(q.s.ConfigDir))
	}
	if q.s.PinFile != "" {
		global = append(global, "--pinfile="+expandHome(q.s.PinFile))
	}
	if !q.interactive {
		global = append(global, "--noninteractive")
	}
	cmd := exec.CommandContext(ctx, q.s.Command, append(global, args...)...)
	// Dates come as DD.MM.YYYY only in the C locale; AqBanking translates
	// the format otherwise.
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANGUAGE=")
	return cmd
}

// output runs aqbanking-cli and returns what it prints.
func (q *aqbanking) output(ctx context.Context, args ...string) ([]byte, error) {
	cmd := q.command(ctx, args...)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		return nil, q.failed(err, errs.Bytes())
	}
	return out.Bytes(), nil
}

func (q *aqbanking) failed(err error, stderr []byte) error {
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s not found: install AqBanking %d.%d.%d or later ('ynab setup' tells how)",
			q.s.Command, aqbankingMinVersion[0], aqbankingMinVersion[1], aqbankingMinVersion[2])
	}
	if msg := lastErrorLine(stderr); msg != "" {
		return fmt.Errorf("%s: %w: %s", q.s.Command, err, msg)
	}
	return fmt.Errorf("%s: %w", q.s.Command, err)
}

// lastErrorLine is the last line of what AqBanking wrote to stderr that is
// not a debug message.
func lastErrorLine(stderr []byte) string {
	lines := strings.Split(strings.TrimSpace(string(stderr)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

// version returns the version of aqbanking-cli.
func (q *aqbanking) version(ctx context.Context) ([3]int, string, error) {
	out, err := q.output(ctx, "versions")
	if err != nil {
		return [3]int{}, "", err
	}
	return parseAqVersion(out)
}

var aqVersionLine = regexp.MustCompile(`(?m)^\s*AqBanking\s*:\s*(\d+)\.(\d+)\.(\d+)`)

func parseAqVersion(out []byte) ([3]int, string, error) {
	m := aqVersionLine.FindSubmatch(out)
	if m == nil {
		return [3]int{}, "", errors.New("aqbanking-cli printed no AqBanking version")
	}
	var v [3]int
	for i := range v {
		v[i], _ = strconv.Atoi(string(m[i+1]))
	}
	return v, fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]), nil
}

func versionAtLeast(v, min [3]int) bool {
	for i := range v {
		if v[i] != min[i] {
			return v[i] > min[i]
		}
	}
	return true
}

// accounts lists the accounts of AqBanking.
func (q *aqbanking) accounts(ctx context.Context) ([]aqAccount, error) {
	tmpl := aqTemplate("ACC", "$(uniqueId)", "$(typeAsString)", "$(iban)", "$(accountNumber)",
		"$(accountName)", "$(ownerName)", "$(bankCode)")
	out, err := q.output(ctx, "listaccs", "--template="+tmpl)
	if err != nil {
		return nil, err
	}
	return parseAqAccounts(out)
}

func parseAqAccounts(out []byte) ([]aqAccount, error) {
	records, err := aqRecords(out, "ACC", 8)
	var accs []aqAccount
	for _, f := range records {
		accs = append(accs, aqAccount{UniqueID: strings.TrimSpace(f[1]), Type: strings.TrimSpace(f[2]),
			IBAN: strings.TrimSpace(f[3]), AccountNumber: strings.TrimSpace(f[4]), Name: bankcsv.Clean(f[5]),
			Owner: bankcsv.Clean(f[6]), BankCode: strings.TrimSpace(f[7])})
	}
	return accs, err
}

// aqTransaction is a booking as aqbanking-cli lists it.
type aqTransaction struct {
	AccountID  string
	IBAN       string
	Number     string
	Date       string
	Value      string
	RemoteName string
	// Purpose holds the lines of the purpose, one per line.
	Purpose string
	Text    string
	// Ref is the bank's reference; for a card, the name of the merchant.
	Ref string
}

// transactions lists the booked transactions of a context file.
func (q *aqbanking) transactions(ctx context.Context, ctxFile string) ([]aqTransaction, error) {
	tmpl := aqTemplate("TX", "$(uniqueAccountId)", "$(localIban)", "$(localAccountNumber)",
		"$(dateOrValutaDateAsString)", "$(valueAsString)", "$(remoteName)", "$(purpose)",
		"$(transactionText)", "$(fiId)")
	out, err := q.output(ctx, "listtrans", "--ctxfile="+ctxFile, "--transactiontype=statement", "--template="+tmpl)
	if err != nil {
		return nil, err
	}
	return parseAqTransactions(out)
}

func parseAqTransactions(out []byte) ([]aqTransaction, error) {
	records, err := aqRecords(out, "TX", 10)
	var txs []aqTransaction
	for _, f := range records {
		txs = append(txs, aqTransaction{AccountID: strings.TrimSpace(f[1]), IBAN: strings.TrimSpace(f[2]),
			Number: strings.TrimSpace(f[3]), Date: strings.TrimSpace(f[4]), Value: strings.TrimSpace(f[5]),
			RemoteName: f[6], Purpose: f[7], Text: f[8], Ref: f[9]})
	}
	return txs, err
}

// aqTemplate is a template of aqbanking-cli for records of tag: they start
// with aqStart and end with aqEnd, so a line break in a text of the bank
// does not split one.
func aqTemplate(tag string, fields ...string) string {
	return aqStart + tag + aqSep + strings.Join(fields, aqSep) + aqEnd
}

// aqRecords reads the records of tag, with n fields each counting the tag,
// that a template of aqTemplate made. A record that does not hold n fields is
// an error: a booking left out would be taken as no booking.
func aqRecords(out []byte, tag string, n int) ([][]string, error) {
	var records [][]string
	chunks := strings.Split(string(out), aqStart)
	for i, c := range chunks[1:] {
		body, _, ok := strings.Cut(c, aqEnd)
		f := strings.Split(body, aqSep)
		if !ok || len(f) != n || f[0] != tag {
			return records, fmt.Errorf("aqbanking-cli printed a record %d that cannot be read: %q", i+1, body)
		}
		records = append(records, f)
	}
	return records, nil
}

// booking turns a transaction of an account of kind into a booking, as
// import-csv reads it from the exports of the bank.
func (t aqTransaction) booking(kind string) (bankcsv.Booking, error) {
	d, err := time.Parse("02.01.2006", t.Date)
	if err != nil {
		return bankcsv.Booking{}, fmt.Errorf("date %q: %w", t.Date, err)
	}
	amount, err := ynab.ParseAmount(t.Value)
	if err != nil {
		return bankcsv.Booking{}, fmt.Errorf("amount %q: %w", t.Value, err)
	}
	b := bankcsv.Booking{Date: d.Format(time.DateOnly), Amount: amount, Memo: bankcsv.Clean(t.Purpose)}
	if kind == "card" {
		// The date is the day the card booked it (Buchungsdatum), which
		// tells the statement that bills it, as AqBanking does not pass on
		// the bank's billed flag; the day of the purchase only where the
		// bank names no booking day yet.
		b.Memo, b.Reserved = cardMemo(t.Purpose, t.Ref)
		b.Payee = bankcsv.CardPayee(b.Memo)
		if b.Payee == "" {
			b.Payee = bankcsv.Clean(t.RemoteName)
		}
	} else {
		b.Payee = bankcsv.Clean(t.RemoteName)
		if b.Payee == "" {
			b.Payee = bankcsv.Clean(t.Text)
		}
	}
	if b.Payee == "" {
		b.Payee = bankcsv.Truncate(b.Memo, 50)
	}
	return b, nil
}

// cardMemo is the memo of a card booking as the CSV export of the bank has
// it: the merchant, then the place and the country. AqBanking gives the
// lines of the bank's text, the country and the merchant as the purpose,
// the merchant also as the reference, and the bank starts the text with
// "Kreditkartenumsatz", or with "Vorgemerkt" for a purchase it has only
// reserved: true for those.
func cardMemo(purpose, merchant string) (memo string, reserved bool) {
	var lines []string
	for _, l := range strings.Split(purpose, "\n") {
		if l = bankcsv.Clean(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > 0 {
		first, rest, _ := strings.Cut(lines[0], " ")
		reserved = strings.EqualFold(first, "Vorgemerkt")
		if reserved || strings.EqualFold(first, "Kreditkartenumsatz") {
			if rest = strings.TrimSpace(rest); rest != "" {
				lines[0] = rest
			} else {
				lines = lines[1:]
			}
		}
	}
	if merchant = bankcsv.Clean(merchant); merchant != "" {
		if n := len(lines); n > 0 && lines[n-1] == merchant {
			lines = lines[:n-1]
		}
		lines = append([]string{merchant}, lines...)
	}
	return strings.Join(lines, ", "), reserved
}

// fetch requests the bookings of all accounts of AqBanking since the day
// given, YYYY-MM-DD, and returns them as 'ynab-fints fetch' prints them.
// AqBanking asks for the PIN and an approval at the terminal where the bank
// wants one. A request that fails fails as a whole: AqBanking does not say
// which accounts it fetched completely, and sync takes an account without
// bookings as one that had none.
func (q *aqbanking) fetch(ctx context.Context, since string) (fetched, error) {
	var f fetched
	day, err := time.Parse(time.DateOnly, since)
	if err != nil {
		return f, err
	}
	accs, err := q.accounts(ctx)
	if err != nil {
		return f, err
	}
	if len(accs) == 0 {
		return f, errors.New("AqBanking has no accounts: set up the bank with 'ynab setup' or aqhbci-tool4")
	}
	reqs := q.requests(ctx, accs)
	if len(reqs) == 0 {
		return f, errors.New("no account of AqBanking goes to a YNAB account: run 'ynab setup' or set aqbanking.accounts")
	}
	// --ignoreUnsupported below lets the request pass over accounts of the
	// bank that are not synced; one that is synced must be fetched, or sync
	// would take it for an account without bookings.
	for _, r := range reqs {
		for _, a := range r.accounts {
			ok, err := q.fetchesTransactions(ctx, a)
			if err != nil {
				return f, err
			}
			if !ok {
				return f, fmt.Errorf("the bank offers no bookings of %s over FinTS ('aqbanking-cli accountcmds' lists what it offers): "+
					"remove it from aqbanking.accounts", a.ID())
			}
		}
	}
	dir, err := os.MkdirTemp("", "ynab-aqbanking-*")
	if err != nil {
		return f, err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	var txs []aqTransaction
	for i, r := range reqs {
		ctxFile := filepath.Join(dir, fmt.Sprintf("context%d", i))
		args := append([]string{"request", "--transactions", "--ignoreUnsupported",
			"--fromdate=" + day.Format("20060102"), "--ctxfile=" + ctxFile}, r.selector)
		req := q.command(ctx, args...)
		// Its log lines are left out; shown where the request fails.
		logs := &aqLogFilter{out: q.stderr}
		req.Stdin, req.Stdout, req.Stderr = os.Stdin, logs, logs
		err := req.Run()
		_ = logs.Flush()
		if err != nil {
			if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
				return f, q.failed(err, nil)
			}
			_, _ = q.stderr.Write(logs.dropped.Bytes())
			return f, fmt.Errorf("%s request: %w; nothing imported", q.s.Command, err)
		}
		// AqBanking exits without error where the bank refused a job:
		// an account it answered for has an entry in the context.
		data, err := os.ReadFile(ctxFile)
		if err != nil {
			_, _ = q.stderr.Write(logs.dropped.Bytes())
			return f, fmt.Errorf("%s request wrote no bookings: %w", q.s.Command, err)
		}
		answered := aqAnswered(data)
		for _, a := range r.accounts {
			if !answered[a.UniqueID] {
				_, _ = q.stderr.Write(logs.dropped.Bytes())
				return f, fmt.Errorf("the bank sent no bookings of %s (see what AqBanking said above); nothing imported", a.ID())
			}
		}
		got, err := q.transactions(ctx, ctxFile)
		if err != nil {
			return f, err
		}
		txs = append(txs, got...)
	}
	return q.assemble(accs, txs, since, time.Now().Format(time.DateOnly))
}

var aqAccountInfoID = regexp.MustCompile(`(?m)^\s*(?:int\s+)?accountId\s*=\s*"?(\d+)"?`)

// aqAnswered are the unique ids of the accounts a context file of
// aqbanking-cli holds an answer of the bank for.
func aqAnswered(ctxFile []byte) map[string]bool {
	out := map[string]bool{}
	for _, m := range aqAccountInfoID.FindAllSubmatch(ctxFile, -1) {
		out[string(m[1])] = true
	}
	return out
}

// fetchesTransactions tells whether the bank lets AqBanking fetch the
// bookings of the account.
func (q *aqbanking) fetchesTransactions(ctx context.Context, a aqAccount) (bool, error) {
	out, err := q.output(ctx, "accountcmds", "--aid="+a.UniqueID)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == "getTransactions" {
			return true, nil
		}
	}
	return false, nil
}

// aqRequest is one request to the bank: the selector of aqbanking-cli, and
// the accounts going to YNAB it fetches.
type aqRequest struct {
	selector string
	accounts []aqAccount
}

// requests are the requests that fetch the accounts going to YNAB, and leave
// logins without such accounts alone: one per bank where AqBanking has a
// single login at it, which asks for its PIN and approval once, else one per
// account.
func (q *aqbanking) requests(ctx context.Context, accs []aqAccount) []aqRequest {
	logins := map[string]int{}
	if users, err := q.users(ctx); err == nil {
		for _, u := range users {
			logins[u.BankCode]++
		}
	}
	var out []aqRequest
	byBank := map[string]int{}
	for _, a := range accs {
		if q.s.ynabAccount(a) == "" {
			continue
		}
		if a.BankCode == "" || logins[a.BankCode] != 1 {
			out = append(out, aqRequest{selector: "--aid=" + a.UniqueID, accounts: []aqAccount{a}})
			continue
		}
		if i, ok := byBank[a.BankCode]; ok {
			out[i].accounts = append(out[i].accounts, a)
			continue
		}
		byBank[a.BankCode] = len(out)
		out = append(out, aqRequest{selector: "--bank=" + a.BankCode, accounts: []aqAccount{a}})
	}
	return out
}

// hbciTool is aqhbci-tool4 next to aqbanking-cli.
func (q *aqbanking) hbciTool() string {
	if strings.ContainsRune(q.s.Command, os.PathSeparator) {
		return filepath.Join(filepath.Dir(q.s.Command), "aqhbci-tool4")
	}
	return "aqhbci-tool4"
}

// users lists the logins of AqBanking; a fresh AqBanking has none, which
// aqhbci-tool4 reports as an error.
func (q *aqbanking) users(ctx context.Context) ([]aqUser, error) {
	args := []string{"listusers"}
	if q.s.ConfigDir != "" {
		args = append([]string{"--cfgdir=" + expandHome(q.s.ConfigDir)}, args...)
	}
	cmd := exec.CommandContext(ctx, q.hbciTool(), args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANGUAGE=")
	var errs bytes.Buffer
	cmd.Stderr = &errs
	out, err := cmd.Output()
	if err != nil {
		if bytes.Contains(errs.Bytes(), []byte("No users found")) {
			return nil, nil
		}
		return nil, fmt.Errorf("%s listusers: %w", q.hbciTool(), err)
	}
	return parseAqUsers(out), nil
}

// assemble sorts the transactions into the accounts they belong to.
func (q *aqbanking) assemble(accs []aqAccount, txs []aqTransaction, since, until string) (fetched, error) {
	f := fetched{Since: since, Until: until}
	byUnique, byID := map[string]int{}, map[string]int{}
	for _, a := range accs {
		f.Accounts = append(f.Accounts, fetchedAccount{ID: a.ID(), Kind: a.Kind(), Name: a.Name, Reservations: a.Kind() == "card",
			YNABAccount: q.s.ynabAccount(a), Bookings: []bankcsv.Booking{}})
		i := len(f.Accounts) - 1
		byUnique[a.UniqueID] = i
		for _, id := range []string{a.IBAN, a.AccountNumber} {
			if id = normalizeAccountID(id); id != "" {
				byID[id] = i
			}
		}
	}
	for _, t := range txs {
		i, ok := byUnique[t.AccountID]
		if !ok {
			if i, ok = byID[normalizeAccountID(t.IBAN)]; !ok {
				i, ok = byID[normalizeAccountID(t.Number)]
			}
		}
		if !ok {
			return f, fmt.Errorf("a booking of %s on %s belongs to no account AqBanking lists", t.IBAN+t.Number, t.Date)
		}
		b, err := t.booking(f.Accounts[i].Kind)
		if err != nil {
			return f, fmt.Errorf("%s: %w", f.Accounts[i].ID, err)
		}
		// What the bank reserves it lists whatever the day: sync tells by
		// the list which reservations it dropped.
		if b.Date < since && !b.Reserved {
			continue
		}
		f.Accounts[i].Bookings = append(f.Accounts[i].Bookings, b)
	}
	for i := range f.Accounts {
		bs := f.Accounts[i].Bookings
		sort.SliceStable(bs, func(a, b int) bool { return bs[a].Date < bs[b].Date })
	}
	return f, nil
}

// expandHome replaces a leading ~/ with the home directory.
func expandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}
