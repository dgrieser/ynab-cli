---
name: ynab
description: Work on the user's real YNAB plan with the ynab CLI of this repo - review and change the schedule (scheduled transactions, bills, income, loan and installment series, card payments), add or fix transactions, assign money and set targets, forecast an account's balance, and check the bank sync service. Use for any request about the user's budget, YNAB, Ready to Assign, schedules, bills, installments, debts, credit card statements and payments, or "can I afford / when does my account go negative".
---

# YNAB: work on the user's plan

This repo is the `ynab` CLI for the YNAB API. The user runs it against
their real plan, and a systemd user service (`ynab-sync.service`, timer
`ynab-sync.timer`) may sync bank accounts into YNAB on its own and rewrite
planned transactions. Every change you make lands in the user's real
finances.

Nothing about the user's plan is written in this skill. Read it from the
setup each time.

## Step 1: discover the setup

```shell
.claude/skills/ynab/scripts/context.sh
```

(from the repo root; else give the absolute path). It prints, read-only:

- the plan, token file and sync config the sync service uses (from its
  `ExecStart`), else `YNAB_PLAN` and `~/.config/ynab-cli/config.yaml`
  (`plan`, `plan_name`); `scripts/ynabsetup.py` finds them, and prints
  them as JSON on its own;
- a `Y="ynab --token-file=… --plan=…"` prefix: set it and use `$Y` for
  every command, so all commands hit the same plan as the sync (if a path
  in it holds spaces, the prefix is shell-quoted: use `eval "$Y …"`);
- the state of the sync service and the last run's INFO/WARN lines;
- the sync settings in effect (`ynab tx sync --show-config`): which YNAB
  accounts are synced (`aqbanking.accounts`), `mode`, and the overrides
  per account under `accounts:`;
- the accounts of the plan.

Then, as the task needs:

```shell
$Y scheduled list -o json        # the schedule
$Y categories list               # this month: assigned, activity, available, targets
$Y months get [YYYY-MM]          # income, assigned, Ready to Assign, age of money
$Y tx list --since 60d -o json   # recent transactions
$Y payees list
```

Work out the roles of the accounts from that data (see
`references/discover.md`): which are synced, which are entered by hand,
which are credit cards with statements, which are debts paid by
installments, where income arrives, which tracking accounts exist.
Do not write what you find into the skill files.

## References

- `references/ynab-method.md`: how YNAB works (rules, Ready to Assign,
  categories, schedules, targets, credit cards, loans, API limits).
- `references/discover.md`: how to read account roles, installment
  series, card statement cycles and conventions out of the live data.
- `references/sync.md`: what `ynab tx sync` does with schedules and
  transactions, how the settings change it, and the rules that follow for
  editing synced accounts. Read before changing anything on a synced
  account.

## CLI notes

- Always use `$Y` (token and plan pinned). `YNAB_PLAN` or a changed default
  would otherwise point commands at another plan.
- Accounts and categories match exactly (case ignored) or by a unique
  part. **Payees on write commands match only exactly** (case ignored):
  any other text creates a new payee. Take the name from `$Y payees list`
  or pass the id.
- Amounts: decimals, `12.50` or `12,50`; outflow negative or `--outflow`.
  `-o json`/`yaml` gives milliunits (÷ 1000).
- Use `-o json` for anything you compute with; text tables are cut.
- One list call beats many `get` calls (API limit 200 requests/hour).

## Safety rules

