package cli

import (
	"io"
	"regexp"
	"strings"

	"github.com/mittwald/cli-kit/notice"
	"github.com/mittwald/cli-kit/theme"
)

// role is what a part of a line is. It gives the part its color, the same
// in every table, prompt and answer: a date is always drawn as a date.
type role byte

const (
	rolePlain    role = 'p'
	roleDate     role = 'd'
	roleAccount  role = 'a'
	rolePayee    role = 'y'
	roleCategory role = 'c'
	roleMemo     role = 'm'
	roleAmount   role = '$'
	roleState    role = 's'
	roleChange   role = 'x'
	roleID       role = 'i'
)

// positive matches an amount above zero, as FormatAmount writes it.
var positive = regexp.MustCompile(`^\+?(?:[1-9]|0[.,]0*[1-9]).*`)

// style is the color of a part of the role; for an amount it depends on the
// sign: outflows red, inflows green, zero plain.
func (r role) style(text string) theme.Style {
	th := theme.Active()
	switch r {
	case roleDate:
		return theme.Fg256(75)
	case roleAccount:
		return theme.Fg256(141)
	case rolePayee:
		return theme.Fg256(222)
	case roleCategory:
		return theme.Fg256(180)
	case roleMemo, roleID:
		return th.Muted
	case roleState:
		return theme.Fg256(245)
	case roleChange:
		return theme.Fg256(209)
	case roleAmount:
		t := strings.TrimSpace(text)
		switch {
		case strings.HasPrefix(t, "-"):
			return th.Error
		case positive.MatchString(t):
			return th.Success
		}
	}
	return ""
}

// columnRole is the role of the cells of a table column, by its name.
func columnRole(name string) role {
	switch name {
	case "date", "next", "month", "moved at", "created at":
		return roleDate
	case "account":
		return roleAccount
	case "payee":
		return rolePayee
	case "category", "group":
		return roleCategory
	case "memo", "note":
		return roleMemo
	case "id":
		return roleID
	case "state", "cleared":
		return roleState
	case "change":
		return roleChange
	}
	return rolePlain
}

// A styled line carries the roles of its parts: partMark and the role go
// before each part. The askers draw the parts in their colors, or plain
// where the output takes none.
const partMark = '\x1e'

// part is a piece of a styled line.
type part struct {
	role role
	text string
}

func pDate(s string) part    { return part{roleDate, s} }
func pAccount(s string) part { return part{roleAccount, s} }
func pPayee(s string) part   { return part{rolePayee, s} }
func pMemo(s string) part    { return part{roleMemo, s} }
func pState(s string) part   { return part{roleState, s} }
func pAmount(milli int64) part {
	return part{roleAmount, money(milli)}
}
func pText(s string) part { return part{rolePlain, s} }

// styled joins parts to a styled line, sep between them. Empty parts are
// left out.
func styled(sep string, parts ...part) string {
	var b strings.Builder
	first := true
	for _, p := range parts {
		if p.text == "" {
			continue
		}
		if !first && sep != "" {
			b.WriteByte(partMark)
			b.WriteByte(byte(rolePlain))
			b.WriteString(sep)
		}
		first = false
		b.WriteByte(partMark)
		b.WriteByte(byte(p.role))
		b.WriteString(p.text)
	}
	return b.String()
}

// parts splits a line into its parts; a plain line is one plain part.
func parts(s string) []part {
	if !strings.ContainsRune(s, partMark) {
		return []part{{rolePlain, s}}
	}
	var out []part
	for i, chunk := range strings.Split(s, string(partMark)) {
		if i == 0 {
			if chunk != "" {
				out = append(out, part{rolePlain, chunk})
			}
			continue
		}
		if chunk == "" {
			continue
		}
		out = append(out, part{role(chunk[0]), chunk[1:]})
	}
	return out
}

// plain is a line without its roles.
func plain(s string) string {
	if !strings.ContainsRune(s, partMark) {
		return s
	}
	var b strings.Builder
	for _, p := range parts(s) {
		b.WriteString(p.text)
	}
	return b.String()
}

// paint draws a line in the colors of its parts, as w takes them; base
// paints the plain parts.
func paint(w io.Writer, s string, base theme.Style) string {
	var b strings.Builder
	for _, p := range parts(s) {
		st := p.role.style(p.text)
		if p.role == rolePlain {
			st = base
		}
		b.WriteString(st.For(w).Paint(p.text))
	}
	return b.String()
}

// badge draws label as a badge, on the background of an info notice.
func badge(w io.Writer, label string) string {
	c := notice.Default.Dark.Levels[notice.LevelInfo]
	return theme.Join(c.Accent, c.Text, theme.Bold).For(w).Paint(" " + label + " ")
}
