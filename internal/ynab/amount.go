package ynab

import (
	"fmt"
	"strconv"
	"strings"
)

// ParseAmount reads a decimal amount, such as "12.50", "-3,99" or "1000",
// and returns it in milliunits. The decimal separator is a dot or a comma;
// group separators are not accepted, so "1.234" is one and a bit, never a
// thousand. At most three decimal places are allowed, since a milliunit is
// the smallest amount the API stores. A currency symbol is not accepted.
func ParseAmount(text string) (int64, error) {
	s := strings.TrimSpace(text)
	negative := false
	switch {
	case strings.HasPrefix(s, "-"):
		negative, s = true, s[1:]
	case strings.HasPrefix(s, "+"):
		s = s[1:]
	}
	if s == "" {
		return 0, fmt.Errorf("invalid amount %q", text)
	}
	whole, frac := s, ""
	if i := strings.IndexAny(s, ".,"); i >= 0 {
		whole, frac = s[:i], s[i+1:]
		if strings.ContainsAny(frac, ".,") {
			return 0, fmt.Errorf("invalid amount %q: use one decimal separator and no group separators", text)
		}
	}
	if whole == "" {
		whole = "0"
	}
	if !digits(whole) || (frac != "" && !digits(frac)) || (frac == "" && strings.ContainsAny(s, ".,")) {
		return 0, fmt.Errorf("invalid amount %q", text)
	}
	if len(frac) > 3 {
		return 0, fmt.Errorf("invalid amount %q: at most three decimal places", text)
	}
	units, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || units > (1<<63-1)/1000-1 {
		return 0, fmt.Errorf("invalid amount %q: too large", text)
	}
	milli := units * 1000
	if frac != "" {
		f, _ := strconv.ParseInt((frac + "00")[:3], 10, 64)
		milli += f
	}
	if negative {
		milli = -milli
	}
	return milli, nil
}

func digits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// FormatAmount writes milliunits with the plan's currency format, or with two
// decimals and a dot when cf is nil. Digits beyond the currency's decimal
// places are kept, so no amount is shown rounded.
func FormatAmount(milli int64, cf *CurrencyFormat) string {
	decimals, decSep, groupSep := 2, ".", ""
	if cf != nil {
		decimals, decSep, groupSep = cf.DecimalDigits, cf.DecimalSeparator, cf.GroupSeparator
	}
	sign := ""
	abs := uint64(milli)
	if milli < 0 {
		sign, abs = "-", uint64(-milli)
	}
	whole := abs / 1000
	frac := fmt.Sprintf("%03d", abs%1000)
	for len(frac) > decimals && strings.HasSuffix(frac, "0") {
		frac = frac[:len(frac)-1]
	}
	out := group(strconv.FormatUint(whole, 10), groupSep)
	if frac != "" {
		out += decSep + frac
	}
	if cf != nil && cf.DisplaySymbol && cf.CurrencySymbol != "" {
		if cf.SymbolFirst {
			return sign + cf.CurrencySymbol + out
		}
		return sign + out + " " + cf.CurrencySymbol
	}
	return sign + out
}

func group(digits, sep string) string {
	if sep == "" || len(digits) <= 3 {
		return digits
	}
	var b strings.Builder
	lead := len(digits) % 3
	if lead > 0 {
		b.WriteString(digits[:lead])
	}
	for i := lead; i < len(digits); i += 3 {
		if b.Len() > 0 {
			b.WriteString(sep)
		}
		b.WriteString(digits[i : i+3])
	}
	return b.String()
}
