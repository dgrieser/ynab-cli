package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mittwald/cli-kit/pick"

	"github.com/goccy/go-yaml"
	"github.com/mittwald/cli-kit/secret"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// aqbankingDebRepo publishes packages of AqBanking for systems whose own is
// too old.
const aqbankingDebRepo = "dgrieser/aqbanking-deb"

// aqbankingDebBuilds are the systems it builds for: codename and
// architecture of Debian.
var aqbankingDebBuilds = map[string]bool{"resolute/amd64": true, "bullseye/armhf": true}

// Postbank, the bank sync was written for.
const (
	postbankCode   = "10010010"
	postbankServer = "https://hbci.postbank.de/banking/hbci.do"
)

func (s *setup) stepSync(ctx context.Context) error {
	s.section("3. Sync of bank accounts")
	s.say("'ynab transactions sync' fetches the bookings of your bank accounts and")
	s.say("credit cards over FinTS with AqBanking and imports them into YNAB.")
	ok, err := s.q.Confirm("Set up the sync?", true)
	if err != nil || !ok {
		return err
	}
	path, err := syncConfigPath()
	if err != nil {
		return err
	}
	if path, err = filepath.Abs(path); err != nil {
		return err
	}
	s.syncConfig = path
	cfg, err := loadSyncSettings(path, false)
	if err != nil {
		return err
	}
	s.fresh = len(cfg.Aqbanking.Accounts) == 0 && cfg.Fetcher == fetcherAqbanking
	if cfg.Fetcher != fetcherAqbanking {
		s.say("sync.yaml uses the fetcher %q; this sets it to aqbanking.", cfg.Fetcher)
		cfg.Fetcher = fetcherAqbanking
	}
	q := newAqbanking(cfg.Aqbanking)
	q.interactive = true

	if ok, err := s.installAqbanking(ctx, q); err != nil || !ok {
		return err
	}
	if ok, err := s.bankUser(ctx, q); err != nil || !ok {
		return err
	}
	synced, err := s.mapAccounts(ctx, q, &cfg)
	if err != nil {
		return err
	}
	if err := s.matching(&cfg, synced); err != nil {
		return err
	}
	if err := s.saveSync(path, cfg); err != nil {
		return err
	}
	if err := s.tryDryRun(ctx, cfg); err != nil {
		return err
	}
	return s.stepSystemd(ctx, path, &cfg)
}

// installAqbanking makes sure aqbanking-cli is there and new enough; false
// where the user gave up.
func (s *setup) installAqbanking(ctx context.Context, q *aqbanking) (bool, error) {
	s.section("3a. AqBanking")
	for {
		v, version, err := q.version(ctx)
		switch {
		case err == nil && versionAtLeast(v, aqbankingMinVersion):
			s.say("AqBanking %s is installed.", version)
			return true, nil
		case err == nil:
			s.say("AqBanking %s is installed, but BestSign and other approvals in the banking app", version)
			s.say("need %d.%d.%d or later.", aqbankingMinVersion[0], aqbankingMinVersion[1], aqbankingMinVersion[2])
		default:
			s.say("AqBanking is not installed (%v).", err)
		}
		s.installGuide(ctx)
		i, err := s.q.Choose("Install it in another terminal, then:", []string{"check again", "skip the sync setup"}, 0)
		if err != nil {
			return false, err
		}
		if i == 1 {
			return false, nil
		}
	}
}

// installGuide prints how to install AqBanking on this system.
func (s *setup) installGuide(ctx context.Context) {
	osr := readOSRelease()
	arch := debianArch(ctx)
	codename := osr["VERSION_CODENAME"]
	if aqbankingDebBuilds[codename+"/"+arch] {
		file := fmt.Sprintf("aqbanking-local-%s-%s.deb", codename, arch)
		base := "https://github.com/" + aqbankingDebRepo + "/releases/latest/download/"
		s.say("There is a package for %s on %s. Install it with:", osr["PRETTY_NAME"], arch)
		s.say("")
		s.say("  cd \"$(mktemp -d)\"")
		s.say("  curl -fLO %s%s -fLO %sSHA256SUMS", base, file, base)
		s.say("  sha256sum --ignore-missing -c SHA256SUMS && sudo apt install ./%s", file)
		s.say("")
		s.say("It installs AqBanking to /usr/local and conflicts with the package aqbanking-tools.")
		return
	}
	if candidate := aptCandidate(ctx, "aqbanking-tools"); candidate != "" {
		if v, _, err := parseAqVersion([]byte("AqBanking: " + candidate)); err == nil && versionAtLeast(v, aqbankingMinVersion) {
			s.say("Your distribution has AqBanking %s. Install it with:", candidate)
			s.say("")
			s.say("  sudo apt install aqbanking-tools")
			return
		}
		s.say("Your distribution has only AqBanking %s.", candidate)
	}
	image := osr["ID"] + ":" + osr["VERSION_ID"]
	if osr["ID"] == "debian" || osr["ID"] == "raspbian" {
		image = "debian:" + codename
	}
	s.say("Build a package for it with the script of https://github.com/%s:", aqbankingDebRepo)
	s.say("")
	s.say("  git clone https://github.com/%s && cd aqbanking-deb", aqbankingDebRepo)
	s.say("  docker run --rm -v \"$PWD/build.sh:/build.sh:ro\" -v \"$PWD/out:/out\" %s sh /build.sh", image)
	s.say("  sudo apt install ./out/aqbanking-local-*.deb")
	s.say("")
	s.say("Or build AqBanking from the sources at https://www.aquamaniac.de/rdm/projects/aqbanking/files.")
}

// readOSRelease reads /etc/os-release.
func readOSRelease() map[string]string {
	out := map[string]string{}
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return out
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if ok {
			out[k] = strings.Trim(v, `"'`)
		}
	}
	return out
}

