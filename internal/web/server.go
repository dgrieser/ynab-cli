package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

//go:embed static
var static embed.FS

var pages = template.Must(template.ParseFS(static, "static/*.html"))

// assets are the files the pages load, with their types.
var assets = map[string]string{"style.css": "text/css; charset=utf-8", "app.js": "text/javascript; charset=utf-8"}

var themes = []string{"system", "light", "dark"}

// server answers the requests below base.
type server struct {
	base  string
	hosts []string
	data  *source
}

// Handler serves the pages of the snapshot in the file path. base is the path
// they are below, such as "/ynab"; "" for the root. A proxy in front of it has
// to pass that path on. Besides localhost and IP addresses, only hosts are
// answered: a web site that points its own name here must not read the pages.
func Handler(path, base string, hosts ...string) http.Handler {
	return &server{base: strings.TrimRight(base, "/"), hosts: hosts, data: &source{path: path}}
}

// knows tells whether the pages may be opened by the host of a request.
func (s *server) knows(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	if strings.EqualFold(host, "localhost") || net.ParseIP(host) != nil {
		return true
	}
	return slices.ContainsFunc(s.hosts, func(h string) bool { return strings.EqualFold(h, host) })
}

// option is a choice of a language or of colors.
type option struct {
	Value, Label string
	On           bool
}

// page is what the templates show.
type page struct {
	words
	Lang, Theme       string
	Base, Path, Title string
	Languages, Themes []option
	Message           string
	Months            []monthLink
	Month             *monthView
}

// T is the text of key for the templates.
func (p page) T(key string, args ...any) string { return p.t(key, args...) }

type monthLink struct {
	Name, Title     string
	In, Out, Lowest template.HTML
}

type fact struct {
	Name, Note, Class string
	Value             template.HTML
}

type amount struct {
	Name  string
	Value template.HTML
}

type monthView struct {
	Facts                []fact
	Left                 template.HTML
	Budget               []amount
	Bank, Card           string
	BankStart, CardStart template.HTML
	Before               string
	Currency             string
	Script               string // the texts of the script, as JSON
	Rows                 []rowView
}

type rowView struct {
	Class, Date, Weekday, Day, Find string
	Kind                            kind
	BankRaw, CardRaw                int64
	Title, Via, Detail              string
	// Accounts are those the row changes: b, c or both.
	Accounts           string
	Estimate           bool
	Left               []amount
	LeftAll            template.HTML
	AmountClass        string
	Amount, Bank, Card template.HTML
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self' data:; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Cache-Control", "private, no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	if !s.knows(r.Host) {
		http.Error(w, "unknown host: start 'ynab serve' with --host", http.StatusMisdirectedRequest)
		return
	}
	path, ok := strings.CutPrefix(r.URL.Path, s.base)
	if ok && path == "" {
		s.redirect(w, "/")
		return
	}
	path, ok2 := strings.CutPrefix(path, "/")
	p := page{Lang: language(r), Theme: cookie(r, "theme", themes), Base: s.base}
	p.words = words{lang: p.Lang}
	if !ok || !ok2 {
		s.message(w, p, http.StatusNotFound, "notFound")
		return
	}
	if kind := assets[path]; kind != "" {
		data, err := static.ReadFile("static/" + path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		h.Set("Content-Type", kind)
		h.Set("Cache-Control", "no-cache")
		_, _ = w.Write(data)
		return
	}
	snap, err := s.data.get()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			s.message(w, p, http.StatusServiceUnavailable, "none")
			return
		}
		log.Print(err)
		s.message(w, p, http.StatusServiceUnavailable, "broken")
		return
	}
	p.currency = snap.Currency
	name := strings.TrimSuffix(path, "/")
	var mon *Month
	if name != "" {
		if mon = snap.find(name); mon == nil {
			s.message(w, p, http.StatusNotFound, "notFound")
			return
		}
		if path == name {
			s.redirect(w, "/"+name+"/")
			return
		}
		p.Path = name + "/"
	}
	if s.choose(w, r, p.Path) {
		return
	}
	if mon == nil {
		err = p.index(snap)
	} else {
		err = p.month(snap, *mon)
	}
	if err != nil {
		log.Print(err)
		s.message(w, p, http.StatusInternalServerError, "broken")
		return
	}
	s.render(w, p, http.StatusOK)
}

