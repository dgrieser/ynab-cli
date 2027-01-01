# The sync and how it treats the schedule

Code: `internal/cli/syncrun.go`, `reconcile.go`, `syncmatch.go`,
`syncheld.go`, `syncreserved.go`, `syncpending.go`, `syncplain.go`. User
docs: README "Syncing with the bank over FinTS".

Numbers below are the defaults, named by their setting. The values in
effect, per account, come from `ynab tx sync --show-config` (printed by
`scripts/context.sh`): read them before reasoning about a case.

## What runs

- `ynab-sync.timer` / `ynab-sync.service` (systemd user units, written by
  `ynab setup`). The unit's `ExecStart` names plan, token file and config.
  `systemctl --user cat ynab-sync.service ynab-sync.timer` shows them.
- Fetcher (`fetcher`): AqBanking by default. Without a terminal it uses
  `aqbanking.pin_file`; a run the bank wants an approval for fails, then
  the user runs `ynab tx sync` in a terminal.
- Synced YNAB accounts: the values of `aqbanking.accounts`. Bank accounts
  fetched but not mapped give a WARN each run (harmless).
- Log: `journalctl --user -u ynab-sync`. The `INFO:`/`WARN:` lines and the
  "Changed N planned transactions" table matter; the rest is AqBanking.
- State: `~/.local/state/ynab-cli/sync-links-<account id>.json` (which
  transaction holds which booking), `sync-names-*` (bank names), pending
  and advances files while a run is unfinished. Never edit them.

## Modes

- `mode: plain`: bookings are imported with import ids, YNAB matches them
  to scheduled/entered transactions itself (same amount, ≤ 10 days).
  Nothing else changes; the rules below do not apply.
- `mode: rules` (default): everything below. Can differ per account.

## What sync does (mode rules)

Bookings go in without import id; YNAB's own matching is not used.

1. **Held bookings are skipped**: one the links file names, one whose
   import id a transaction has (bank link, `import-csv`, earlier plain
   sync), one a matched transaction holds, or a hand-entered cleared
   transaction of the same amount within `match_days`. A booking missing
   from the register may be held this way: check before entering it.
2. **Open transaction** = uncleared, not imported/matched, not split.
   A new booking books, in this order:
   - the earliest uncleared, unimported transaction of the **exact
     amount** within `planned.exact_days` (10), any payee. Splits
     and reservations count here (and only here). Estimates too.
   - else the nearest open transaction (not an estimate) of the **same
     payee** (or a matching `match:` memo) within `match_days` (5), amount
     within `planned.tolerance` (30 %; with a matching `match:` memo
     `memo.tolerance`, 50 %, if larger; measured against the planned
     amount, so 1000 % lets a planned 100 take 0 to 1100): it takes the bank's amount and date ("planned, as
     booked").
   - else a planned payment: an open transfer that is an estimate, or on
     a card any transfer into it, or whose memo matches; within
     `planned.payment_tolerance` (50 %).
   Booked = cleared, bank amount and date. Exception: a transfer whose
   other side is already booked (cleared/imported on the other account)
   takes only a booking of its exact amount and keeps its date.
3. **Scheduled**: else a booking is entered from the next occurrence of a
   schedule of the same account, same payee or matching `match:` memo,
   amount within `planned.tolerance` (more with `match:`), at most
   `match_days` apart.
   The nearest occurrence wins; payee and memo are alternatives, so with
   several schedules of one payee the wrong one can be taken when amounts
   are close. The new transaction gets the schedule's payee, category,
   memo, flag; the schedule moves to the occurrence after (a `never` one
   is deleted). On a card, a booking into it also takes a payment another
   account scheduled into the card (amount within
   `planned.payment_tolerance`), entered as the other side of the
   transfer: the card's bank often books the payment before the paying
   account. An occurrence entered on its day or later may be entered by
   YNAB or its apps too: for 7 days sync deletes such a copy (id
   `<schedule id>_<date>` or `_t_<date>`) while uncleared and unimported.
   **Split schedules are never used here.** A split schedule
   is booked only after YNAB entered it on its date, and only by a booking
   of the **exact amount** (first bullet of 2).
4. **New**: else entered with the category of the payee's latest
   transaction, cleared, unapproved unless `approved: true`. Without a
   category where the amount is more than `categories.max_factor` (3) times the largest of the payee
   in that category in the fetched range (opposite sign, a refund:
   `categories.refund_factor`, 1; 0 = no limit). Reservations too. Look for uncategorized ones after a run.