// debianArch is the architecture of the system as Debian names it.
func debianArch(ctx context.Context) string {
	if out, err := exec.CommandContext(ctx, "dpkg", "--print-architecture").Output(); err == nil {
		return strings.TrimSpace(string(out))
	}
	if runtime.GOARCH == "arm" {
		return "armhf"
	}
	return runtime.GOARCH
}

var aptCandidateLine = regexp.MustCompile(`(?m)^\s*\S+:\s*(\d+\.\d+\.\d+)`)

// aptCandidate is the version apt would install of a package, "" for none.
func aptCandidate(ctx context.Context, pkg string) string {
	cmd := exec.CommandContext(ctx, "apt-cache", "policy", pkg)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "Candidate:") {
			if m := aptCandidateLine.FindStringSubmatch(line); m != nil {
				return m[1]
			}
		}
	}
	return ""
}

// aqUser is a user of AqBanking: the login at a bank.
type aqUser struct {
	BankCode, UserID, CustomerID, UniqueID string
}

var aqUserLine = regexp.MustCompile(`User \d+: Bank: \S*?/(\S+) User Id: (\S+) Customer Id: (\S*) Unique Id: (\d+)`)

func parseAqUsers(out []byte) []aqUser {
	var users []aqUser
	for _, m := range aqUserLine.FindAllSubmatch(out, -1) {
		users = append(users, aqUser{BankCode: string(m[1]), UserID: string(m[2]), CustomerID: string(m[3]),
			UniqueID: string(m[4])})
	}
	return users
}

// tanMethod is a TAN method the bank offers a user.
type tanMethod struct {
	ID, Name            string
	Available, Selected bool
}

var tanMethodLine = regexp.MustCompile(`^-\s+(\d+)\s+\([^)]*\):\s*(.*?)\s*(\[(available and selected|available|not available)\])?\s*$`)

func parseTanMethods(out []byte) []tanMethod {
	var methods []tanMethod
	for _, line := range strings.Split(string(out), "\n") {
		m := tanMethodLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		methods = append(methods, tanMethod{ID: m[1], Name: m[2], Available: strings.HasPrefix(m[4], "available"),
			Selected: m[4] == "available and selected"})
	}
	return methods
}

// tool is aqhbci-tool4: the one of the settings, or the one next to
// aqbanking-cli.
func (s *setup) tool(q *aqbanking) string {
	if s.hbciTool != "" {
		return s.hbciTool
	}
	return q.hbciTool()
}

// toolArgs puts the configuration folder of the settings in front of args.
func toolArgs(q *aqbanking, args ...string) []string {
	if q.s.ConfigDir != "" {
		return append([]string{"--cfgdir=" + expandHome(q.s.ConfigDir)}, args...)
	}
	return args
}

func (s *setup) toolOutput(ctx context.Context, q *aqbanking, args ...string) ([]byte, error) {
	out, _, err := s.toolRun(ctx, q, args...)
	return out, err
}

// toolRun runs aqhbci-tool4 and returns what it printed and wrote to stderr.
func (s *setup) toolRun(ctx context.Context, q *aqbanking, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, s.tool(q), toolArgs(q, args...)...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANGUAGE=")
	var errs bytes.Buffer
	cmd.Stderr = &errs
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return out, errs.Bytes(), fmt.Errorf("%s not found: it comes with AqBanking", s.tool(q))
		}
		if msg := lastErrorLine(errs.Bytes()); msg != "" {
			return out, errs.Bytes(), fmt.Errorf("%s %s: %w: %s", s.tool(q), args[0], err, msg)
		}
		return out, errs.Bytes(), fmt.Errorf("%s %s: %w", s.tool(q), args[0], err)
	}
	return out, errs.Bytes(), nil
}

// users lists the logins of AqBanking.
func (s *setup) users(ctx context.Context, q *aqbanking) ([]aqUser, error) {
	if s.hbciTool == "" {
		return q.users(ctx)
	}
	out, errs, err := s.toolRun(ctx, q, "listusers")
	if err != nil {
		if bytes.Contains(errs, []byte("No users found")) {
			return nil, nil
		}
		return nil, err
	}
	return parseAqUsers(out), nil
}

// toolStep shows a step of aqhbci-tool4 and runs it on the terminal when
// the user agrees; false where it was skipped.
func (s *setup) toolStep(ctx context.Context, q *aqbanking, what string, args ...string) (bool, error) {
	full := toolArgs(q, args...)
	s.say("\n%s:\n  %s", what, showCommand(s.tool(q), full...))
	for {
		ok, err := s.q.Confirm("Run it now?", true)
		if err != nil || !ok {
			return false, err
		}
		err = runAttached(ctx, s.tool(q), full...)
		if err == nil {
			return true, nil
		}
		s.say("It failed: %v", err)
		i, err := s.q.Choose("What now?", []string{"try again", "skip this step", "stop the setup"}, 0)
		if err != nil {
			return false, err
		}
		switch i {
		case 1:
			return false, nil
		case 2:
			return false, errSetupCancelled
		}
	}
}

