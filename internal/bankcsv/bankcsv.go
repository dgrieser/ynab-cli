// Package bankcsv reads the CSV exports of bank accounts and credit cards,
// so their bookings can be imported into YNAB.
//
// It reads the exports of Postbank online banking: the bookings of a current
// account ("Umsätze") and of a credit card ("Kreditkartentransaktionen").
package bankcsv

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// Format names a kind of export.
type Format string

const (
	// PostbankGiro is the export of a Postbank current account.
	PostbankGiro Format = "postbank-giro"
	// PostbankCard is the export of a Postbank credit card.
	PostbankCard Format = "postbank-card"
)

// Formats are the formats Parse reads.
var Formats = []Format{PostbankGiro, PostbankCard}

// Booking is one booking of an export.
type Booking struct {
	// Date is the day of the booking, YYYY-MM-DD.
	Date string `json:"date"`
	// Amount is in milliunits, negative for money spent.
	Amount int64 `json:"amount"`
	// Payee is who was paid or paid, as short as the export allows.
	Payee string `json:"payee"`
	// Memo holds the rest of what the export says about the booking.
	Memo string `json:"memo"`
	// Billed tells, for a card, whether a statement holds the booking yet;
	// nil where the source does not say.
	Billed *bool `json:"billed,omitempty"`
	// Reserved tells, for a card, that the bank has only reserved the
	// amount so far (vorgemerkt): it books it later, under another text and
	// often on another day.
	Reserved bool `json:"reserved,omitempty"`
}

// layout describes the columns of a format.
type layout struct {
	format Format
	// header is the first cell of the header row.
	header string
	// date, amount, payee and memo name the columns.
	date, payee, memo string
	// amount is the last column of this name; a card export holds the
	// amount in the card's currency last.
	amount string
	// foreign and foreignAmount, when set, name the currency and the amount
	// of a booking in another currency.
	foreign, foreignAmount string
}

var layouts = []layout{
	{format: PostbankGiro, header: "Buchungstag", date: "Buchungstag", amount: "Betrag",
		payee: "Begünstigter / Auftraggeber", memo: "Verwendungszweck"},
	{format: PostbankCard, header: "Belegdatum", date: "Belegdatum", amount: "Betrag",
		payee: "Verwendungszweck", memo: "Verwendungszweck", foreign: "Fremdwährung", foreignAmount: "Betrag"},
}

// Parse reads an export. format may be empty: the header row tells it.
func Parse(r io.Reader, format Format) (Format, []Booking, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", nil, err
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}) // UTF-8 byte order mark
	cr := csv.NewReader(bytes.NewReader(data))
	cr.Comma = ';'
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	rows, err := cr.ReadAll()
	if err != nil {
		return "", nil, fmt.Errorf("read CSV: %w", err)
	}
	for i, row := range rows {
		if len(row) == 0 {
			continue
		}
		for _, l := range layouts {
			if strings.TrimSpace(row[0]) != l.header || (format != "" && format != l.format) {
				continue
			}
			bookings, err := l.read(row, rows[i+1:])
			return l.format, bookings, err
		}
	}
	if format != "" {
		return "", nil, fmt.Errorf("no header row of format %s found", format)
	}
	return "", nil, errors.New("unknown export: no header row of a known format found")
}

func (l layout) read(header []string, rows [][]string) ([]Booking, error) {
	col := func(name string, last bool) int {
		at := -1
		for i, h := range header {
			if strings.TrimSpace(h) == name {
				at = i
				if !last {
					break
				}
			}
		}
		return at
	}
	date, amount, payee, memo := col(l.date, false), col(l.amount, true), col(l.payee, false), col(l.memo, false)
	foreign, foreignAmount := -1, -1
	if l.foreign != "" {
		foreign, foreignAmount = col(l.foreign, false), col(l.foreignAmount, false)
	}
	for _, c := range []int{date, amount, payee, memo} {
		if c < 0 {
			return nil, fmt.Errorf("%s export: the header row lacks a column", l.format)
		}
	}
	var out []Booking
	for n, row := range rows {
		if len(row) <= date || !startsWithDigit(row[date]) {
			continue // a trailing row such as "Saldo:"
		}
		if len(row) <= max(amount, payee, memo) {
			return nil, fmt.Errorf("row %d: %d columns, want %d", n+1, len(row), len(header))
		}
		d, err := time.Parse("2.1.2006", strings.TrimSpace(row[date]))
		if err != nil {
			return nil, fmt.Errorf("row %d: date %q: %w", n+1, row[date], err)
		}
		milli, err := parseGermanAmount(row[amount])
		if err != nil {
			return nil, fmt.Errorf("row %d: amount %q: %w", n+1, row[amount], err)
		}
		b := Booking{Date: d.Format(time.DateOnly), Amount: milli}
		if l.format == PostbankCard {
			b.Payee = CardPayee(row[payee])
			b.Memo = clean(row[memo])
			if foreign >= 0 && foreignAmount >= 0 && foreign < len(row) && foreignAmount < len(row) {
				if cur := strings.TrimSpace(row[foreign]); cur != "" && cur != "EUR" {
					b.Memo += " (" + strings.TrimSpace(row[foreignAmount]) + " " + cur + ")"
				}
			}
		} else {
			b.Payee = clean(row[payee])
			b.Memo = clean(row[memo])
		}
		if b.Payee == "" {
			b.Payee = firstWords(b.Memo)
		}
		out = append(out, b)
	}
	return out, nil
}

// parseGermanAmount reads an amount such as -1.234,5 into milliunits.
func parseGermanAmount(s string) (int64, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ".", "")
	return ynab.ParseAmount(strings.ReplaceAll(s, ",", "."))
}

// CardPayee takes the merchant from the text of a card booking, such as
// "PAYPAL *PICNIC GMBH PI, 40476 Düsseldorf, 00, DEU" or
// "AMAZON* MV9PO66E5, 1855 LUXEMBOURG, DUB, LUX": the part before the
// first comma, without a payment service in front or an order number
// behind the asterisk.
func CardPayee(text string) string {
	name, _, _ := strings.Cut(text, ",")
	name = clean(name)
	if len(name) > 4 && strings.EqualFold(name[:4], "WWW.") {
		name = name[4:]
	}
	if before, after, ok := strings.Cut(name, "*"); ok {
		before, after = strings.TrimSpace(before), strings.TrimSpace(after)
		switch {
		case strings.EqualFold(before, "PAYPAL") && after != "":
			name = after
		case before != "":
			name = before
		default:
			name = after
		}
	}
	return strings.TrimRight(name, ". ")
}

// firstWords shortens a text to a payee name.
func firstWords(s string) string { return Truncate(s, 50) }

// Truncate shortens s to at most n characters.
func Truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return strings.TrimSpace(s)
}

func clean(s string) string { return Clean(s) }

// Clean joins the words of s with single spaces.
func Clean(s string) string { return strings.Join(strings.Fields(s), " ") }

func startsWithDigit(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && s[0] >= '0' && s[0] <= '9'
}
