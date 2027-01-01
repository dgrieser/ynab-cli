package cli

import (
	"bytes"
	"io"
	"regexp"

	"github.com/mittwald/cli-kit/format"
	"github.com/mittwald/cli-kit/table"
	"github.com/mittwald/cli-kit/term"
	"github.com/mittwald/cli-kit/theme"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// structured reports whether the output is JSON or YAML, which carry the data
// as the API returns it.
func (a *app) structured() bool {
	return a.output == format.JSON || a.output == format.YAML
}

// emit writes v as JSON or YAML, or calls text for the other formats.
func (a *app) emit(v any, text func() error) error {
	if a.structured() {
		if a.output != format.JSON || !term.IsTerminal(a.out) {
			return format.Write(a.out, a.output, v)
		}
		var buf bytes.Buffer
		if err := format.Write(&buf, a.output, v); err != nil {
			return err
		}
		_, err := io.WriteString(a.out, theme.Active().For(a.out).PaintJSON(buf.String()))
		return err
	}
	return text()
}

// column describes one column of a listing.
type column struct {
	name   string
	right  bool // right-aligned, for amounts
	amount bool // painted red where negative
	// max is the widest a cell is drawn on a terminal; 0 means no limit.
	max int
}

// Widths of the columns that hold text of any length.
const (
	nameWidth = 32
	memoWidth = 40
)

// listing is a table whose long cells are cut on a terminal.
type listing struct {
	*table.Table
	cols []column
	cut  bool
}

// Append adds a row, cutting long cells when the listing is drawn on a
// terminal; files and pipes get the cells whole.
func (l *listing) Append(cells ...string) {
	if l.cut {
		for i := range cells {
			if i < len(l.cols) && l.cols[i].max > 0 {
				cells[i] = term.Truncate(cells[i], l.cols[i].max)
			}
		}
	}
	l.Table.Append(cells...)
}

var negative = regexp.MustCompile(`^-.*`)

// newTable starts a listing in the output format.
func (a *app) newTable(cols ...column) *listing {
	headers := make([]string, len(cols))
	aligns := make([]table.Align, len(cols))
	styles := make([]table.ColumnStyle, len(cols))
	for i, c := range cols {
		headers[i] = c.name
		if c.right {
			aligns[i] = table.AlignRight
		}
		if c.amount {
			styles[i] = table.ColumnStyle{Rules: theme.Rules{
				{Pattern: negative, Style: roleAmount.style("-")},
				{Pattern: positive, Style: roleAmount.style("1")},
			}}
		} else {
			styles[i] = table.ColumnStyle{Style: columnRole(c.name).style("")}
		}
	}
	opts := []table.Option{
		table.UppercaseHeaders(),
		table.WithAlignment(aligns...),
		table.WithColumnStyles(styles...),
		table.SanitizeCells(),
		table.WithFormat(a.output),
	}
	if a.output == format.CSV || a.output == format.TSV {
		opts = append(opts, table.EscapeFormulas())
	}
	return &listing{
		Table: table.New(a.out, headers, opts...),
		cols:  cols,
		cut:   a.output == format.Text && term.IsTerminal(a.out),
	}
}

// field is one line of a detail view.
type field struct {
	name, value string
}

// details writes the fields of one object as two columns.
func (a *app) details(fields []field) error {
	t := a.newTable(column{name: "field"}, column{name: "value"})
	for _, f := range fields {
		if f.value != "" {
			t.Append(f.name, f.value)
		}
	}
	return t.Render()
}

// amount returns the API's formatted amount, or formats the milliunits when
// the API sent none.
func amount(formatted string, milli int64) string {
	if formatted != "" {
		return formatted
	}
	return ynab.FormatAmount(milli, nil)
}

// optAmount is amount for a nullable amount.
func optAmount(formatted *string, milli *int64) string {
	if milli == nil {
		return ""
	}
	if formatted != nil {
		return amount(*formatted, *milli)
	}
	return ynab.FormatAmount(*milli, nil)
}

// str returns the value of a nullable string, or "".
func str(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// yesNo writes a boolean for a person.
func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// mark writes a flag column: the text when b holds, else nothing.
func mark(b bool, text string) string {
	if b {
		return text
	}
	return ""
}