// bankUser sets up the login at the bank; false where the user gave up.
func (s *setup) bankUser(ctx context.Context, q *aqbanking) (bool, error) {
	s.section("3b. Bank login")
	users, err := s.users(ctx, q)
	if err != nil {
		return false, err
	}
	var u *aqUser
	if len(users) > 0 {
		options := []string{}
		for _, u := range users {
			options = append(options, fmt.Sprintf("%s at bank %s", u.UserID, u.BankCode))
		}
		options = append(options, "add another login")
		i, err := s.q.Choose("AqBanking knows these logins. Which one holds your accounts?", options, 0)
		if err != nil {
			return false, err
		}
		if i < len(users) {
			u = &users[i]
			s.login = u
			refresh, err := s.q.Confirm("Fetch the TAN methods and the account list from the bank again?", false)
			if err != nil {
				return false, err
			}
			if !refresh {
				return true, nil
			}
		}
	}
	if u == nil {
		if u, err = s.addBankUser(ctx, q); err != nil || u == nil {
			return false, err
		}
		s.login = u
		if _, err := s.toolStep(ctx, q, "Get a system id from the bank. aqhbci-tool4 asks for your PIN,\n"+
			"and the bank may want an approval in the banking app", "getsysid", "--user="+u.UniqueID); err != nil {
			return false, err
		}
	}
	if err := s.tanMethod(ctx, q, u); err != nil {
		return false, err
	}
	if _, err := s.toolStep(ctx, q, "Fetch the list of your accounts", "getaccounts", "--user="+u.UniqueID); err != nil {
		return false, err
	}
	if _, err := s.toolStep(ctx, q, "Fetch the IBANs of your accounts", "getaccsepa", "--user="+u.UniqueID); err != nil {
		return false, err
	}
	return true, nil
}

// addBankUser adds a login to AqBanking.
func (s *setup) addBankUser(ctx context.Context, q *aqbanking) (*aqUser, error) {
	s.say("Your bank's FinTS access: Postbank's is filled in.")
	code, err := s.q.Ask("Bank code (BLZ)", postbankCode)
	if err != nil {
		return nil, err
	}
	server := ""
	if code == postbankCode {
		server = postbankServer
	}
	if server, err = s.q.Ask("FinTS server URL", server); err != nil {
		return nil, err
	}
	hint := "Login name"
	if code == postbankCode {
		hint = "Postbank ID (the name you log in to online banking with)"
	}
	var user string
	for user == "" {
		if user, err = s.q.Ask(hint, ""); err != nil {
			return nil, err
		}
	}
	customer, err := s.q.Ask("Customer id (Kundennummer)", user)
	if err != nil {
		return nil, err
	}
	ok, err := s.toolStep(ctx, q, "Add the login to AqBanking", "adduser", "--tokentype=pintan",
		"--bank="+code, "--user="+user, "--customer="+customer, "--server="+server,
		"--username="+user, "--hbciversion=300")
	if err != nil || !ok {
		return nil, err
	}
	users, err := s.users(ctx, q)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		if u.UserID == user && u.BankCode == code {
			return &u, nil
		}
	}
	return nil, fmt.Errorf("aqhbci-tool4 does not list the login %s", user)
}

// tanMethod selects the TAN method, such as BestSign.
func (s *setup) tanMethod(ctx context.Context, q *aqbanking, u *aqUser) error {
	out, err := s.toolOutput(ctx, q, "listitanmodes", "--user="+u.UniqueID)
	if err != nil {
		s.say("No TAN methods: %v", err)
		return nil
	}
	var methods []tanMethod
	for _, m := range parseTanMethods(out) {
		if m.Available {
			methods = append(methods, m)
		}
	}
	if len(methods) == 0 {
		s.say("The bank named no TAN methods yet; aqhbci-tool4 getsysid fetches them.")
		return nil
	}
	// Offered first: the one selected, else one approved in the app
	// (decoupled), which a run of the timer can wait for, else one with a
	// TAN from the app.
	options, initial, rank := []string{}, 0, 0
	for i, m := range methods {
		label := m.ID + ": " + m.Name
		r := 0
		switch {
		case m.Selected:
			label += " (selected)"
			r = 3
		case regexp.MustCompile(`(?i)decoupled|push`).MatchString(m.Name):
			r = 2
		case regexp.MustCompile(`(?i)bestsign|app`).MatchString(m.Name):
			r = 1
		}
		if r > rank {
			initial, rank = i, r
		}
		options = append(options, label)
	}
	i, err := s.q.Choose("Which TAN method? (Postbank: BestSign-Push, approved in the app)", options, initial)
	if err != nil {
		return err
	}
	if !methods[i].Selected {
		if _, err := s.toolStep(ctx, q, "Select "+methods[i].Name, "setitanmode", "--user="+u.UniqueID,
			"--method="+methods[i].ID); err != nil {
			return err
		}
	}
	return s.tanMedium(ctx, q, u)
}

// tanMedium names the device the bank sends approvals to: Postbank answers
// "9210 Name des TAN-Medium erforderlich" without it.
func (s *setup) tanMedium(ctx context.Context, q *aqbanking, u *aqUser) error {
	s.say("\nThe bank may want the name of the device that approves (the TAN medium):")
	s.say("the name your phone has in the BestSign app, as online banking lists it")
	s.say("under the BestSign devices. Copy it exactly; leave it empty to skip.")
	name, err := s.q.Ask("Name of the device", "")
	if err != nil || name == "" {
		return err
	}
	_, err = s.toolStep(ctx, q, "Set the device", "setTanMediumId", "--user="+u.UniqueID, "--tanmediumid="+name)
	return err
}

// mapAccounts asks which YNAB account each bank account goes to; it returns
// whether a credit card is among those mapped.
// syncedAccount is a YNAB account bookings go to, and whether those are of
// a card.
type syncedAccount struct {
	name string
	id   string
	card bool
}

