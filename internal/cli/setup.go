package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/mittwald/cli-kit/browser"
	"github.com/mittwald/cli-kit/spinner"
	"github.com/mittwald/cli-kit/theme"

	"github.com/mittwald/cli-kit/secret"
	"github.com/mittwald/cli-kit/term"
	"github.com/spf13/cobra"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

func (a *app) setupCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Set up ynab step by step: token, default plan, sync of bank accounts",
		Long: `Set up ynab step by step. It asks for:

  1. the personal access token, checks it and stores it in the keyring;
  2. the plan to use by default ('ynab plans use');
  3. whether to sync bank accounts and credit cards ('ynab transactions sync'),
     and if so:
     - tells how to install AqBanking 6.5.6 or later, where it is missing;
     - sets up the bank user with aqhbci-tool4: the bank asks for the PIN
       and an approval in the banking app, which you give to aqhbci-tool4;
     - which YNAB account each bank account goes to;
     - how bookings are matched to what is planned in YNAB;
     - tries a dry run;
     - installs a systemd timer that syncs on its own, with the PIN in a
       file only you can read;
  4. if you like, the overdraft and card limits of your accounts.

Every step shows what it is going to do first, and can be skipped. Commands
that need root, such as installing a package, are shown for you to run.
Answers that are already set are offered as the defaults, so running it again
changes only what you change. 'ynab setup edit' changes one group of the
settings of the sync without the other steps.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := a.newSetup(cmd)
			if err != nil {
				return err
			}
			err = s.run(a.ctx)
			if errors.Is(err, errSetupCancelled) {
				_, _ = fmt.Fprintln(a.out, "\nSetup cancelled. What was done so far is kept; run 'ynab setup' again to go on.")
				return nil
			}
			return err
		},
	}
	cmd.AddCommand(a.setupEditCommand())
	return cmd
}

// newSetup asks on the terminal, or reads the answers line by line.
func (a *app) newSetup(cmd *cobra.Command) (*setup, error) {
	if a.tokenFile == "-" {
		return nil, errors.New("setup reads its answers from stdin: give the token with --token-file FILE, or when it asks")
	}
	var q asker
	if term.Interactive(os.Stdin, os.Stdout) {
		q = termAsker{in: os.Stdin, out: os.Stdout}
	} else {
		q = newLineAsker(cmd.InOrStdin(), a.out)
	}
	return &setup{a: a, q: q, w: a.out, hbciTool: "", systemctl: "systemctl", loginctl: "loginctl"}, nil
}

// setup is one run of 'ynab setup'.
type setup struct {
	a *app
	q asker
	w io.Writer

	// hbciTool, systemctl and loginctl are the programs it runs; hbciTool
	// "" for aqhbci-tool4 next to aqbanking-cli.
	hbciTool, systemctl, loginctl string

	token       string
	tokenSource secret.Source
	// syncConfig is the file of the settings of sync; backedUp tells that
	// it was kept as it was before setup changed it.
	syncConfig string
	backedUp   bool
	plan       string // id, or "last-used"
	// login is the user of AqBanking the bank accounts were set up with.
	login *aqUser
	// synced are the accounts sync fills, history what YNAB holds of them
	// once it was read; finer asks the settings few change as well. fresh
	// tells that the sync was never set up before.
	synced  []syncedAccount
	history map[string]accountHistory
	finer   bool
	fresh   bool
}

func (s *setup) say(format string, args ...any) {
	_, _ = fmt.Fprintf(s.w, format+"\n", args...)
}

// section starts a step: its number as a badge, then its title.
func (s *setup) section(title string) {
	num, name, ok := strings.Cut(title, ". ")
	if !ok {
		s.say("\n%s", theme.Active().Title.For(s.w).Paint(title))
		return
	}
	s.say("\n%s %s", badge(s.w, num), theme.Active().Title.For(s.w).Paint(name))
}

// hint writes a line of help, receding.
func (s *setup) hint(format string, args ...any) {
	s.say("%s", theme.Active().Muted.For(s.w).Paint(fmt.Sprintf(format, args...)))
}

func (s *setup) run(ctx context.Context) error {
	s.say("%s", badge(s.w, "ynab setup"))
	s.hint("Each step can be skipped; Esc or Ctrl-C ends it.")
	if err := s.stepToken(); err != nil {
		return err
	}
	if err := s.stepPlan(); err != nil {
		return err
	}
	if err := s.stepSync(ctx); err != nil {
		return err
	}
	if err := s.stepLimits(); err != nil {
		return err
	}
	s.say("\nDone. 'ynab --help' lists the commands.")
	return nil
}

// stepToken makes sure there is a token the API accepts.
func (s *setup) stepToken() error {
	s.section("1. Access token")
	r := s.a.tokenResolver()
	if token, source, err := r.Lookup(); err == nil {
		from := map[secret.Source]string{secret.SourceFile: "--token-file", secret.SourceEnv: envToken,
			secret.SourceStore: "the keyring"}[source]
		user, err := s.a.newClient(token).GetUser(s.a.ctx)
		if err == nil {
			s.say("The token from %s works (user %s).", from, user.ID)
			keep := true
			if source == secret.SourceStore {
				if keep, err = s.q.Confirm("Keep it?", true); err != nil {
					return err
				}
			}
			if keep {
				s.useToken(token, source)
				return nil
			}
		} else {
			s.say("The token from %s does not work: %v", from, err)
			if source == secret.SourceEnv {
				s.say("Unset %s to use a stored token instead.", envToken)
			}
		}
	}
	s.say("Create a personal access token at %s", tokenURL)
	s.say("(Developer Settings, New Token) and paste it here.")
	if _, ok := s.q.(termAsker); ok {
		open, err := s.q.Confirm("Open the page in your browser?", true)
		if err != nil {
			return err
		}
		if open {
			if err := browser.Open(s.a.ctx, tokenURL); err != nil {
				s.say("The browser cannot be opened: %v", err)
			}
		}
	}
	for {
		token, err := s.q.Secret("YNAB personal access token")
		if err != nil {
			return err
		}
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		user, err := s.a.newClient(token).GetUser(s.a.ctx)
		if err != nil {
			s.say("The API did not accept it: %v", err)
			again, err := s.q.Confirm("Try another token?", true)
			if err != nil {
				return err
			}
			if !again {
				return errors.New("no working access token")
			}
			continue
		}
		if err := r.Save(token); err != nil {
			return fmt.Errorf("store the token: %w", err)
		}
		s.say("Token of user %s stored.", user.ID)
		s.useToken(token, secret.SourceStore)
		return nil
	}
}

func (s *setup) useToken(token string, source secret.Source) {
	s.token, s.tokenSource = token, source
	s.a.client = s.a.newClient(token)
}

// stepPlan sets the default plan.
func (s *setup) stepPlan() error {
	s.section("2. Default plan")
	cfg, err := loadAppConfig()
	if err != nil {
		return err
	}
	res, err := s.a.client.GetPlans(s.a.ctx, false)
	if err != nil {
		return err
	}
	options := make([]string, 0, len(res.Plans)+1)
	initial := len(res.Plans)
	for i, p := range res.Plans {
		label := p.Name
		if p.ID == cfg.Plan {
			label += " (default now)"
			initial = i
		}
		options = append(options, label)
	}
	options = append(options, "none: the plan used last in YNAB")
	i, err := s.q.Choose("Which plan should commands use when --plan names none?", options, initial)
	if err != nil {
		return err
	}
	if i == len(res.Plans) {
		cfg.Plan, cfg.PlanName = "", ""
		// named, so that YNAB_PLAN cannot stand in for it in the sync run
		s.plan = ynab.LastUsedPlan
		s.a.planID = ynab.LastUsedPlan
	} else {
		p := res.Plans[i]
		cfg.Plan, cfg.PlanName = p.ID, p.Name
		s.plan = p.ID
		s.a.planID = p.ID
	}
	path, err := saveAppConfig(cfg)
	if err != nil {
		return err
	}
	if cfg.Plan == "" {
		s.say("Commands use the plan used last (%s).", path)
	} else {
		s.say("Default plan %s stored in %s.", cfg.PlanName, path)
	}
	return nil
}

// runAttached runs a program on the terminal, so it can ask for the PIN.
func runAttached(ctx context.Context, name string, args ...string) error {
	return runAttachedEnv(ctx, os.Environ(), name, args...)
}

func runAttachedEnv(ctx context.Context, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(env, "LC_ALL=C", "LANGUAGE=")
	return cmd.Run()
}

// withoutEnv is env without the variable name.
func withoutEnv(env []string, name string) []string {
	var out []string
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	return out
}

// showCommand prints a command line the way a shell takes it.
func showCommand(name string, args ...string) string {
	parts := []string{shellQuote(name)}
	for _, a := range args {
		parts = append(parts, shellQuote(a))
	}
	return strings.Join(parts, " ")
}

func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		safe := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@,+%~", r)
		return !safe
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// tokenURL is where access tokens are created.
const tokenURL = "https://app.ynab.com/settings/developer"

// wait shows on a terminal that something takes a while, until the function
// it returns is called; calling it again does nothing.
func (s *setup) wait(text string) func() {
	f, ok := s.w.(*os.File)
	if !ok || !term.IsTerminal(f) {
		return func() {}
	}
	return spinner.Start(f, text, spinner.Options{}).Stop
}