func (s *server) redirect(w http.ResponseWriter, path string) {
	w.Header().Set("Location", s.base+path)
	w.WriteHeader(http.StatusSeeOther)
}

// choose keeps a language or colors chosen by a link in a cookie, and leads
// back to the page.
func (s *server) choose(w http.ResponseWriter, r *http.Request, path string) bool {
	chosen := false
	for name, values := range map[string][]string{"lang": languages, "theme": themes} {
		if v := r.URL.Query().Get(name); slices.Contains(values, v) {
			http.SetCookie(w, &http.Cookie{Name: "ynab_" + name, Value: v, Path: s.base + "/", MaxAge: 365 * 24 * 3600,
				HttpOnly: true, SameSite: http.SameSiteLaxMode})
			chosen = true
		}
	}
	if chosen {
		s.redirect(w, "/"+path)
	}
	return chosen
}

func cookie(r *http.Request, name string, values []string) string {
	if c, err := r.Cookie("ynab_" + name); err == nil && slices.Contains(values, c.Value) {
		return c.Value
	}
	return values[0]
}

// language is the one chosen, else the first the browser prefers that the
// pages have.
func language(r *http.Request) string {
	if c, err := r.Cookie("ynab_lang"); err == nil && slices.Contains(languages, c.Value) {
		return c.Value
	}
	best, weight := languages[0], 0.0
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := 1.0
		if v, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				continue
			}
			q = f
		}
		primary, _, _ := strings.Cut(strings.ToLower(tag), "-")
		if slices.Contains(languages, primary) && q > weight {
			best, weight = primary, q
		}
	}
	return best
}

func (s *server) message(w http.ResponseWriter, p page, status int, key string) {
	p.Title, p.Message, p.Months, p.Month = p.t("title"), p.t(key), nil, nil
	s.render(w, p, status)
}

