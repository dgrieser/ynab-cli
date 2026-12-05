package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// now is the clock dates are relative to; tests replace it.
var now = time.Now

// parseDate reads a date as YYYY-MM-DD, "today", "yesterday" or "tomorrow",
// or as a number of days back from today, such as "30d".
func parseDate(text string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(text))
	today := now()
	switch s {
	case "today":
		return today.Format(time.DateOnly), nil
	case "yesterday":
		return today.AddDate(0, 0, -1).Format(time.DateOnly), nil
	case "tomorrow":
		return today.AddDate(0, 0, 1).Format(time.DateOnly), nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		var n int
		if _, err := fmt.Sscanf(days, "%d", &n); err == nil && fmt.Sprint(n) == days && n >= 0 {
			return today.AddDate(0, 0, -n).Format(time.DateOnly), nil
		}
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return "", fmt.Errorf("invalid date %q: use YYYY-MM-DD, today, yesterday, tomorrow or a number of days back such as 30d", text)
	}
	return t.Format(time.DateOnly), nil
}

// parseMonth reads a month as YYYY-MM, a date in it, "current", "previous"
// or "next", and returns its first day as the API wants it, or "current".
// Months relative to this one count in UTC, as the API's "current" does.
func parseMonth(text string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(text))
	first := func(t time.Time) string {
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	}
	today := now().UTC()
	thisMonth := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	switch s {
	case "", "current":
		return "current", nil
	case "previous", "last":
		return first(thisMonth.AddDate(0, -1, 0)), nil
	case "next":
		return first(thisMonth.AddDate(0, 1, 0)), nil
	}
	if t, err := time.Parse("2006-01", s); err == nil {
		return first(t), nil
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return first(t), nil
	}
	return "", fmt.Errorf("invalid month %q: use YYYY-MM, current, previous or next", text)
}

// monthRange returns the first and the last day of a month as parseMonth
// reads it.
func monthRange(text string) (string, string, error) {
	m, err := parseMonth(text)
	if err != nil {
		return "", "", err
	}
	var first time.Time
	if m == "current" {
		today := now().UTC() // as the API reads "current"
		first = time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	} else if first, err = time.Parse(time.DateOnly, m); err != nil {
		return "", "", err
	}
	return first.Format(time.DateOnly), first.AddDate(0, 1, -1).Format(time.DateOnly), nil
}

// amountFlags are the ways a command takes one amount: signed, or as an
// outflow or an inflow.
type amountFlags struct {
	amount, outflow, inflow string
}

func (f *amountFlags) add(cmd *cobra.Command, what string) {
	cmd.Flags().StringVar(&f.amount, "amount", "", what+" amount, negative for an outflow, such as -12.50")
	cmd.Flags().StringVar(&f.outflow, "outflow", "", what+" amount spent, such as 12.50")
	cmd.Flags().StringVar(&f.inflow, "inflow", "", what+" amount received, such as 1200")
	cmd.MarkFlagsMutuallyExclusive("amount", "outflow", "inflow")
}

// milliunits returns the amount given, and whether one was.
func (f *amountFlags) milliunits() (int64, bool, error) {
	switch {
	case f.amount != "":
		v, err := ynab.ParseAmount(f.amount)
		return v, true, err
	case f.outflow != "":
		v, err := ynab.ParseAmount(f.outflow)
		if err == nil && v < 0 {
			err = fmt.Errorf("--outflow takes a positive amount; use --amount for a signed one")
		}
		return -v, true, err
	case f.inflow != "":
		v, err := ynab.ParseAmount(f.inflow)
		if err == nil && v < 0 {
			err = fmt.Errorf("--inflow takes a positive amount; use --amount for a signed one")
		}
		return v, true, err
	}
	return 0, false, nil
}

// readBody reads a request body from a file, or from stdin for "-", into v,
// refusing fields the API does not know. The body may be wrapped the way the
// API wants it, as {"key": {...}}, or be the inner object alone.
func readBody(path, key string, v any) error {
	data, err := readInput(path)
	if err != nil {
		return err
	}
	data = bytes.TrimSpace(data)
	var top map[string]json.RawMessage
	if json.Unmarshal(data, &top) == nil && len(top) == 1 {
		if inner, ok := top[key]; ok {
			data = inner
		}
	}
	return decodeStrict(data, v)
}

func readInput(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(io.LimitReader(os.Stdin, 64<<20))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read --json: %w", err)
	}
	return data, nil
}

func decodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("read --json: %w", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("read --json: unexpected content after the JSON value")
	}
	return nil
}

// jsonFlag adds --json, which takes the request body instead of the flags.
func jsonFlag(cmd *cobra.Command, target *string, what string) {
	cmd.Flags().StringVar(target, "json", "",
		`read the `+what+` as JSON from this file, or "-" for stdin, instead of from the flags`)
}

// noFlagsWithJSON refuses flags that --json would override.
func noFlagsWithJSON(cmd *cobra.Command, except ...string) error {
	var set []string
	cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if !f.Changed || f.Name == "json" {
			return
		}
		for _, e := range except {
			if f.Name == e {
				return
			}
		}
		set = append(set, "--"+f.Name)
	})
	if len(set) > 0 {
		return fmt.Errorf("--json cannot be combined with %s", strings.Join(set, ", "))
	}
	return nil
}

// anyLocalFlag reports whether a flag of the command itself was given.
func anyLocalFlag(cmd *cobra.Command) bool {
	given := false
	cmd.LocalFlags().VisitAll(func(f *pflag.Flag) { given = given || f.Changed })
	return given
}

// choices lists the values a flag takes.
func choices(values []string) string {
	if len(values) < 2 {
		return strings.Join(values, "")
	}
	return strings.Join(values[:len(values)-1], ", ") + " or " + values[len(values)-1]
}
