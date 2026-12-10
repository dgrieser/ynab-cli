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
			synced = append(synced, syncedAccount{name: a.Name, card: acc.Kind() == "card"})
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

// matching asks how bookings are matched to what is planned: for all
// accounts, but the statements of each card.
func (s *setup) matching(cfg *syncSettings, synced []syncedAccount) error {
	s.section("3d. Matching")
	s.hint("Enter keeps the value shown. 'ynab transactions sync --help' explains all settings.")
	modes := []string{
		"rules: sync matches bookings itself, to planned and scheduled transactions and reservations, by the rules asked next",
		"plain: bookings go in as from a file; YNAB matches them and applies its rename rules, sync does nothing else",
	}
	initial := 0
	if cfg.Mode == modePlain {
		initial = 1
	}
	i, err := s.q.Choose("How should sync enter the bookings?", modes, initial)
	if err != nil {
		return err
	}
	if i == 1 {
		if cfg.Approved, err = s.q.Confirm("Approve imported bookings right away (else they wait for review)?", cfg.Approved); err != nil {
			return err
		}
		// The settings of mode rules go back to their defaults: mode plain
		// takes none of them.
		def := defaultSyncSettings()
		cfg.Mode = modePlain
		cfg.MatchDays, cfg.LookBackDays, cfg.Payees, cfg.Memo = def.MatchDays, def.LookBackDays, def.Payees, def.Memo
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
	s.hint("Space switches; a booked planned transaction takes, e.g., -52.30 booked on 05.12. for -50.00 planned on 03.12.")
	on, err := s.q.Switches("What should sync do?", []string{
		"Approve bookings right away (else they wait for review)",
		"Planned transactions take the amount and date the bank booked",
		"Enter what the bank only reserved, uncleared",
		"Bookings use up estimates (outflows marked as such)",
	}, []bool{cfg.Approved, cfg.Planned.Adjust, cfg.Reservations.Enabled, cfg.Estimates.Enabled})
	if err != nil {
		return err
	}
	cfg.Approved, cfg.Planned.Adjust, cfg.Reservations.Enabled, cfg.Estimates.Enabled = on[0], on[1], on[2], on[3]
	s.hint("Example: 7 lets Netflix planned on 03.12. take the Netflix booking of 09.12.")
	if cfg.MatchDays, err = s.askInt("Days a booking and the planned transaction it stands for may be apart", cfg.MatchDays, 0); err != nil {
		return err
	}
	s.hint("Example: 10 lets an open -49.99 to Amazon on 01.12. take a booking of -49.99 to AMZN Mktp on 10.12.")
	if cfg.Planned.ExactDays, err = s.askInt("Days a booking and an open transaction of its amount, any payee, may be apart", cfg.Planned.ExactDays, 0); err != nil {
		return err
	}
	if cfg.Planned.Adjust {
		s.hint("Example: 30 lets a planned -100.00 to Stadtwerke take a Stadtwerke booking from -70.00 to -130.00.")
		if cfg.Planned.Tolerance, err = s.askInt("Percent the booked amount may differ from the planned one", cfg.Planned.Tolerance, 0); err != nil {
			return err
		}
	}
	s.hint(`Example: a planned -60.00 "Fuel" with the memo "match: Aral|Shell" takes the bookings of Aral or Shell.`)
	key, err := s.q.Ask(`Memo key that picks out bookings, as in "match: Aral|Shell" ("-" for none)`, orDash(cfg.Memo.Key))
	if err != nil {
		return err
	}
	if cfg.Memo.Key = key; key == "-" {
		cfg.Memo.Key = ""
	}
	if cfg.Memo.Key != "" {
		s.hint(`Example: 50 lets that -60.00 "match: Aral|Shell" take bookings from -30.00 to -90.00.`)
		if cfg.Memo.Tolerance, err = s.askInt("Percent the amount may differ for a booking the memo key picks out", cfg.Memo.Tolerance, 0); err != nil {
			return err
		}
	}
	if cfg.Estimates.Enabled {
		colors := []string{"red", "orange", "yellow", "green", "blue", "purple", "none: memo words only"}
		initial := len(colors) - 1
		for i, c := range colors {
			if c == cfg.Estimates.Flag {
				initial = i
			}
		}
		s.hint("Example: -400.00 Groceries for December, flagged or with \"Schätzung\" in its memo:")
		s.hint("each Groceries booking in December lowers it, and the booking takes its place.")
		i, err := s.q.Choose("Which flag marks an estimate?", colors, initial)
		if err != nil {
			return err
		}
		cfg.Estimates.Flag = colors[i]
		if i == len(colors)-1 {
			cfg.Estimates.Flag = ""
		}
		words, err := s.q.Ask(`Memo words that mark an estimate, comma-separated ("-" for none)`, orDash(strings.Join(cfg.Estimates.MemoWords, ", ")))
		if err != nil {
			return err
		}
		cfg.Estimates.MemoWords = nil
		for _, w := range strings.Split(words, ",") {
			if w = strings.TrimSpace(w); w != "" && w != "-" {
				cfg.Estimates.MemoWords = append(cfg.Estimates.MemoWords, w)
			}
		}
		if cfg.Estimates.Flag == "" && len(cfg.Estimates.MemoWords) == 0 {
			s.say("Neither a flag nor memo words mark an estimate: estimates are off.")
			cfg.Estimates.Enabled = false
		}
	}
	if err := cfg.check(); err != nil {
		return err
	}
	// Each card has its statements.
	for _, acc := range synced {
		if !acc.card {
			continue
		}
		s.say("")
		s.say("%s %s", badge(s.w, "card"), paint(s.w, styled("", pAccount(acc.name)), ""))
		eff, err := cfg.forAccount(acc.name)
		if err != nil {
			return err
		}
		if eff.Mode == modePlain {
			continue
		}
		if err := s.cardMatching(&eff); err != nil {
			return err
		}
		if cfg.Accounts == nil {
			cfg.Accounts = map[string]any{}
		}
		key := acc.name
		for k := range cfg.Accounts {
			if strings.EqualFold(k, acc.name) {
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

// cardMatching asks when the statements of a card close and are paid.
func (s *setup) cardMatching(cfg *syncSettings) error {
	var err error
	s.hint("Example: 10 bills purchases up to 10.12. on the statement of 10.12., later ones on that of 10.01.")
	if cfg.Cards.StatementDay, err = s.askInt("Day of the month the statements close (where the bank does not say)", cfg.Cards.StatementDay, 1); err != nil {
		return err
	}
	s.hint("Example: 25 takes a transfer into the card up to 04.01. as the payment of the statement of 10.12.")
	if cfg.Cards.PaymentDays, err = s.askInt("Days after a statement its payment is planned at most", cfg.Cards.PaymentDays, 1); err != nil {
		return err
	}
	if err := s.askPaymentDate(cfg); err != nil {
		return err
	}
	s.hint("Example: on 11.12. no payment is planned for the statement of 10.01.: sync schedules one, and makes it grow with the bookings.")
	if cfg.Cards.CreatePayments, err = s.q.Confirm("Plan the payment of a statement where none is planned?", cfg.Cards.CreatePayments); err != nil {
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
			if a.Closed || a.Deleted {
				continue
			}
			options = append(options, a.Name)
			if strings.EqualFold(a.Name, cfg.Cards.PaymentAccount) {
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
	v, i, err := s.q.ChooseView("When does the bank take the payment of a statement?", views, view, initial)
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
		"none: what is booked so far",
		"average: of what the card was used for in the last statements",
		"median: the same, but a single big month weighs less",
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
	i, err := s.q.Choose("Least the payment of a statement still running is planned at", options, initial)
	if err != nil {
		return err
	}
	c.EstimateMinimum = []string{"", estimateAverage, estimateMedian}[i]
	if c.EstimateMinimum != "" {
		if c.EstimateMonths, err = s.askInt("How many statements to look back on", c.EstimateMonths, 1); err != nil {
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
