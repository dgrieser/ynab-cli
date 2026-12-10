package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestAqLogFilter(t *testing.T) {
	in := "3:2026/12/08 19-59-52:aqhbci(1903280):jobvpp.c:81: Setting supported\n" +
		"HBCI: 3076 - Keine starke Authentifizierung erforderlich. (M)\n" +
		"5:2026/12/08 19-59-52:aqbanking(1903280):siotlsext.c:229: Found\n" +
		"\n12:30 is not a log line\n" +
		"Enter PIN: "
	var out bytes.Buffer
	var logged []string
	f := &aqLogFilter{out: &out, log: func(l string) { logged = append(logged, l) }}
	// written a byte at a time, as a program may
	for i := range len(in) {
		if _, err := f.Write([]byte{in[i]}); err != nil {
			t.Fatal(err)
		}
	}
	// a prompt without newline shows before the program waits
	if want := "HBCI: 3076 - Keine starke Authentifizierung erforderlich. (M)\n\n12:30 is not a log line\nEnter PIN: "; out.String() != want {
		t.Errorf("out = %q, want %q", out.String(), want)
	}
	if err := f.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := f.dropped.String(); strings.Count(got, "\n") != 2 || !strings.Contains(got, "jobvpp.c:81") {
		t.Errorf("dropped = %q", got)
	}
	if len(logged) != 2 || !strings.HasSuffix(logged[0], "Setting supported") || !strings.HasSuffix(logged[1], "Found") {
		t.Errorf("logged = %q", logged)
	}
}