func (s *setup) mapAccounts(ctx context.Context, q *aqbanking, cfg *syncSettings) ([]syncedAccount, error) {
	s.section("3c. Accounts")
	done := pick.Status(s.w, "Reading the accounts of AqBanking…")
	accs, err := q.accounts(ctx)
	done()
	if err != nil {
		return nil, err
	}
	if len(accs) == 0 {
		s.say("AqBanking has no accounts yet: run the steps of 3b again with 'ynab setup'.")
		return nil, nil
	}
	ynabAccs, err := s.a.accounts()
	if err != nil {
		return nil, err
	}
	var open []ynab.Account
	for _, a := range ynabAccs {
		if !a.Closed && !a.Deleted {
			open = append(open, a)
		}
	}
	if cfg.Aqbanking.Accounts == nil {
		cfg.Aqbanking.Accounts = map[string]string{}
	}
	var synced []syncedAccount
	for _, acc := range accs {
		label := acc.ID()
		if acc.Name != "" {
			label += " (" + acc.Name + ")"
		}
		options := make([]string, 0, len(open)+1)
		initial := len(open)
		current := cfg.Aqbanking.ynabAccount(acc)
		for i, a := range open {
			options = append(options, a.Name)
			if strings.EqualFold(a.Name, current) {
				initial = i
			}
		}
		options = append(options, "none: do not sync it")
		i, err := s.q.Choose(fmt.Sprintf("Bank account %s, a %s account: which YNAB account do its bookings go to?",
			label, acc.kindLabel()), options, initial)
		if err != nil {
			return nil, err
		}
		for key := range cfg.Aqbanking.Accounts {
			if aqAccountMatches(acc, key) {
				delete(cfg.Aqbanking.Accounts, key)
			}
		}
		if i == len(open) {
			continue
		}
		a := open[i]
		ok, err := s.offersBookings(ctx, q, acc)
		if err != nil {
			return nil, err
		}
		if !ok {
			s.say("AqBanking offers no bookings of %s, and a sync with it would import nothing:", acc.ID())
			s.say("left out. Run 'ynab setup' again once 'aqbanking-cli accountcmds --aid=%s'", acc.UniqueID)
			s.say("lists getTransactions.")
			continue
		}
		cfg.Aqbanking.Accounts[acc.ID()] = a.Name
		found := false
		for k := range synced {
			if synced[k].name == a.Name {
				synced[k].card, found = synced[k].card || acc.Kind() == "card", true
			}
		}
		if !found {
			synced = append(synced, syncedAccount{name: a.Name, id: a.ID, card: acc.Kind() == "card"})
		}
		if a.DirectImportLinked {
			s.say("YNAB links %s to the bank. Unlink it in YNAB (account settings, Unlink),", a.Name)
			s.say("or both import its bookings.")
		}
	}
	return synced, nil
}

// offersBookings tells whether AqBanking fetches the bookings of acc. Where
// it does not, it offers to set the flag preferCamtDownload, which banks such
// as Postbank want: they send the bookings of a current account only as camt.
func (s *setup) offersBookings(ctx context.Context, q *aqbanking, acc aqAccount) (bool, error) {
	done := pick.Status(s.w, "Checking what AqBanking fetches of "+acc.ID()+"…")
	ok, err := q.fetchesTransactions(ctx, acc)
	done()
	if err != nil || ok || acc.Kind() == "card" {
		return ok, err
	}
	s.say("AqBanking does not fetch the bookings of %s yet. Banks such as Postbank send them", acc.ID())
	s.say("only in the camt format, which the account flag preferCamtDownload asks for.")
	if done, err := s.toolStep(ctx, q, "Ask for camt", "addaccountflags", "--account="+acc.UniqueID,
		"--flags=preferCamtDownload"); err != nil || !done {
		return false, err
	}
	return q.fetchesTransactions(ctx, acc)
}

// matching asks how bookings are matched to what is planned, one group of
// settings after another.
func (s *setup) matching(cfg *syncSettings, synced []syncedAccount) error {
	s.section("3d. Matching")
	s.hint("Enter keeps the value shown. 'ynab setup edit' changes one group of these settings later.")
	s.synced = synced
	if err := s.askMode(cfg); err != nil || cfg.Mode == modePlain {
		return err
	}
	var err error
	if s.finer, err = s.q.Confirm("Go through the finer settings too? Their values suit most plans", false); err != nil {
		return err
	}
	for _, g := range settingGroups[1:] {
		s.say("")
		s.say("%s %s", badge(s.w, g.name), g.about)
		if err := g.ask(s, cfg); err != nil {
			return err
		}
	}
	return cfg.check()
}

// settingGroup is a group of settings asked together.
type settingGroup struct {
	name, about string
	ask         func(*setup, *syncSettings) error
}

// settingGroups are the groups, the mode first: without mode rules there
// are no others.
var settingGroups = []settingGroup{
	{"matching", "who matches bookings to your plan, and who approves them", (*setup).askMode},
	{"bills", "how much bills may differ from what you planned", (*setup).askBills},
	{"shops", "the names of shops, and the category of their bookings", (*setup).askShops},
	{"estimates", "rough amounts that go down as you spend", (*setup).askEstimates},
	{"cards", "reserved purchases, statements and payments of credit cards", (*setup).askCards},
}

// askMode asks who matches the bookings, and whether they are approved.
func (s *setup) askMode(cfg *syncSettings) error {
	modes := []string{
		"sync: finds the planned transaction of each booking, also where amount or date differ a little",
		"YNAB: gets the bookings as from a file and matches only equal amounts",
	}
	initial := 0
	if cfg.Mode == modePlain {
		initial = 1
	}
	i, err := s.q.Choose("Who should match bank bookings to what you planned?", modes, initial)
	if err != nil {
		return err
	}
	if cfg.Approved, err = s.q.Confirm("Approve new bookings right away (no: you review them in YNAB)?", cfg.Approved); err != nil {
		return err
	}
	if i == 1 {
		// The settings of mode rules go back to their defaults: mode plain
		// takes none of them.
		def := defaultSyncSettings()
		cfg.Mode = modePlain
		cfg.MatchDays, cfg.LookBackDays, cfg.Payees, cfg.Memo = def.MatchDays, def.LookBackDays, def.Payees, def.Memo
		cfg.Categories = def.Categories
		cfg.Planned, cfg.Estimates, cfg.Cards, cfg.Reservations = def.Planned, def.Estimates, def.Cards, def.Reservations
		// An account with settings of mode rules keeps going by them.
		for name, sec := range cfg.Accounts {
			m, ok := sec.(map[string]any)
			if !ok || m["mode"] != nil {
				continue
			}
			for _, k := range rulesKeys {
				if _, set := m[k]; set {
					m["mode"] = modeRules
					s.say("Account %s keeps going by mode rules, as its settings are of that mode.", name)
					break
				}
			}
		}
		return cfg.check()
	}
	cfg.Mode = modeRules
	return nil
}