func (s *server) render(w http.ResponseWriter, p page, status int) {
	for _, l := range slices.Backward(languages) {
		p.Languages = append(p.Languages, option{l, strings.ToUpper(l), l == p.Lang})
	}
	for _, t := range themes {
		p.Themes = append(p.Themes, option{t, p.t(t), t == p.Theme})
	}
	var b bytes.Buffer
	if err := pages.ExecuteTemplate(&b, "page.html", p); err != nil {
		log.Print(err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "Accept-Language, Cookie")
	w.WriteHeader(status)
	_, _ = w.Write(b.Bytes())
}

// index lists the months, the latest first.
func (p *page) index(s *Snapshot) error {
	p.Title = p.t("title")
	for _, mon := range slices.Backward(s.Months) {
		m, err := s.month(mon)
		if err != nil {
			return err
		}
		p.Months = append(p.Months, monthLink{Name: mon.Month, Title: p.monthTitle(m), In: p.money(m.in, false),
			Out: p.money(m.out, false), Lowest: p.money(m.lowest, false)})
	}
	return nil
}

func (p *page) monthTitle(m month) string {
	return fmt.Sprintf("%s %d", p.monthName(m.first), m.first.Year())
}

// month shows one month.
func (p *page) month(s *Snapshot, mon Month) error {
	m, err := s.month(mon)
	if err != nil {
		return err
	}
	p.Title = p.monthTitle(m)
	script, err := json.Marshal(map[string]string{"selection": p.t("selection"), "query": p.t("query"), "fromToday": p.t("fromToday"),
		"entry": p.t("entry"), "entries": p.t("entries"), "income": p.t("income"), "off": p.t("off", s.Bank.Name), "by": p.t("by", s.Card.Name)})
	if err != nil {
		return err
	}
	v := &monthView{Bank: s.Bank.Name, Card: s.Card.Name, Currency: s.Currency.ISO, Script: string(script),
		BankStart: p.money(m.bankStart, false), CardStart: p.money(m.cardStart, false), Before: p.t("before", p.monthName(m.first))}
	v.Facts = []fact{
		{Name: p.t("income"), Value: p.money(m.in, false), Class: "in"},
		{Name: p.t("expenses"), Value: p.money(m.out, false), Class: "out"},
		{Name: p.t("lowest"), Value: p.money(m.lowest, false), Note: p.full(m.lowestDate)},
	}
	if m.payment != nil {
		v.Facts = append(v.Facts, fact{Name: p.t("statement", s.Card.Name), Value: p.money(-m.payment.bank, false), Note: p.full(m.payment.date)})
	}
	if m.untilStatement > 0 {
		v.Facts = append(v.Facts, fact{Name: p.t("still", s.Card.Name), Value: p.money(m.untilStatement, false)})
	}
	var left int64
	for _, c := range s.Spending {
		left += m.available[c]
		v.Budget = append(v.Budget, amount{c, p.money(m.available[c], false)})
	}
	v.Left = p.money(left, false)
	for _, r := range m.rows {
		v.Rows = append(v.Rows, p.row(s, m, r))
	}
	p.Month = v
	return nil
}

func (p *page) row(s *Snapshot, m month, r row) rowView {
	title, detail := p.name(s, m, r)
	v := rowView{Date: r.date, Weekday: p.weekday(r.date), Day: p.day(r.date), Kind: r.kind, BankRaw: r.bank,
		Title: title, Detail: detail, Estimate: r.estimate, AmountClass: "out",
		Amount: p.money(r.amount(), true), Bank: p.money(r.bankAfter, false), Card: p.money(r.cardAfter, false)}
	// Dates are found as written here, in German and as ISO dates.
	german := words{lang: "de"}
	v.Find = german.full(r.date) + " " + r.date
	if r.amount() > 0 {
		v.AmountClass = "in"
	}
	if s.Bank.Limit != nil && r.bankAfter < -*s.Bank.Limit {
		v.Class = "over"
	}
	switch {
	case !r.entry.Card && r.card != 0:
		v.Via, v.Accounts = s.Bank.Name+" → "+s.Card.Name, "bc"
	case !r.entry.Card:
		v.Via, v.Accounts = s.Bank.Name, "b"
	default:
		v.Via, v.Accounts, v.CardRaw = s.Card.Name, "c", r.card
	}
	if len(r.entry.Spending) > 0 {
		var all int64
		for _, c := range s.Spending {
			all += r.left[c]
			if _, ok := r.entry.Spending[c]; ok {
				v.Left = append(v.Left, amount{c, p.money(r.left[c], false)})
			}
		}
		if len(v.Left) > 1 {
			v.LeftAll = p.money(all, false)
		}
	}
	return v
}

// name is what a row is for, or who it is from, and more on it.
func (p *page) name(s *Snapshot, m month, r row) (title, detail string) {
	e := r.entry
	// What follows "match:" is for the sync only.
	memo := e.Memo
	if i := strings.Index(memo, "match:"); i >= 0 {
		memo = strings.TrimRight(strings.TrimSpace(memo[:i]), ";")
	}
	memo = strings.TrimSpace(memo)
	switch {
	case r.estimate:
		return p.t("daily"), ""
	case r.kind == kindStatement:
		if m.payment != nil && m.payment.date == r.date && m.statement != "" {
			memo = p.t("purchases", s.Card.Name, p.day(m.statement))
		}
		return p.t("statement", s.Card.Name), memo
	case e.Transfer != "" && e.Amount > 0:
		return p.t("from", e.Transfer), memo
	case e.Transfer != "":
		return p.t("installment", e.Transfer), memo
	}
	title = e.Payee
	if title == "" {
		title, memo = memo, ""
	}
	if title == "" {
		title = p.t("unknown")
	}
	switch {
	case e.Loan:
		return title, p.t("loan")
	case e.Income:
		return title, p.t("in")
	case e.Category == "", e.Card && r.planned && memo != "":
		return title, memo
	}
	return title, e.Category
}
