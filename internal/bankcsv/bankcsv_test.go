package bankcsv

import (
	"reflect"
	"strings"
	"testing"
)

const cardExport = "\xef\xbb\xbfKreditkartentransaktionen\n" +
	"Kreditkarte;Kundennummer;Kartennummer;Karteninhaber\n" +
	"Postbank Mastercard (Kreditkarte);205 0000000;5415********0000;NAME\n" +
	"\n" +
	"Abrechnungsdatum: 10.12.2026\n" +
	"Belegdatum;Eingangstag;Verwendungszweck;Fremdwährung;Betrag;Kurs;Betrag;Währung\n" +
	"3.12.2026;4.12.2026;AMAZON* YX8LZ88M5, 1855 LUXEMBOURG, DUB, LUX;EUR;52,04;1,00000;52,04;EUR\n" +
	"21.11.2026;24.11.2026;PAYPAL *PICNIC GMBH PI, 40476 Duesseldorf, 00, DEU;EUR;-14,82;1,00000;-14,82;EUR\n" +
	"2.11.2026;3.11.2026;WWW.AMAZON.* BB1FE0S84, 1855 LUXEMBOURG, DUB, LUX;EUR;-8,25;1,00000;-8,25;EUR\n" +
	"27.10.2026;28.10.2026;MOLS BOLSJER, 8400 Ebeltoft, DNK, DNK;DKK;-270;7,47410;-36,12;EUR\n" +
	"28.10.2026;28.10.2026;AUSLANDSEINSATZENTGELT;EUR;-0,67;0,00000;-0,67;EUR\n" +
	"Saldo:;;;;;;-1.237,34;EUR\n"

const giroExport = "\xef\xbb\xbfUmsätze\n" +
	"Konto;Filial-/Kontonummer;IBAN;Währung\n" +
	"Postbank Giro extra plus;000;DE00000000000000000000;EUR\n" +
	"\n" +
	"1.11.2026 - 5.12.2026\n" +
	"Letzter Kontostand;;;;-2.520,63;EUR\n" +
	"Buchungstag;Wert;Umsatzart;Begünstigter / Auftraggeber;Verwendungszweck;IBAN / Kontonummer;BIC;Kundenreferenz;" +
	"Mandatsreferenz;Gläubiger ID;Fremde Gebühren;Betrag;Abweichender Empfänger;Anzahl der Aufträge;Anzahl der Schecks;Soll;Haben;Währung\n" +
	"1.12.2026;1.12.2026;SEPA Überweisung (Lohn, Gehalt, Rente);Employer GmbH;Abschlag  fuer 11/2026;DE00;;123;;;;3.500;;;;;3.500;EUR\n" +
	"17.11.2026;17.11.2026;SEPA Lastschrift;Ikano Bank;;DE00;;;;;;-99,03;;;;-99,03;;EUR\n"

func TestParseCard(t *testing.T) {
	format, got, err := Parse(strings.NewReader(cardExport), "")
	if err != nil {
		t.Fatal(err)
	}
	if format != PostbankCard {
		t.Errorf("format = %s", format)
	}
	want := []Booking{
		{Date: "2026-12-03", Amount: 52040, Payee: "AMAZON", Memo: "AMAZON* YX8LZ88M5, 1855 LUXEMBOURG, DUB, LUX"},
		{Date: "2026-11-21", Amount: -14820, Payee: "PICNIC GMBH PI", Memo: "PAYPAL *PICNIC GMBH PI, 40476 Duesseldorf, 00, DEU"},
		{Date: "2026-11-02", Amount: -8250, Payee: "AMAZON", Memo: "WWW.AMAZON.* BB1FE0S84, 1855 LUXEMBOURG, DUB, LUX"},
		{Date: "2026-10-27", Amount: -36120, Payee: "MOLS BOLSJER", Memo: "MOLS BOLSJER, 8400 Ebeltoft, DNK, DNK (-270 DKK)"},
		{Date: "2026-10-28", Amount: -670, Payee: "AUSLANDSEINSATZENTGELT", Memo: "AUSLANDSEINSATZENTGELT"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("bookings =\n%+v\nwant\n%+v", got, want)
	}
}

func TestParseGiro(t *testing.T) {
	format, got, err := Parse(strings.NewReader(giroExport), "")
	if err != nil {
		t.Fatal(err)
	}
	if format != PostbankGiro {
		t.Errorf("format = %s", format)
	}
	want := []Booking{
		{Date: "2026-12-01", Amount: 3500000, Payee: "Employer GmbH", Memo: "Abschlag fuer 11/2026"},
		{Date: "2026-11-17", Amount: -99030, Payee: "Ikano Bank"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("bookings =\n%+v\nwant\n%+v", got, want)
	}
}

func TestParseErrors(t *testing.T) {
	if _, _, err := Parse(strings.NewReader("a;b\n1;2\n"), ""); err == nil {
		t.Error("unknown export accepted")
	}
	if _, _, err := Parse(strings.NewReader(giroExport), PostbankCard); err == nil {
		t.Error("giro export read as card export")
	}
	bad := strings.Replace(cardExport, "1,00000;52,04;EUR", "1,00000;x;EUR", 1)
	if _, _, err := Parse(strings.NewReader(bad), ""); err == nil {
		t.Error("bad amount accepted")
	}
	short := strings.Replace(cardExport, ";EUR;-0,67;0,00000;-0,67;EUR", ";EUR", 1)
	if _, _, err := Parse(strings.NewReader(short), ""); err == nil {
		t.Error("truncated booking row skipped")
	}
}

func TestCardPayee(t *testing.T) {
	for in, want := range map[string]string{
		"PAYPAL *PICNIC GMBH PI, 40476 211, 00, DEU":   "PICNIC GMBH PI",
		"PAYPAL * BIBLETOURS, CA12BT 07539291671, GBR": "BIBLETOURS",
		"AMZN Mktp DE*BF8JD3UV5, L2338 LUXEMBOURG":     "AMZN Mktp DE",
		"Amazon.de*B63MR9E05, L2338 LUXEMBOURG":        "Amazon.de",
		"Lidl sagt Danke, 32312 Luebbecke, DEU":        "Lidl sagt Danke",
		"APPLE.COM/BILL, UNKNOWN CORK, IRL, IRL":       "APPLE.COM/BILL",
		"*ONLY, X":                                     "ONLY",
	} {
		if got := CardPayee(in); got != want {
			t.Errorf("CardPayee(%q) = %q, want %q", in, got, want)
		}
	}
}