// askBills asks how far a booking may be off the planned transaction it
// stands for.
func (s *setup) askBills(cfg *syncSettings) error {
	days, pct := suggestPlanned(s.histories())
	offer := s.suggest(days, cfg.MatchDays)
	s.hint("Example: 7 lets Netflix planned on 03.12. be the Netflix booking of 09.12.")
	var err error
	if cfg.MatchDays, err = s.askInt("How many days early or late may a bill be booked?", offer, 0); err != nil {
		return err
	}
	if cfg.Planned.Adjust, err = s.q.Confirm("Correct a planned transaction when the bank books another amount?", cfg.Planned.Adjust); err != nil {
		return err
	}
	if cfg.Planned.Adjust {
		offer := s.suggest(pct, cfg.Planned.Tolerance)
		s.hint("Example: 30 lets a bill planned at 100.00 be booked at 70.00 to 130.00.")
		if cfg.Planned.Tolerance, err = s.askInt("How many percent may a bill differ from what you planned?", offer, 0); err != nil {
			return err
		}
	}
	s.hint(`Example: "Strom" becomes "Strom; Abschlag Januar Vertrag 4711" once the bank books it.`)
	if cfg.Memo.Purpose, err = s.q.Confirm("Add the bank's text (Verwendungszweck) to the memo of a planned bill once it is booked?", cfg.Memo.Purpose); err != nil {
		return err
	}
	if !s.finer {
		return nil
	}
	s.hint("Example: 10 lets -49.99 to Amazon on 01.12. be a booking of -49.99 to AMZN Mktp on 10.12.")
	if cfg.Planned.ExactDays, err = s.askInt("How many days apart may a booking of exactly the planned amount be, whatever its payee?", cfg.Planned.ExactDays, 0); err != nil {
		return err
	}
	s.hint(`Example: a planned -60.00 "Fuel" with the memo "match: Aral|Shell" takes the bookings of Aral or Shell.`)
	key, err := s.q.Ask(`Which word in a memo tells sync what bank name to look for ("-" for none)?`, orDash(cfg.Memo.Key))
	if err != nil {
		return err
	}
	if cfg.Memo.Key = key; key == "-" {
		cfg.Memo.Key = ""
	}
	if cfg.Memo.Key != "" {
		s.hint(`Example: 50 lets that -60.00 "match: Aral|Shell" be booked at -30.00 to -90.00.`)
		if cfg.Memo.Tolerance, err = s.askInt("How many percent may the amount differ then?", cfg.Memo.Tolerance, 0); err != nil {
			return err
		}
	}
	return nil
}

// askShops asks for the payment services, and when a booking takes the
// category its shop had last.
func (s *setup) askShops(cfg *syncSettings) error {
	if err := s.askPayPal(cfg); err != nil {
		return err
	}
	if s.finer {
		if err := s.askServices(cfg); err != nil {
			return err
		}
	}
	offer := s.suggest(suggestFactor(s.histories()), cfg.Categories.MaxFactor)
	s.hint("Sync gives a new booking the category its shop had last, unless the amount is unusually high. 0 is no limit.")
	s.hint("Example: with 3, a shop you paid at most 10.00 keeps its category up to 30.00; 100.00 waits for you.")
	var err error
	if cfg.Categories.MaxFactor, err = s.askInt("Up to how many times the highest amount so far may a booking take that category?",
		offer, 0); err != nil {
		return err
	}
	if s.finer {
		s.hint("Example: 1 gives a refund of up to 10.00 the category of a purchase of 10.00; 20.00 waits for you. 0 is no limit.")
		if cfg.Categories.RefundFactor, err = s.askInt("Up to how many times the highest purchase may a refund take its category?", cfg.Categories.RefundFactor, 0); err != nil {
			return err
		}
	}
	return nil
}

// askEstimates asks whether bookings use up estimates, and what marks one.
func (s *setup) askEstimates(cfg *syncSettings) error {
	s.hint("Example: you plan -400.00 Groceries for December; each Groceries booking in December lowers it.")
	var err error
	if cfg.Estimates.Enabled, err = s.q.Confirm("Lower such rough amounts as you spend?", cfg.Estimates.Enabled); err != nil || !cfg.Estimates.Enabled {
		return err
	}
	colors := []string{"red", "orange", "yellow", "green", "blue", "purple", "none: only words in the memo"}
	initial := len(colors) - 1
	for i, c := range colors {
		if c == cfg.Estimates.Flag {
			initial = i
		}
	}
	if len(cfg.Estimates.MemoWords) > 0 {
		s.hint("A memo with one of these words marks one as well: %s.", strings.Join(cfg.Estimates.MemoWords, ", "))
	}
	i, err := s.q.Choose("Which flag do you give such an amount in YNAB?", colors, initial)
	if err != nil {
		return err
	}
	cfg.Estimates.Flag = colors[i]
	if i == len(colors)-1 {
		cfg.Estimates.Flag = ""
	}
	// without a flag, only the words are left
	if s.finer || cfg.Estimates.Flag == "" && len(cfg.Estimates.MemoWords) == 0 {
		text, err := s.q.Ask(`Which words in a memo mark one, comma-separated ("-" for none)?`, orDash(strings.Join(cfg.Estimates.MemoWords, ", ")))
		if err != nil {
			return err
		}
		cfg.Estimates.MemoWords = nil
		for _, w := range strings.Split(text, ",") {
			if w = strings.TrimSpace(w); w != "" && w != "-" {
				cfg.Estimates.MemoWords = append(cfg.Estimates.MemoWords, w)
			}
		}
	}
	if cfg.Estimates.Flag == "" && len(cfg.Estimates.MemoWords) == 0 {
		s.say("Neither a flag nor memo words mark an estimate: estimates are off.")
		cfg.Estimates.Enabled = false
	}
	return nil
}

