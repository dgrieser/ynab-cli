package web

import (
	"fmt"
	"html/template"
	"strconv"
	"strings"
	"time"
)

// languages are those of the pages, the default one first.
var languages = []string{"en", "de"}

// text are the words of the pages by language.
var text = map[string]map[string]string{
	"de": {
		"title": "Einnahmen und Ausgaben", "all": "Alle Monate", "language": "Sprache", "theme": "Farben",
		"system": "System", "light": "Hell", "dark": "Dunkel",
		"income": "Einnahmen", "expenses": "Ausgaben", "lowest": "Tiefster Kontostand",
		"statement": "%s-Abrechnung", "still": "Noch mit %s", "budget": "Restbudget für tägliche Ausgaben",
		"search": "Suchen: Name, Betrag, Datum", "searchLabel": "Suchen", "kind": "Art", "kinds": "Alle Arten",
		"bills": "Rechnungen", "loans": "Raten und Kredite", "daily": "Tägliche Ausgaben", "notDaily": "Ohne tägliche Ausgaben",
		"account": "Konto oder Karte", "both": "%s und %s", "only": "Nur %s", "fromToday": "ab heute",
		"reset": "Zurücksetzen", "print": "Drucken", "date": "Datum", "what": "Wofür / von wem", "amount": "Betrag",
		"start": "Beginn", "before": "Stand vor %s", "estimated": "geschätzt",
		"purchases": "alle Käufe mit %s bis %s", "installment": "%s-Rate", "from": "Übertrag von %s",
		"loan": "Kredit: Zinsen und Tilgung", "split": "Aufgeteilt", "in": "Einnahme", "unknown": "Unbekannt",
		"left": "Restbudget danach", "together": "zusammen",
		"none": "Noch keine Daten. Sie kommen mit dem nächsten Bankabruf.", "notFound": "Diese Seite gibt es nicht.",
		"broken":    "Die Daten sind nicht lesbar. Der nächste Bankabruf erneuert sie.",
		"selection": "Auswahl", "query": "Suche", "entry": "Eintrag", "entries": "Einträge", "off": "von %s", "by": "mit %s",
	},
	"en": {
		"title": "Money in and out", "all": "All months", "language": "Language", "theme": "Colors",
		"system": "System", "light": "Light", "dark": "Dark",
		"income": "Income", "expenses": "Expenses", "lowest": "Lowest balance",
		"statement": "%s statement", "still": "Left to spend with %s", "budget": "Budget left for daily spending",
		"search": "Search: name, amount, date", "searchLabel": "Search", "kind": "Kind", "kinds": "All kinds",
		"bills": "Bills", "loans": "Installments and loans", "daily": "Daily spending", "notDaily": "Without daily spending",
		"account": "Account or card", "both": "%s and %s", "only": "Only %s", "fromToday": "from today",
		"reset": "Reset", "print": "Print", "date": "Date", "what": "For / from", "amount": "Amount",
		"start": "Start", "before": "Balance before %s", "estimated": "estimated",
		"purchases": "all purchases with %s until %s", "installment": "%s installment", "from": "Transfer from %s",
		"loan": "Loan: interest and principal", "split": "Split", "in": "Income", "unknown": "Unknown",
		"left": "Budget left after it", "together": "together",
		"none": "No data yet. It comes with the next sync with the bank.", "notFound": "There is no such page.",
		"broken":    "The data cannot be read. The next sync with the bank renews it.",
		"selection": "Selection", "query": "search", "entry": "entry", "entries": "entries", "off": "from %s", "by": "with %s",
	},
}

var (
	germanMonths = strings.Fields("Januar Februar März April Mai Juni Juli August September Oktober November Dezember")
	germanDays   = strings.Fields("So Mo Di Mi Do Fr Sa")
)

// words writes in a language, with the amounts in a currency.
type words struct {
	lang     string
	currency Currency
}

// t is the text of key, with args in it.
func (w words) t(key string, args ...any) string {
	s, ok := text[w.lang][key]
	if !ok {
		return key
	}
	if len(args) > 0 {
		return fmt.Sprintf(s, args...)
	}
	return s
}

func (w words) monthName(t time.Time) string {
	if w.lang == "de" {
		return germanMonths[t.Month()-1]
	}
	return t.Month().String()
}

// day is a date without its year, full one with it.
func (w words) day(d string) string  { return w.format(d, "02.01.", "2 Jan") }
func (w words) full(d string) string { return w.format(d, "02.01.2006", "2 Jan 2006") }

func (w words) format(d, german, english string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return d
	}
	if w.lang == "de" {
		return t.Format(german)
	}
	return t.Format(english)
}

func (w words) weekday(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return ""
	}
	if w.lang == "de" {
		return germanDays[t.Weekday()]
	}
	return t.Format("Mon")
}

// money writes an amount, with a plus where plus is set. The symbol is an
// element of its own, which narrow screens hide.
func (w words) money(v int64, plus bool) template.HTML {
	sign := ""
	if v < 0 {
		sign, v = "−", -v
	} else if plus && v > 0 {
		sign = "+"
	}
	digits := min(max(w.currency.Digits, 0), 3)
	unit := w.currency.unit()
	v = (v + unit/2) / unit
	scale := 1000 / unit
	group, point := ",", "."
	if w.lang == "de" {
		group, point = ".", ","
	}
	whole := strconv.FormatInt(v/scale, 10)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + group + whole[i:]
	}
	if digits > 0 {
		whole += point + fmt.Sprintf("%0*d", digits, v%scale)
	}
	symbol := w.currency.Symbol
	if symbol == "" {
		symbol = w.currency.ISO
	}
	symbol = template.HTMLEscapeString(symbol)
	if w.lang == "de" {
		return template.HTML(sign + whole + `<span class="cur">` + "\u00a0" + symbol + `</span>`)
	}
	return template.HTML(sign + `<span class="cur">` + symbol + `</span>` + whole)
}
