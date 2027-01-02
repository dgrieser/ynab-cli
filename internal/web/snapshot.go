// Package web serves pages with the money in and out of an account and a
// credit card, month by month. It shows a snapshot of the plan, which the
// sync writes, and never asks YNAB itself.
package web

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

// Version is that of the format of Snapshot.
const Version = 1

// Snapshot is what the pages show. Amounts are in milliunits, dates
// YYYY-MM-DD and months YYYY-MM.
type Snapshot struct {
	Version int `json:"version"`
	// Today is the day the snapshot was taken: what is planned starts there.
	Today    string   `json:"today"`
	Currency Currency `json:"currency"`
	Bank     Account  `json:"bank"`
	Card     Account  `json:"card"`
	// StatementDay is the day of the month the statement of the card closes
	// on, 0 where it is not set.
	StatementDay int `json:"statement_day,omitempty"`
	// Spending are the names of the categories of the daily spending.
	Spending []string `json:"spending"`
	// Months are the months to show, the oldest first.
	Months []Month `json:"months"`
	// Entered are the transactions of both accounts from the first month on.
	Entered []Entry `json:"entered"`
	// Planned is what the schedule holds up to the end of the last month.
	Planned []Entry `json:"planned"`
	// Elsewhere is what the schedule holds in other accounts for the
	// categories of the daily spending: not shown, but not left to spend.
	Elsewhere []Entry `json:"elsewhere,omitempty"`
}

// Currency is how amounts are written.
type Currency struct {
	ISO    string `json:"iso"`
	Symbol string `json:"symbol"`
	Digits int    `json:"digits"`
}

// unit is the smallest amount of the currency, in milliunits.
func (c Currency) unit() int64 {
	unit := int64(1)
	for range 3 - min(max(c.Digits, 0), 3) {
		unit *= 10
	}
	return unit
}

// Account is one of the two accounts.
type Account struct {
	Name    string `json:"name"`
	Balance int64  `json:"balance"`
	// Limit is how far below 0 the balance may go; nil if unknown.
	Limit *int64 `json:"limit,omitempty"`
}

// Month is a month to show.
type Month struct {
	Month string `json:"month"`
	// Available is what the categories of the daily spending hold at the
	// end of the month, by name.
	Available map[string]int64 `json:"available"`
	// UntilStatement is the most to spend by card up to the statement; nil
	// for no such limit.
	UntilStatement *int64 `json:"until_statement,omitempty"`
}

// Entry is an amount in or out of one of the accounts.
type Entry struct {
	Date string `json:"date"`
	// Card is true for an entry of the card, false for one of the account.
	Card   bool   `json:"card,omitempty"`
	Amount int64  `json:"amount"`
	Payee  string `json:"payee,omitempty"`
	// Transfer is the name of the account on the other side of a transfer.
	Transfer string `json:"transfer,omitempty"`
	// Uncleared marks an entered one that the bank has not booked.
	Uncleared bool `json:"uncleared,omitempty"`
	// Between marks a transfer between the two accounts.
	Between bool `json:"between,omitempty"`
	// ToCard is how much of an entry of the account is moved between it and
	// the card: all of a transfer, or a part of a split.
	ToCard   int64  `json:"to_card,omitempty"`
	Category string `json:"category,omitempty"`
	Memo     string `json:"memo,omitempty"`
	Income   bool   `json:"income,omitempty"`
	// Loan marks a split with a transfer in it: interest and principal.
	Loan bool `json:"loan,omitempty"`
	// Spending is what the entry changes in the categories of the daily
	// spending, by name.
	Spending map[string]int64 `json:"spending,omitempty"`
}

// Load reads a snapshot.
func Load(path string) (*Snapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if s.Version != Version {
		return nil, fmt.Errorf("%s: written by another version of ynab; the next sync renews it", path)
	}
	if _, err := time.Parse(time.DateOnly, s.Today); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &s, nil
}

// source keeps the snapshot of a file, and reads it again once it changed.
type source struct {
	path string
	mu   sync.Mutex
	mod  time.Time
	size int64
	snap *Snapshot
}

func (s *source) get() (*Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fi, err := os.Stat(s.path)
	if err != nil {
		return nil, err
	}
	if s.snap != nil && fi.ModTime().Equal(s.mod) && fi.Size() == s.size {
		return s.snap, nil
	}
	snap, err := Load(s.path)
	if err != nil {
		return nil, err
	}
	s.snap, s.mod, s.size = snap, fi.ModTime(), fi.Size()
	return snap, nil
}
