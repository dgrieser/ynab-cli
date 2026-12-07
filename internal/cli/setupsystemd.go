package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/mittwald/cli-kit/secret"
)

// The units of the systemd service that syncs on its own.
const (
	syncUnit  = "ynab-sync.service"
	syncTimer = "ynab-sync.timer"
)

// stepSystemd sets up a systemd timer that runs the sync.
func (s *setup) stepSystemd(ctx context.Context, path string, cfg *syncSettings) error {
	s.section("3f. Sync on its own")
	if runtime.GOOS != "linux" {
		return nil
	}
	if _, err := exec.LookPath(s.systemctl); err != nil {
		s.say("No systemd here; run 'ynab transactions sync' from cron or by hand instead.")
		return nil
	}
	s.say("A systemd timer can run the sync on a schedule, without you. It then cannot")
	s.say("ask for anything: the PIN comes from a file, and a run for which the bank wants")
	s.say("an approval in the banking app fails; then run 'ynab transactions sync' by hand.")
	ok, err := s.q.Confirm("Set up the timer?", true)
	if err != nil || !ok {
		return err
	}
	dir, err := configDir()
	if err != nil {
		return err
	}

	if err := s.pinFile(dir, cfg); err != nil {
		return err
	}
	if err := absolutePaths(&cfg.Aqbanking); err != nil {
		return err
	}
	if err := s.saveSync(path, *cfg); err != nil {
		return err
	}
	tokenFile, ok, err := s.tokenFile(dir)
	if err != nil {
		return err
	}
	if !ok {
		s.say("Without a token the service cannot log in to YNAB: no timer set up.")
		return nil
	}

	schedules := []struct{ label, calendar string }{
		{"every day at 06:00", "*-*-* 06:00:00"},
		{"twice a day, at 06:00 and 18:00", "*-*-* 06,18:00:00"},
		{"every 4 hours", "*-*-* 00/4:00:00"},
		{"every hour", "hourly"},
	}
	options := []string{}
	for _, sc := range schedules {
		options = append(options, sc.label)
	}
	options = append(options, "another time (an OnCalendar expression of systemd)")
	i, err := s.q.Choose("When should it run?", options, 1)
	if err != nil {
		return err
	}
	calendar := ""
	if i < len(schedules) {
		calendar = schedules[i].calendar
	} else {
		for calendar == "" {
			if calendar, err = s.q.Ask("OnCalendar (see 'man systemd.time')", "*-*-* 07:30:00"); err != nil {
				return err
			}
			if out, err := exec.CommandContext(ctx, "systemd-analyze", "calendar", calendar).CombinedOutput(); err != nil {
				s.say("systemd does not take it: %s", strings.TrimSpace(string(out)))
				calendar = ""
			}
		}
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	unitDir, err := systemdUserDir()
	if err != nil {
		return err
	}
	service := syncServiceUnit(exe, s.syncArgs(tokenFile), serviceEnv())
	timer := syncTimerUnit(calendar)
	for name, content := range map[string]string{syncUnit: service, syncTimer: timer} {
		if err := writeFileAtomic(filepath.Join(unitDir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	s.say("Wrote %s and %s to %s.", syncUnit, syncTimer, unitDir)

	reload := []string{"--user", "daemon-reload"}
	enable := []string{"--user", "enable", "--now", syncTimer}
	s.say("\nStart the timer:\n  %s\n  %s", showCommand(s.systemctl, reload...), showCommand(s.systemctl, enable...))
	if ok, err := s.q.Confirm("Run these now?", true); err != nil {
		return err
	} else if ok {
		for _, args := range [][]string{reload, enable} {
			if err := runAttached(ctx, s.systemctl, args...); err != nil {
				s.say("It failed: %v", err)
				break
			}
		}
	}
	if err := s.linger(ctx); err != nil {
		return err
	}
	s.say("\nSee when it runs next:  systemctl --user list-timers %s", syncTimer)
	s.say("Run it now:             systemctl --user start %s", syncUnit)
	s.say("See what it did:        journalctl --user -u %s", syncUnit)
	return nil
}

// pinFile stores the PIN of the login in a file for AqBanking, where the
// user wants that.
func (s *setup) pinFile(dir string, cfg *syncSettings) error {
	if cfg.Aqbanking.PinFile != "" {
		if _, err := os.Stat(expandHome(cfg.Aqbanking.PinFile)); err == nil {
			keep, err := s.q.Confirm(fmt.Sprintf("Keep the PIN file %s?", cfg.Aqbanking.PinFile), true)
			if err != nil || keep {
				return err
			}
		}
	}
	if s.login == nil {
		s.say("Without a login chosen in 3b, no PIN file can be written; the timer then fails")
		s.say("where the bank asks for the PIN.")
		return nil
	}
	s.say("AqBanking reads the PIN from a file only you can read. Anyone who can read")
	s.say("your files, or a backup of them, can then log in to your bank: transfers still")
	s.say("need an approval in the banking app.")
	ok, err := s.q.Confirm("Store the PIN in a file?", true)
	if err != nil || !ok {
		return err
	}
	var pin string
	for {
		if pin, err = s.q.Secret("PIN of " + s.login.UserID); err != nil {
			return err
		}
		if pin != "" && !strings.ContainsAny(pin, "\"\\\r\n") {
			break
		}
		s.say("The PIN must not be empty, nor hold quotes, backslashes or line breaks.")
	}
	path := filepath.Join(dir, "aqbanking.pin")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	content := pinFileContent(readIfThere(path), s.login.BankCode, s.login.UserID, pin)
	if err := secret.WriteFile(path, []byte(content)); err != nil {
		return err
	}
	cfg.Aqbanking.PinFile = path
	s.say("PIN stored in %s.", path)
	return nil
}

// absolutePaths makes the paths of the settings absolute, and finds the
// program on the PATH: the service has neither the PATH of the shell nor its
// working directory.
func absolutePaths(s *aqbankingSettings) error {
	if !strings.ContainsRune(s.Command, os.PathSeparator) {
		found, err := exec.LookPath(s.Command)
		if err != nil {
			return err
		}
		s.Command = found
	}
	for _, p := range []*string{&s.Command, &s.ConfigDir, &s.PinFile} {
		if *p == "" || strings.HasPrefix(*p, "~/") {
			continue
		}
		abs, err := filepath.Abs(*p)
		if err != nil {
			return err
		}
		*p = abs
	}
	return nil
}

// pinFileContent is the PIN file of AqBanking old with the PIN of a login
// set, and those of the other logins kept.
func pinFileContent(old, bankCode, userID, pin string) string {
	key := "PIN_" + bankCode + "_" + userID
	var out []string
	for _, line := range strings.Split(old, "\n") {
		name, _, _ := strings.Cut(line, "=")
		if strings.TrimSpace(line) == "" || strings.TrimSpace(name) == key {
			continue
		}
		out = append(out, line)
	}
	out = append(out, fmt.Sprintf("%s = \"%s\"", key, pin))
	return strings.Join(out, "\n") + "\n"
}

func readIfThere(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// tokenFile returns the file the service reads the token from, "" for the
// keyring; false where the service would have no token.
func (s *setup) tokenFile(dir string) (string, bool, error) {
	if f := s.givenTokenFile(); f != "" {
		return f, true, nil
	}
	inKeyring := false
	if s.tokenSource != secret.SourceStore {
		if s.tokenSource == secret.SourceEnv {
			s.say("The token comes from %s, which the service does not see.", envToken)
		}
	} else {
		// Where there is no keyring, the token is in a file of the file
		// store: name it, since the service may see another
		// XDG_CONFIG_HOME.
		if files, err := secret.NewFileStore(appName); err == nil {
			if v, err := files.Get("token"); err == nil && v == s.token {
				if abs, err := filepath.Abs(filepath.Join(files.Dir, "token")); err == nil {
					return abs, true, nil
				}
			}
		}
		inKeyring = true
		s.say("The token is in the keyring, which is locked while you are not logged in.")
	}
	ok, err := s.q.Confirm("Give the service a copy of the token in a file only you can read?", true)
	if err != nil {
		return "", false, err
	}
	if !ok {
		// From the keyring, the service gets the token while you are
		// logged in.
		return "", inKeyring, nil
	}
	path := filepath.Join(dir, "token")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	if err := secret.WriteFile(path, []byte(s.token+"\n")); err != nil {
		return "", false, err
	}
	s.say("Token stored in %s.", path)
	return path, true, nil
}

// linger lets the timer run while the user is not logged in.
func (s *setup) linger(ctx context.Context) error {
	u, err := user.Current()
	if err != nil {
		return nil
	}
	out, err := exec.CommandContext(ctx, s.loginctl, "show-user", u.Username, "--property=Linger", "--value").Output()
	if err == nil && strings.TrimSpace(string(out)) == "yes" {
		return nil
	}
	s.say("\nThe timer runs only while you are logged in, unless systemd keeps your")
	s.say("services running (linger):\n  %s", showCommand(s.loginctl, "enable-linger", u.Username))
	ok, err := s.q.Confirm("Run it now?", true)
	if err != nil || !ok {
		return err
	}
	if err := runAttached(ctx, s.loginctl, "enable-linger", u.Username); err != nil {
		s.say("It failed (%v); run it with sudo.", err)
	}
	return nil
}

// systemdUserDir is where the units of the user go.
func systemdUserDir() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(dir), "systemd", "user"), nil
}

// syncServiceUnit is the service that runs exe with args, with env: the
// variables of the directories ynab uses, as set up.
func syncServiceUnit(exe string, args, env []string) string {
	parts := []string{systemdQuote(exe)}
	for _, a := range args {
		parts = append(parts, systemdQuote(a))
	}
	environment := ""
	for _, kv := range env {
		environment += "Environment=" + systemdEnvQuote(kv) + "\n"
	}
	return fmt.Sprintf(`[Unit]
Description=Import bank bookings into YNAB (ynab transactions sync)
Wants=network-online.target
After=network-online.target

[Service]
Type=oneshot
%sExecStart=%s
`, environment, strings.Join(parts, " "))
}

// serviceEnv are the variables of the directories ynab uses that are set
// here, so the service uses the same: the pending changes of a sync stopped
// halfway are in the state directory.
func serviceEnv() []string {
	var env []string
	for _, name := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
		if v := os.Getenv(name); v != "" {
			if abs, err := filepath.Abs(v); err == nil {
				v = abs
			}
			env = append(env, name+"="+v)
		}
	}
	return env
}

func syncTimerUnit(calendar string) string {
	return fmt.Sprintf(`[Unit]
Description=Run %s on a schedule

[Timer]
OnCalendar=%s
Persistent=true
RandomizedDelaySec=5min

[Install]
WantedBy=timers.target
`, syncUnit, calendar)
}

// systemdEnvQuote quotes an assignment of Environment=, which expands
// specifiers (%) but not variables ($).
func systemdEnvQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`)
	return `"` + r.Replace(s) + `"`
}

// systemdQuote quotes a word of a command line of a unit.
func systemdQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'\\$%;") {
		return s
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `$$`, `%`, `%%`)
	return `"` + r.Replace(s) + `"`
}
