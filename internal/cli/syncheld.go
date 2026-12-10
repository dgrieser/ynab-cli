package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dgrieser/ynab-cli/internal/ynab"
)

// A transaction in YNAB holds the booking sync pairs it with: one entered by
// hand and cleared, one sync entered or cleared for a booking. YNAB keeps no
// trace of that, as none of them has an import id, so a file keeps it: the
// transaction then holds that booking only, and not another one of the same
// amount on a later run, when the booking it holds is no longer fetched.

// linksPath is the file of the bookings that transactions of the account
// hold; oldName is the name of that file of earlier versions.
func (r *syncRun) linksPath(acc ynab.Account, oldName bool) (string, error) {
	p, err := r.pendingPath(acc)
	if err != nil {
		return "", err
	}
	name := "sync-links-"
	if oldName {
		name = "sync-held-"
	}
	return filepath.Join(filepath.Dir(p), name+unsafeName.ReplaceAllString(acc.ID, "_")+".json"), nil
}

// loadLinks reads the import ids of the bookings, by id of the transaction
// that holds each: one for each fetcher, as each gives its own ids. None
// where there is no file; the file of earlier versions is read as well.
func (r *syncRun) loadLinks(acc ynab.Account) (map[string][]string, error) {
	links := map[string][]string{}
	for _, old := range []bool{true, false} {
		path, err := r.linksPath(acc, old)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		got := map[string][]string{}
		if err := json.Unmarshal(data, &got); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		for id, ids := range got {
			for _, imp := range ids {
				if id == ignoredLink {
					if !slices.Contains(links[id], imp) {
						links[id] = append(links[id], imp)
					}
					continue
				}
				links[id] = withHeld(links[id], imp)
			}
		}
	}
	return links, nil
}

// saveLinks keeps links, and drops the file of earlier versions. A dry run
// keeps nothing.
func (r *syncRun) saveLinks(acc ynab.Account, links map[string][]string) error {
	if r.a.dryRun {
		return nil
	}
	path, err := r.linksPath(acc, false)
	if err != nil {
		return err
	}
	data, err := json.Marshal(links)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("keep the bookings transactions hold: %w", err)
	}
	if old, err := r.linksPath(acc, true); err == nil {
		_ = os.Remove(old)
	}
	// The bank names of the bookings go with them.
	names := map[string]string{}
	for id := range links {
		if n := r.bankNames[id]; n != "" {
			names[id] = n
		}
	}
	data, err = json.Marshal(names)
	if err != nil {
		return err
	}
	path, err = r.namesPath(acc)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("keep the bank names of the bookings: %w", err)
	}
	return nil
}

// Transactions sync enters have no import id, so YNAB keeps no bank name of
// theirs: a file keeps it, by id of the transaction, for learning aliases.

func (r *syncRun) namesPath(acc ynab.Account) (string, error) {
	p, err := r.pendingPath(acc)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "sync-names-"+unsafeName.ReplaceAllString(acc.ID, "_")+".json"), nil
}

// loadBankNames reads the bank names of the bookings transactions of the
// account hold, by id of the transaction; none where there is no file.
func (r *syncRun) loadBankNames(acc ynab.Account) (map[string]string, error) {
	names := map[string]string{}
	path, err := r.namesPath(acc)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &names); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return names, nil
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