5. **Payee names**: same payee when the first word of ≥
   `payees.min_word_length` (3) letters of one name is a word of the other
   ("Acme" = "Acme Services GmbH"), or when earlier imports of the bank name got that YNAB payee
   (learned aliases; only the part of the imported name before the first
   " - " counts, not the purpose after it), or by `payees.aliases`.
   A booking of a payment service in `payees.services` (none by default;
   PayPal is offered by `ynab setup`) goes by the shop in its purpose ("Ihr
   Einkauf bei X"); the service's own name teaches no alias, and still
   matches plans to it.
6. **Memo keys**: `match: REGEX` (`memo.key`) in a planned memo (up to `;`) matches the
   bank name + memo of the booking, case ignored. A reference (≥ 6 letters
   and digits incl. a digit, e.g. contract number) in both memos matches
   too (`memo.references`, `memo.reference_length`). It is an additional
   way to match, not an exclusive tie.
   Once booked, a planned transaction keeps its memo, followed by "; " and
   the purpose the bank gives (`memo.purpose`).
7. **Estimates**: open outflow (not a transfer) with one of
   `estimates.memo_words` in the memo, or flagged `estimates.flag`
   ("" = flags do not count). Only bookings entered new, entered from a schedule, or booking
   a reservation use estimates up (of the payee, else of the category;
   a booked reservation only estimates dated before the reservation, so an
   estimate entered on the day of a reservation or later is not lowered by it);
   a booking that books an ordinary planned transaction does not. An
   estimate can also be booked directly by an exact-amount booking. Period:
   on a card until the statement that holds the estimate's date; elsewhere
   `estimates.days` (5) from its date. The rest is deleted once the period
   is over (`estimates.delete_when_over`): on a card when the bank has made
   the statement, elsewhere `estimates.settle_days` (3) later.
8. **Reservations** (card bookings the bank only reserved, "Vorgemerkt";
   `reservations.enabled`): entered uncleared with memo
   `reservations.memo` + text, unless a transaction of that amount is already there.
   The later booking books it (category kept, prefix removed). Sync
   deletes only its own reservation entries, inside the fetched range,
   when the bank no longer lists them and no booking took them. Older ones
   or hand-entered ones may stay: that is no reason to delete them.
9. **Card payments** (card accounts, `cards.settle_payments`): for the
   last and the running statement (closing on the bank's statement days,
   else `cards.statement_day`), sync looks for the planned payment within
   `cards.payment_days` (25) after the statement
   end: first an open transfer into the card (any memo, any paying
   account), else an unsplit `never` schedule transferring into it. It
   sets it to what the card owes at the statement end: the balance as of
   that day (later register entries backed out), plus scheduled card
   transactions and payments up to then, minus bookings the bank has not
   billed yet (`cards.unbilled_to_next`). With `cards.estimate_minimum`
   (average/median), a statement ending after today is planned at no less
   than that of the last `cards.estimate_months` statements. A scheduled
   payment moves to `cards.payment_offset_days` after the statement, or
   to `cards.payment_day` of the next month (next working day). A bank statement balance that differs only gives a
   warning. Owed ≤ 0 deletes the planned payment. None found and
   `cards.create_payments`: sync creates a `never` schedule from
   `cards.payment_account` (else the account that paid last), memo
   `Abrechnung DD.MM.`. A payment the paying account already
   booked stays as it is. A recurring or split payment schedule is not
   resized, but stops sync from creating one.

## Consequences for editing the schedule

- Keep payee names of schedules close to the bank's (first significant word
  must match), or add `match: <regex>` to the memo. Look at existing
  `match:` memos for the bank texts.
- Several schedules of one payee (e.g. one per insurance policy): give them
  different amounts where possible; sync picks by date first, then by the
  tolerance window, so close amounts on the same day can swap.
- Amounts of non-split schedules may be estimates: sync adjusts within
  `planned.tolerance`.
  Exact amounts work better.
- Split schedules (e.g. loan installments) on synced accounts must carry the
  **exact** bank amount. The API can neither create split schedules nor
  change their parts or amount: changes go through the YNAB app.
- On a synced card, any open transfer into it within `cards.payment_days`
  after a statement is treated as that statement's payment and resized or deleted. An extra
  payment to the card must be entered after it is made (cleared), or the
  user must accept that sync manages it.
- Do not set `import_id` on anything you enter by hand for a synced
  account in mode rules.
- Before a bigger change read the last journal run; `ynab tx sync
  --dry-run` talks to the bank and may ask for approval (ask first).
- Writes made while a sync runs can race with it (it reads schedules once
  per run). Check `systemctl --user is-active ynab-sync.service` (must be
  `inactive`) and the next timer run before multi-step changes.

## Duplicates

A booking entered beside a planned transaction (e.g. a loan split with a
different amount) leaves two entries: the cleared new one holds the
booking (links file), the uncleared planned one is still open.

1. List both with ids, amounts, categories, and the transfer side on the
   loan account (`$Y tx get ID -o yaml`).
2. Propose to the user which one stays. Usually the cleared one (it holds
   the booking): delete the uncleared planned one, then turn the cleared
   one into the right split, e.g. `$Y tx update ID --split
   -20.00:INTEREST_CATEGORY --split "-180.00::>LOAN_ACCOUNT" --dry-run`,
   copying the parts of the planned one (parts add up to the
   bank amount). An existing split cannot change its amount through the
   API; change its parts in the YNAB app instead.
3. Do not delete the cleared holder alone: the next sync would enter the
   booking again.
4. Check both accounts' balances after the fix.
