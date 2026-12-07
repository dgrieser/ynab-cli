package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/mittwald/cli-kit/pick"
	"golang.org/x/term"
)

// errSetupCancelled ends 'ynab setup' when a prompt is left with Esc or
// Ctrl-C.
var errSetupCancelled = errors.New("setup cancelled")

// asker asks the questions of 'ynab setup'.
type asker interface {
	// Ask asks for a line of text; def is what Enter alone answers.
	Ask(prompt, def string) (string, error)
	// Secret asks for a line of text without showing it.
	Secret(prompt string) (string, error)
	// Confirm asks a yes-or-no question.
	Confirm(prompt string, def bool) (bool, error)
	// Choose asks for one of options and returns its index.
	Choose(title string, options []string, initial int) (int, error)
}

// termAsker asks with the prompts of cli-kit on a terminal.
type termAsker struct{ in, out *os.File }

func (t termAsker) wrap(err error) error {
	if errors.Is(err, pick.ErrAborted) {
		return errSetupCancelled
	}
	return err
}

func (t termAsker) Ask(prompt, def string) (string, error) {
	v, err := pick.Input(t.in, t.out, pick.InputOptions{Prompt: prompt + ": ", Value: def})
	return strings.TrimSpace(v), t.wrap(err)
}

func (t termAsker) Secret(prompt string) (string, error) {
	v, err := pick.Input(t.in, t.out, pick.InputOptions{Prompt: prompt + ": ", Secret: true})
	return v, t.wrap(err)
}

func (t termAsker) Confirm(prompt string, def bool) (bool, error) {
	initial := 1
	if def {
		initial = 0
	}
	i, err := pick.Select(t.in, t.out, pick.Options{Title: prompt,
		Items: []pick.Item{{Cells: []string{"yes"}}, {Cells: []string{"no"}}}, Initial: initial})
	return i == 0, t.wrap(err)
}

func (t termAsker) Choose(title string, options []string, initial int) (int, error) {
	items := make([]pick.Item, len(options))
	for i, o := range options {
		items[i] = pick.Item{Cells: []string{o}}
	}
	i, err := pick.Select(t.in, t.out, pick.Options{Title: title, Items: items, Initial: initial})
	return i, t.wrap(err)
}

// lineAsker asks line by line, for input or output that is not a terminal.
type lineAsker struct {
	in  *bufio.Reader
	out io.Writer
	// tty is the input where it is a terminal, so secrets are read from it
	// without echo.
	tty *os.File
}

func newLineAsker(in io.Reader, out io.Writer) *lineAsker {
	l := &lineAsker{in: bufio.NewReader(in), out: out}
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		l.tty = f
	}
	return l
}

func (l *lineAsker) line() (string, error) {
	s, err := l.in.ReadString('\n')
	if err != nil && (s == "" || !errors.Is(err, io.EOF)) {
		if errors.Is(err, io.EOF) {
			return "", fmt.Errorf("%w: the input ended", errSetupCancelled)
		}
		return "", err
	}
	return strings.TrimRight(s, "\r\n"), nil
}

func (l *lineAsker) Ask(prompt, def string) (string, error) {
	if def != "" {
		_, _ = fmt.Fprintf(l.out, "%s [%s]: ", prompt, def)
	} else {
		_, _ = fmt.Fprintf(l.out, "%s: ", prompt)
	}
	s, err := l.line()
	if err != nil {
		return "", err
	}
	if s = strings.TrimSpace(s); s == "" {
		return def, nil
	}
	return s, nil
}

func (l *lineAsker) Secret(prompt string) (string, error) {
	_, _ = fmt.Fprintf(l.out, "%s: ", prompt)
	if l.tty != nil && l.in.Buffered() == 0 {
		b, err := term.ReadPassword(int(l.tty.Fd()))
		_, _ = fmt.Fprintln(l.out)
		return string(b), err
	}
	return l.line()
}

func (l *lineAsker) Confirm(prompt string, def bool) (bool, error) {
	hint := "y/N"
	if def {
		hint = "Y/n"
	}
	for {
		_, _ = fmt.Fprintf(l.out, "%s [%s]: ", prompt, hint)
		s, err := l.line()
		if err != nil {
			return false, err
		}
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "":
			return def, nil
		case "y", "yes", "j", "ja":
			return true, nil
		case "n", "no", "nein":
			return false, nil
		}
		_, _ = fmt.Fprintln(l.out, "Answer yes or no.")
	}
}

func (l *lineAsker) Choose(title string, options []string, initial int) (int, error) {
	_, _ = fmt.Fprintln(l.out, title)
	for i, o := range options {
		_, _ = fmt.Fprintf(l.out, "  %d) %s\n", i+1, o)
	}
	if initial < 0 || initial >= len(options) {
		initial = 0
	}
	for {
		s, err := l.Ask("Number", strconv.Itoa(initial+1))
		if err != nil {
			return 0, err
		}
		if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= len(options) {
			return n - 1, nil
		}
		_, _ = fmt.Fprintf(l.out, "Give a number from 1 to %d.\n", len(options))
	}
}
