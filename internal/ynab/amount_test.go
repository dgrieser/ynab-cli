package ynab

import "testing"

func TestParseAmount(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
	}{
		{"12.50", 12500},
		{"12,50", 12500},
		{"-3,99", -3990},
		{"+7", 7000},
		{"1000", 1000000},
		{"0.001", 1},
		{".5", 500},
		{" 42 ", 42000},
		{"-0", 0},
	} {
		got, err := ParseAmount(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseAmount(%q) = %d, %v; want %d", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []string{"", "-", "1.", "1.2.3", "1,234.56", "1.0001", "abc", "12€", "1e3", "--1", "99999999999999999999"} {
		if got, err := ParseAmount(in); err == nil {
			t.Errorf("ParseAmount(%q) = %d; want an error", in, got)
		}
	}
}

func TestFormatAmount(t *testing.T) {
	eur := &CurrencyFormat{DecimalDigits: 2, DecimalSeparator: ",", GroupSeparator: ".", CurrencySymbol: "€", DisplaySymbol: true}
	usd := &CurrencyFormat{DecimalDigits: 2, DecimalSeparator: ".", GroupSeparator: ",", CurrencySymbol: "$", SymbolFirst: true, DisplaySymbol: true}
	for _, tc := range []struct {
		milli int64
		cf    *CurrencyFormat
		want  string
	}{
		{12500, nil, "12.50"},
		{-3990, nil, "-3.99"},
		{1, nil, "0.001"},
		{1234567890, eur, "1.234.567,89 €"},
		{-1234567, usd, "-$1,234.567"},
		{-1234560, usd, "-$1,234.56"},
		{0, nil, "0.00"},
	} {
		if got := FormatAmount(tc.milli, tc.cf); got != tc.want {
			t.Errorf("FormatAmount(%d) = %q; want %q", tc.milli, got, tc.want)
		}
	}
}