// askCards asks for reservations, and for the statements of each card.
func (s *setup) askCards(cfg *syncSettings) error {
	var err error
	if cfg.Reservations.Enabled, err = s.q.Confirm("Enter card purchases the bank has only reserved so far?", cfg.Reservations.Enabled); err != nil {
		return err
	}
	if err := cfg.check(); err != nil {
		return err
	}
	for _, acc := range s.synced {
		if !acc.card {
			continue
		}
		s.say("")
		s.say("%s %s", badge(s.w, "card"), paint(s.w, styled("", pAccount(acc.name)), ""))
		eff, err := cfg.forAccount(acc.name, acc.id)
		if err != nil {
			return err
		}
		if eff.Mode == modePlain {
			continue
		}
		if err := s.cardMatching(&eff, s.histories()[acc.name]); err != nil {
			return err
		}
		if cfg.Accounts == nil {
			cfg.Accounts = map[string]any{}
		}
		key := acc.name
		for k := range cfg.Accounts {
			if strings.EqualFold(k, acc.name) || acc.id != "" && strings.EqualFold(k, acc.id) {
				key = k
			}
		}
		sec, err := accountSection(*cfg, eff, cfg.Accounts[key])
		if err != nil {
			return err
		}
		if len(sec) == 0 {
			delete(cfg.Accounts, key)
		} else {
			cfg.Accounts[key] = sec
		}
		if _, err := cfg.forAccount(key); err != nil {
			return err
		}
	}
	return nil
}

// askPayPal asks whether PayPal bookings go by the shop: yes is offered,
// until it was answered once.
func (s *setup) askPayPal(cfg *syncSettings) error {
	services := slices.Clone(cfg.Payees.Services)
	at := slices.IndexFunc(services, func(sv paymentService) bool {
		r, err := sv.rule()
		return err == nil && r.bankName.MatchString("PayPal (Europe) S.a r.l. et Cie, S.C.A.")
	})
	shop := "Nintendo"
	if n, seen := paypalHistory(s.histories()); n > 0 {
		if seen != "" {
			shop = seen
		}
		s.hint("%d of your past bookings were paid with PayPal.", n)
	}
	s.hint("The bank calls each of them PayPal and names the shop only in the text, as in %q.", "Ihr Einkauf bei "+shop)
	paypal, err := s.q.Confirm("Enter purchases paid with PayPal under the name of the shop?", at >= 0 || services == nil)
	if err != nil {
		return err
	}
	switch {
	case paypal && at < 0:
		services = append(services, paypalService)
	case !paypal && at >= 0:
		services = slices.Delete(services, at, at+1)
	}
	if services == nil {
		services = serviceList{} // a no is kept
	}
	cfg.Payees.Services = services
	return nil
}

// askServices asks for more payment services whose bookings go by the shop.
func (s *setup) askServices(cfg *syncSettings) error {
	for _, sv := range cfg.Payees.Services {
		s.say("Payment service: %s, shop: %s", sv.BankName, sv.Shop)
	}
	for {
		s.hint(`Example: "^klarna" with the shop "Purchase at (.+)"; the brackets hold the name of the shop.`)
		name, err := s.q.Ask(`Another service like PayPal: how does its bank name read, as a regular expression ("-" for none)?`, "-")
		if err != nil {
			return err
		}
		if name == "" || name == "-" {
			return nil
		}
		shop, err := s.q.Ask("How does its text name the shop, as a regular expression?", "Ihr Einkauf bei (.+)")
		if err != nil {
			return err
		}
		sv := paymentService{BankName: name, Shop: shop}
		if _, err := sv.rule(); err != nil {
			s.say("%v", err)
			continue
		}
		cfg.Payees.Services = append(slices.Clone(cfg.Payees.Services), sv)
	}
}

// cardMatching asks when the statements of a card close and are paid. h is
// what YNAB holds of the card.
func (s *setup) cardMatching(cfg *syncSettings, h accountHistory) error {
	var err error
	s.hint("Example: with 10, a purchase of 11.12. is on the statement of 10.01.")
	if cfg.Cards.StatementDay, err = s.askInt("On which day of the month does the card statement close, if the bank does not say?", cfg.Cards.StatementDay, 1); err != nil {
		return err
	}
	if s.finer {
		s.hint("Example: 25 takes a transfer into the card up to 04.01. as the payment of the statement of 10.12.")
		if cfg.Cards.PaymentDays, err = s.askInt("How many days after a statement is it paid at the latest?", cfg.Cards.PaymentDays, 1); err != nil {
			return err
		}
	}
	dates, payer := cardPayments(h)
	if g := suggestOffset(dates, cfg.Cards.StatementDay); g.value <= cfg.Cards.PaymentDays && cfg.Cards.PaymentDay == 0 {
		cfg.Cards.PaymentOffsetDays = s.suggest(g, cfg.Cards.PaymentOffsetDays)
	}
	if err := s.askPaymentDate(cfg); err != nil {
		return err
	}
	if len(dates) > 0 {
		s.hint("%d payments of this card are in YNAB, the last of %s.", len(dates), dates[len(dates)-1])
	}
	s.hint("Sync then schedules the payment of each statement, and raises it as you use the card.")
	if cfg.Cards.CreatePayments, err = s.q.Confirm("Should sync plan the next card payments for you?", cfg.Cards.CreatePayments || s.fresh && len(dates) > 0); err != nil {
		return err
	}
	if cfg.Cards.CreatePayments {
		accs, err := s.a.accounts()
		if err != nil {
			return err
		}
		options := []string{"latest: the account that paid the card last"}
		initial := 0
		for _, a := range accs {
			if a.Closed || a.Deleted || a.ID == h.account.ID {
				continue
			}
			options = append(options, a.Name)
			if strings.EqualFold(a.Name, cfg.Cards.PaymentAccount) || s.fresh && cfg.Cards.PaymentAccount == "" && a.ID == payer {
				initial = len(options) - 1
			}
		}
		i, err := s.q.Choose("Which account pays the card?", options, initial)
		if err != nil {
			return err
		}
		cfg.Cards.PaymentAccount = ""
		if i > 0 {
			cfg.Cards.PaymentAccount = options[i]
		}
	}
	if err := s.askEstimateMinimum(cfg); err != nil {
		return err
	}
	return cfg.check()
}