1. Read the live state first. Never act on remembered numbers.
2. Every write: run it with `--dry-run` first, show the planned changes in
   a short table (date, account, payee, category, amount, frequency), and
   get a yes. A clear, specific instruction from the user ("set the rent
   to 900 from January") is the yes for exactly that change.
3. Never change or delete reconciled transactions. Delete a scheduled or
   real transaction only after showing it and getting a yes.
4. Do not touch `~/.local/state/ynab-cli/`, the systemd units, or run
   `ynab setup`. Changing the sync config needs a yes; keep a `.bak` copy.
5. Leave `ynab tx sync` (without `--dry-run`) to the timer unless the user
   asks. A dry run talks to the bank and may need an approval in the
   banking app: ask first.
6. Before multi-step writes: `systemctl --user is-active ynab-sync.service`
   must be `inactive`, and the next timer run should be minutes away.
7. After writing, read back what changed and report it.

## Tasks

### What is coming / can I afford it

```shell
.claude/skills/ynab/scripts/forecast.py --account ACCOUNT --days 45
.claude/skills/ynab/scripts/forecast.py --account ACCOUNT --until YYYY-MM-DD --json
.claude/skills/ynab/scripts/forecast.py --account ACCOUNT --until YYYY-MM-DD \
    --spend "CATEGORY=CARD" --spend "OTHER CATEGORY"
```

Expands every schedule that touches the account (its own, transfers into
it, split parts transferring into it) and prints the end-of-day balance,
the lowest end-of-day balance and a debits-first lower bound. Overdue
occurrences count as of today. Plan and token come from
`scripts/ynabsetup.py`, as for `context.sh`.

Without `--spend` it is a projection of the schedule only: unscheduled
spending is missing, and card payments exist only as far as they are
scheduled (a sync with `cards.create_payments` plans only the last and the
running statement). Say up to which date card payments are covered.

`--spend CATEGORY[=ACCOUNT]` adds the plan's day-to-day spending of a
category, spread evenly: its Available this month, then what is assigned
in later months. Spent from the forecast account, it is a daily outflow;
spent by a card, it raises the scheduled card payment of the statement it
falls into (statement date from the payment's "Abrechnung DD.MM." memo)
to what the card owes for that statement plus that spending. Find which
categories are spent by which card from the last months' transactions.
Limits are optional and YNAB does not know them: `$Y accounts limit` shows how
far below 0 an account may go (overdraft, card limit) and what is left,
`$Y accounts limit ACCOUNT AMOUNT` sets it, as told by the user. With a limit
the forecast says what is left of it at the lowest balance, or from when it is
exceeded. Without one, do not guess it. For a card, forecast the card itself:
`--account CARD --spend CATEGORY`.

Use this to answer "where will the account land" instead of writing
placeholder transactions into the plan. Report: lowest balance and
date, the big items, the next income, and whether and how long the
account goes below 0.

### Review the schedule

Look for: duplicates (same payee, amount, date); amounts that no longer
match the bookings (`$Y tx list --payee NAME --since 180d`); series that
end soon (last installment of a debt); payees sync will not recognize on
synced accounts (`references/sync.md`); categories with too little
Available for the outflows due in their month (`$Y categories list
--month YYYY-MM`). A target is a funding plan, not money: report categories
with a target but too little Available separately.

### Add a bill or income

```shell
$Y scheduled create --account ACCOUNT --payee "EXACT PAYEE" --category CATEGORY \
    --outflow 25.00 --date YYYY-MM-DD --frequency monthly --memo "…" --dry-run
```

- Income: `--category "Inflow: Ready to Assign"`, `--inflow`.
- Frequencies: `never`, `daily`, `weekly`, `everyOtherWeek`,
  `twiceAMonth`, `every4Weeks`, `monthly`, `everyOtherMonth`,
  `every3Months`, `every4Months`, `twiceAYear`, `yearly`,
  `everyOtherYear`; date at most 5 years ahead.
- Follow the plan's conventions (one schedule per contract, payee naming,
  memo style): look at existing schedules of similar bills first.
- Yearly or quarterly bill (true expense): suggest a target on its category
  (`$Y categories update CAT --goal-target X --goal-frequency monthly`, or
  `--goal-date` for a by-date target).

### Change a schedule

- Not split: `$Y scheduled update ID --outflow 100 --date YYYY-MM-DD`.
  A new date on a recurring schedule moves the whole series.
- Split (e.g. loan installment with interest + principal transfer): the
  API can neither create split schedules nor change their parts or amount;
  `scheduled update` changes only date, memo, flag, frequency. **Never
  delete a split schedule**: it cannot be recreated through the CLI. Give
  the user the exact values to set in the YNAB app.
- Payments into a credit card account that sync settles (see
  `references/sync.md`, card payments): sync resizes, moves or deletes them
  each run. Leave them unless asked; influence them with the sync config.
  For the expected size of a statement still running, use
  `forecast.py --spend`, not placeholder transactions.

### Add a series of installments

One `never` schedule per installment, a transfer from the paying account
into the debt account, on the creditor's due dates (weekend: next working
day). Check how existing series of the same kind are built and copy that.

```shell
for d in 2027-02-15 2027-03-15; do
  $Y scheduled create --account PAYING_ACCOUNT --transfer-to DEBT_ACCOUNT \
      --outflow 50.00 --date "$d" --memo "…" --dry-run
done
```

Series that are splits (interest to a category, principal as transfer)
cannot be created through the API: give the user the list for the app.
Splits on a synced account need the exact bank amount, else sync enters
the booking a second time. Then check the payment category's target for
the months affected.

### Enter a transaction by hand

For accounts the sync does not cover, or a planned outflow on a synced
account that the bank has not booked yet:

```shell
$Y tx create --account ACCOUNT --payee "EXACT PAYEE" --category CATEGORY --outflow 5,00 --date today --dry-run
```

- Dates are today or past: the API rejects future dates on transactions.
  Anything later is `scheduled create`.
- On synced accounts leave it uncleared and without import id; the
  booking books it.
- Estimates (an uncleared outflow whose memo holds one of the sync's
  `estimates.memo_words`, or the `estimates.flag` color): only for one
  known bill the bank has not booked yet, of a roughly known amount. Sync
  uses it up and deletes the rest when its period is over. **Never** use
  them for open-ended spending (the rest of the month's groceries): an
  estimate counts as spent at once, so the category's Available no longer
  shows what is left to spend. Forecast such spending with
  `forecast.py --spend` instead.

### Assign money / plan a month

```shell
$Y months get YYYY-MM
$Y categories assign CATEGORY 500 --month YYYY-MM --dry-run
$Y categories update CATEGORY --goal-target 200 --dry-run
```

- Assign only money that exists. Scheduled income is not money yet.
- Order: bills and schedules due before the next income, debt installments
  (payment categories), true expenses (targets), variable spending, saving.
- Negative Ready to Assign: say so and propose which categories to reduce.
- `assign` replaces the amount; it does not add.
- A raised monthly target applies to the current month too.

### Check the sync

`context.sh` shows the service state and last run. More:

```shell
journalctl --user -u ynab-sync --since today -o cat | grep -v -E '^\+? ?[0-9]:20[0-9]{2}/'   # without AqBanking log lines
$Y tx list --type unapproved --all    # approval queue of the whole plan, not only sync
```

The journal ("Changed N planned transactions" table, INFO lines) records
what a run changed. A run that failed for a bank approval: ask the user to
run `ynab tx sync` in a terminal. Duplicates: `references/sync.md`,
"Duplicates"; never delete either side on your own.

## Reporting

Answer in English. Name accounts, payees and categories exactly as YNAB
shows them. Amounts with two decimals and the plan's currency. Say which
changes were sent and which were only dry runs. Do not echo bank account
numbers.
