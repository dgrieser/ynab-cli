package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// A transaction the user entered by hand and cleared holds the booking sync
// pairs it with. YNAB keeps no trace of that pair, as sync imports nothing
// for it, so a file keeps it: the transaction then holds that booking only,
// and not another one of the same amount on a later run, when the booking
// it holds is no longer fetched.

// heldPath is the file of the bookings that transactions of the account
// entered by hand hold.
func (r *syncRun) heldPath(acc ynab.Account) (string, error) {
	p, err := r.pendingPath(acc)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "sync-held-"+unsafeName.ReplaceAllString(acc.ID, "_")+".json"), nil
}

// loadHeld reads the import ids of the bookings, by id of the transaction
// entered by hand that holds each: one for each fetcher, as each gives its
// own ids. None where there is no file.
func (r *syncRun) loadHeld(acc ynab.Account) (map[string][]string, error) {
	path, err := r.heldPath(acc)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string][]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	held := map[string][]string{}
	if err := json.Unmarshal(data, &held); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return held, nil
}

// saveHeld keeps held.
func (r *syncRun) saveHeld(acc ynab.Account, held map[string][]string) error {
	path, err := r.heldPath(acc)
	if err != nil {
		return err
	}
	data, err := json.Marshal(held)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("keep the bookings held by transactions entered by hand: %w", err)
	}
	return nil
}

// handCleared tells whether the user entered e by hand and cleared it.
func handCleared(e ynab.TransactionDetail) bool {
	return !e.Deleted && e.ImportID == nil && e.MatchedTransactionID == nil &&
		(e.Cleared == "cleared" || e.Cleared == "reconciled")
}

// heldBy is the import id of the booking of the fetcher of prefix that ids
// hold; "" for none.
func heldBy(ids []string, prefix string) string {
	for _, id := range ids {
		if strings.HasPrefix(id, prefix+":") {
			return id
		}
	}
	return ""
}

// withHeld is ids with id in place of the one of the same fetcher.
func withHeld(ids []string, id string) []string {
	prefix, _, _ := strings.Cut(id, ":")
	out := []string{id}
	for _, o := range ids {
		if !strings.HasPrefix(o, prefix+":") {
			out = append(out, o)
		}
	}
	return out
}

// isDate tells whether s is a date as YYYY-MM-DD.
func isDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}