// askPaymentDate asks when the bank takes the payment of a statement: so
// many days after it, or on a day of the month. Tab switches between the
// two.
func (s *setup) askPaymentDate(cfg *syncSettings) error {
	c := &cfg.Cards
	stmt := monthDay(now().Year(), now().Month(), c.StatementDay)
	example := func(offset, day int) string {
		d, ok := dueDate(stmt.Format(time.DateOnly), offset, day)
		if !ok {
			return "the planned date stays"
		}
		return fmt.Sprintf("statement %s, payment %s", stmt.Format("02.01."), d.Format("02.01."))
	}
	var days, dayOfMonth optionView
	days.name, dayOfMonth.name = "days after the statement", "day of the month"
	for n := 0; n <= c.PaymentDays; n++ {
		days.options = append(days.options, fmt.Sprintf("%d: %s", n, example(n, 0)))
	}
	// the days within payment_days of the statement, in any month
	var monthDays []int
	view, initial := 0, min(c.PaymentOffsetDays, c.PaymentDays)
	for k := 1; k <= 31; k++ {
		d := (c.StatementDay+k-1)%31 + 1
		if paymentGap(c.StatementDay, d) > c.PaymentDays {
			continue
		}
		if d == c.PaymentDay {
			view, initial = 1, len(monthDays)
		}
		monthDays = append(monthDays, d)
		dayOfMonth.options = append(dayOfMonth.options, fmt.Sprintf("%d.: %s", d, example(0, d)))
	}
	views := []optionView{days}
	if len(monthDays) > 0 {
		views = append(views, dayOfMonth)
		s.hint("Tab switches between days after the statement and a day of the month; the payment moves to the next working day.")
	}
	v, i, err := s.q.ChooseView("When does the bank collect the payment?", views, view, initial)
	if err != nil {
		return err
	}
	c.PaymentOffsetDays, c.PaymentDay = 0, 0
	if v == 0 {
		c.PaymentOffsetDays = i
	} else {
		c.PaymentDay = monthDays[i]
	}
	return nil
}

// askEstimateMinimum asks the least the payment of a statement still
// running is planned at.
func (s *setup) askEstimateMinimum(cfg *syncSettings) error {
	c := &cfg.Cards
	options := []string{
		"none: only what is booked so far",
		"average: at least the average of the last statements",
		"median: at least a typical statement; a single big month weighs less",
	}
	initial := 0
	switch c.EstimateMinimum {
	case estimateAverage:
		initial = 1
	case estimateMedian:
		initial = 2
	}
	s.hint("Example: on 12.12. the card holds 130.00 for the statement of 10.01.; the last statements were 1200.00, 1400.00, 1350.00:")
	s.hint("with average, its payment is planned at 1316.67, until the bookings make it more.")
	i, err := s.q.Choose("How much should sync plan for a statement that is still running?", options, initial)
	if err != nil {
		return err
	}
	c.EstimateMinimum = []string{"", estimateAverage, estimateMedian}[i]
	if c.EstimateMinimum != "" && s.finer {
		if c.EstimateMonths, err = s.askInt("How many past statements should count for that?", c.EstimateMonths, 1); err != nil {
			return err
		}
	}
	return nil
}

// matchingKeys are the settings setup asks for each card.
var matchingKeys = []string{"cards.statement_day", "cards.payment_days", "cards.payment_offset_days",
	"cards.payment_day", "cards.create_payments", "cards.payment_account", "cards.estimate_minimum",
	"cards.estimate_months"}

