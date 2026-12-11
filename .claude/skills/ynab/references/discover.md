# Reading the plan's structure from live data

Nothing here names the user's accounts. Derive each fact from the data,
for the task at hand, and state what you derived when it matters.

## Sources

| What | Where |
|---|---|
| Plan, token, sync config path | `scripts/context.sh` (sync unit `ExecStart`, `~/.config/ynab-cli/config.yaml`) |
| Synced accounts | `aqbanking.accounts` values in `ynab tx sync --show-config` |
| Per-account sync behavior | `accounts:` section of `--show-config` (overrides over the top level) |
| Account types, balances | `$Y accounts list -o json` (`type`, `on_budget`, `closed`) |
| Schedule | `$Y scheduled list -o json` (`frequency`, `transfer_account_id`, `subtransactions`) |
| Categories, targets | `$Y categories list -o json` (`goal_type`, `goal_target`, `goal_cadence`) |
| Habits | `$Y tx list --since 180d -o json` |

## Account roles

- **Synced**: named in `aqbanking.accounts`. Bookings arrive by themselves;
  enter by hand only planned items (see `sync.md`).
- **Manual**: on budget, not synced (cash, cards without bank access, BNPL
  accounts). Everything is entered by hand or comes from schedules.
- **Credit card with statements**: `type: creditCard` and synced as a card
  (look for `cards:` overrides, `create_payments`, `payment_account`).
  Statement day: `cards.statement_day` (or the bank's). Payment: transfer
  from `cards.payment_account` (or the account that paid last) about
  `cards.payment_offset_days` / `cards.payment_day` after the statement.
- **Installment debt**: `creditCard` or `lineOfCredit` accounts that get a
  series of `never` schedules transferring into them, or split schedules
  whose parts are interest (a category) plus a transfer into them. The
  payment category in "Credit Card Payments" usually has a monthly target.
  Last installment = latest date of the series.
- **Main account**: the account where `Inflow: Ready to Assign` schedules
  land and most bills leave; usually synced. Forecast this one by default
  for "can I afford" questions; confirm if there are several candidates.
- **Tracking**: `on_budget: false` (`otherLiability`, `otherDebt`,
  `mortgage`, …). Balance only; transfers into them need a category.

## Income

Schedules with category `Inflow: Ready to Assign`: amounts, days of the
month, account. The day income arrives sets the planning horizon ("before
I get paid again").

## Conventions to copy

Before creating anything, look at 3–5 existing items of the same kind and
copy: payee names (short brand vs. bank name), one schedule per contract
or combined, memo language and style, `match:` memos, estimate words,
dates (due day vs. working day), flags.

## Notes from earlier sessions

The auto-memory of this project (MEMORY.md) may hold time-bound to-dos
about the plan (e.g. targets to change at a date). Check it when planning
a month, and verify against the live data before acting.
