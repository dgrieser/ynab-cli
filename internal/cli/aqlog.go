package cli

import (
	"bytes"
	"io"

	"github.com/mittwald/cli-kit/notice"
)

// aqLogFilter passes on what AqBanking writes to stderr but its log lines,
// such as "3:2026/12/08 19-59-52:aqhbci(1903280):jobvpp.c:81: ...": what
// it asks and the messages of the bank stay. The log lines go to log, one
// by one, and are kept in dropped.
type aqLogFilter struct {
	out     io.Writer
	log     func(line string)
	logLine []byte
	line    []byte // the start of the current line, while undecided
	state   int    // of the current line: 0 undecided, 1 passed on, 2 dropped
	dropped bytes.Buffer
}

// aqLogPrefix is the start of a log line of Gwenhywfar: level, ':', year.
const aqLogPrefix = "0:0000/"

// isLogPrefix tells whether b can start a log line: all of it, where b is
// shorter than aqLogPrefix.
func isLogPrefix(b []byte) bool {
	for i, c := range b {
		if i == len(aqLogPrefix) {
			break
		}
		if p := aqLogPrefix[i]; p == '0' && (c < '0' || c > '9') || p != '0' && c != p {
			return false
		}
	}
	return true
}

func (f *aqLogFilter) Write(p []byte) (int, error) {
	for _, c := range p {
		switch f.state {
		case 0:
			f.line = append(f.line, c)
			switch {
			case !isLogPrefix(f.line):
				f.state = 1
				if _, err := f.out.Write(f.line); err != nil {
					return 0, err
				}
				f.line = f.line[:0]
			case len(f.line) >= len(aqLogPrefix):
				f.state = 2
				f.dropped.Write(f.line)
				f.logLine = append(f.logLine[:0], f.line...)
				f.line = f.line[:0]
			}
		case 1:
			if _, err := f.out.Write([]byte{c}); err != nil {
				return 0, err
			}
		case 2:
			f.dropped.WriteByte(c)
			if c != '\n' {
				f.logLine = append(f.logLine, c)
			} else if f.log != nil {
				f.log(string(bytes.TrimRight(f.logLine, "\r")))
			}
		}
		if c == '\n' && f.state != 0 {
			f.state = 0
		}
	}
	return len(p), nil
}

// Flush passes on the start of a line still undecided, and a log line not
// ended.
func (f *aqLogFilter) Flush() error {
	if f.state == 2 && len(f.logLine) > 0 && f.log != nil {
		f.log(string(f.logLine))
		f.logLine, f.state = f.logLine[:0], 0
	}
	if len(f.line) == 0 {
		return nil
	}
	_, err := f.out.Write(f.line)
	f.line, f.state = f.line[:0], 0
	return err
}

// showAqLog writes a log line of AqBanking as a debug notice, whether or
// not --verbose is given.
func showAqLog(line string) {
	aqLogPrinter.Debugf("%s", line)
}

var aqLogPrinter = notice.New(notice.Options{Debug: true})