// accountSection is the section of an account under accounts with the
// settings eff of it: old, but for the settings asked, which it holds where
// they differ from those of all accounts in top. One by mode plain holds no
// settings of mode rules.
func accountSection(top, eff syncSettings, old any) (map[string]any, error) {
	toMap := func(v any) (map[string]any, error) {
		data, err := yaml.Marshal(v)
		if err != nil {
			return nil, err
		}
		m := map[string]any{}
		return m, yaml.Unmarshal(data, &m)
	}
	top.Accounts, eff.Accounts = nil, nil
	tm, err := toMap(top)
	if err != nil {
		return nil, err
	}
	em, err := toMap(eff)
	if err != nil {
		return nil, err
	}
	sec := map[string]any{}
	if old != nil {
		if sec, err = toMap(old); err != nil {
			return nil, err
		}
	}
	get := func(m map[string]any, path string) (any, bool) {
		parts := strings.Split(path, ".")
		for _, p := range parts[:len(parts)-1] {
			sub, ok := m[p].(map[string]any)
			if !ok {
				return nil, false
			}
			m = sub
		}
		v, ok := m[parts[len(parts)-1]]
		return v, ok
	}
	for _, path := range matchingKeys {
		parts := strings.Split(path, ".")
		parent := sec
		if len(parts) == 2 {
			sub, ok := sec[parts[0]].(map[string]any)
			if !ok {
				sub = map[string]any{}
			}
			sec[parts[0]], parent = sub, sub
		}
		key := parts[len(parts)-1]
		ev, _ := get(em, path)
		tv, _ := get(tm, path)
		if fmt.Sprint(ev) == fmt.Sprint(tv) {
			delete(parent, key)
		} else {
			parent[key] = ev
		}
		if len(parts) == 2 && len(parent) == 0 {
			delete(sec, parts[0])
		}
	}
	if eff.Mode == modePlain {
		for _, k := range rulesKeys {
			delete(sec, k)
		}
	}
	return sec, nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func (s *setup) askInt(prompt string, def, min int) (int, error) {
	for {
		v, err := s.q.Ask(prompt, strconv.Itoa(def))
		if err != nil {
			return 0, err
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err == nil && n >= min {
			return n, nil
		}
		s.say("Give a whole number of at least %d.", min)
	}
}

// saveSync writes the settings that differ from the defaults to sync.yaml.
func (s *setup) saveSync(path string, cfg syncSettings) error {
	data, err := syncSettingsYAML(cfg)
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(path); err == nil && !bytes.Equal(old, data) && !s.backedUp {
		if err := writeFileAtomic(path+".bak", old, 0o600); err != nil {
			return err
		}
		s.backedUp = true
		s.say("The old %s is kept as %s.bak.", filepath.Base(path), filepath.Base(path))
	}
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return err
	}
	s.say("Settings stored in %s.", path)
	return nil
}

const syncYAMLHeader = `# Settings of 'ynab transactions sync', as far as they differ from the
# defaults. 'ynab transactions sync --show-config' prints all of them, and
# 'ynab transactions sync --help' tells what they do.
`

// syncSettingsYAML is the YAML of the settings that differ from the
// defaults, in the order of the settings.
func syncSettingsYAML(cfg syncSettings) ([]byte, error) {
	toSlice := func(v any) (yaml.MapSlice, error) {
		data, err := yaml.Marshal(v)
		if err != nil {
			return nil, err
		}
		var ms yaml.MapSlice
		err = yaml.UnmarshalWithOptions(data, &ms, yaml.UseOrderedMap())
		return ms, err
	}
	cur, err := toSlice(cfg)
	if err != nil {
		return nil, err
	}
	def, err := toSlice(defaultSyncSettings())
	if err != nil {
		return nil, err
	}
	diff, _ := diffYAML(cur, def)
	out := []byte(syncYAMLHeader)
	if ms, ok := diff.(yaml.MapSlice); ok && len(ms) > 0 {
		data, err := yaml.Marshal(ms)
		if err != nil {
			return nil, err
		}
		out = append(out, data...)
	}
	return out, nil
}

// diffYAML returns what of cur differs from def, and whether anything does.
func diffYAML(cur, def any) (any, bool) {
	cm, ok := cur.(yaml.MapSlice)
	if !ok {
		if fmt.Sprint(cur) == fmt.Sprint(def) {
			return nil, false
		}
		return cur, true
	}
	dm, _ := def.(yaml.MapSlice)
	var out yaml.MapSlice
	for _, item := range cm {
		var dv any
		for _, d := range dm {
			if fmt.Sprint(d.Key) == fmt.Sprint(item.Key) {
				dv = d.Value
			}
		}
		if v, changed := diffYAML(item.Value, dv); changed {
			if _, isMap := item.Value.(yaml.MapSlice); isMap {
				// a map whose keys are data, not settings, is kept whole
				if k := fmt.Sprint(item.Key); k == "accounts" || k == "aliases" {
					v = item.Value
				}
			}
			out = append(out, yaml.MapItem{Key: item.Key, Value: v})
		}
	}
	return out, len(out) > 0
}

// tryDryRun offers a dry run of the sync.
func (s *setup) tryDryRun(ctx context.Context, cfg syncSettings) error {
	s.section("3e. First sync")
	s.say("The first sync starts after the last transaction you reconciled. In a review, you")
	s.say("approve each change: which transactions the bookings book, which are entered new,")
	s.say("linked to one you pick, or ignored for good. A dry run only shows what sync would do.")
	s.hint("AqBanking asks for your PIN.")
	options := []string{"review: run the first sync, approving each change", "dry run: show what sync would do", "skip: not now"}
	if cfg.Mode == modePlain {
		options = options[1:]
	}
	i, err := s.q.Choose("How should the first sync go?", options, 0)
	if err != nil {
		return err
	}
	if cfg.Mode == modePlain {
		i++
	}
	var extra string
	switch i {
	case 0:
		extra = "--review"
	case 1:
		extra = "--dry-run"
	default:
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	env := os.Environ()
	if s.tokenSource != secret.SourceEnv {
		// a token in the environment goes over the one setup took
		env = withoutEnv(env, envToken)
	}
	if err := runAttachedEnv(ctx, env, exe, s.syncArgs(s.givenTokenFile(), extra)...); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return err
		}
		s.say("The sync failed; fix what it says, then run 'ynab transactions sync %s'.", extra)
	}
	return nil
}

func (s *setup) syncArgs(tokenFile string, extra ...string) []string {
	var args []string
	if s.plan != "" {
		args = append(args, "--plan="+s.plan)
	}
	if tokenFile != "" {
		args = append(args, "--token-file="+tokenFile)
	}
	args = append(args, "transactions", "sync")
	if s.syncConfig != "" {
		args = append(args, "--config="+s.syncConfig)
	}
	return append(args, extra...)
}

// givenTokenFile is the file --token-file named, where the token came from
// it; "" otherwise.
func (s *setup) givenTokenFile() string {
	if s.tokenSource != secret.SourceFile || s.a.tokenFile == "" || s.a.tokenFile == "-" {
		return ""
	}
	if abs, err := filepath.Abs(s.a.tokenFile); err == nil {
		return abs
	}
	return s.a.tokenFile
}
