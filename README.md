# ynab

A command line for the [YNAB API](https://api.ynab.com). Every operation of
the API (45 in spec 1.95.0) has a command, so you can read and change your
plans (budgets) from a terminal or a script.

- Name things the way you see them: accounts, categories, category groups,
  payees and plans by name or id. A name matches exactly, ignoring case, or
  else by the part of it you type. When several match, you pick one at the
  terminal; in a script, the error lists them.
- Type amounts as decimals in your currency, `12.50` or `12,50`. Outflows are
  negative, or use `--outflow` and `--inflow`.
- Read tables at the terminal, or get `json`, `yaml`, `csv`, `tsv` or
  `markdown` with `-o`. JSON and YAML carry the data as the API returns it,
  with amounts in milliunits.
- Try a change first: `--dry-run` prints the request instead of sending it.

## Install

```shell
make install                 # builds ./bin/ynab and installs it to /usr/local/bin
make install PREFIX=~/.local # or somewhere else
```

It needs Go 1.27 or newer.

## Set up

`ynab setup` walks through all of it: it asks for the access token, checks it
and stores it, asks for the plan to use by default, and sets up the sync of
bank accounts (below) if you want it. At the end you can enter overdraft and
card limits. It suggests settings from your
transactions of the last 180 days, such as how late bills are booked and when
the card is paid. Run it again to change an answer; it offers the current ones.

`ynab setup edit` changes one group of the settings of the sync without the
rest: `matching`, `bills`, `shops`, `estimates` or `cards`; `limits` changes the
limits of accounts. It asks which, or takes the name: `ynab setup edit cards`.

By hand: create a personal access token at
<https://app.ynab.com/settings/developer>. Then either store it in the keyring
(a file only you can read where there is no keyring):

```shell
ynab auth login
```

or set it in the environment:

```shell
export YNAB_TOKEN=...
```

`--token-file FILE` reads it from a file, or from stdin with `-`.
`ynab auth status` checks the token, `ynab auth logout` removes the stored one.

Commands work on the plan `--plan NAME` or `YNAB_PLAN` names, else on the
default plan set with `ynab plans use NAME` (kept in
`~/.config/ynab-cli/config.yaml`), else on the plan you used last.
`ynab plans use --clear` removes the default.

The same file can keep how far below 0 an account may go, such as an overdraft
or the limit of a credit card, which YNAB does not know. It is optional:
`ynab accounts limit Checking 3500` sets it, `ynab accounts limit` shows what
is left, as does `ynab accounts list`. `ynab setup` and `ynab setup edit limits`
ask for them too. They keep it by the id of the account; written by hand, the
name works as well, and counts in every plan.

```yaml
limits:
  Checking: 3500
  Mastercard: 2000
```

## Examples

```shell
ynab plans list
ynab accounts list
ynab categories list --month previous
ynab months get                                 # this month with its categories

ynab transactions list                          # the last 30 days
ynab tx list --account Checking --since 2026-01-01
ynab tx list --category Groceries --month current
ynab tx list --type unapproved --all

ynab tx create --account Checking --payee REWE --category Groceries --outflow 42,17
ynab tx create --account Checking --transfer-to Savings --outflow 500
ynab tx create --account Visa --payee Amazon \
    --split -25:Household --split -14.99:Books::Paperback
ynab tx update 0a1b2c3d-... --memo "Team lunch" --flag none
ynab tx approve 0a1b2c3d-... 4e5f6a7b-...

ynab categories assign Groceries 450 --month next
ynab categories update Vacation --goal-target 1500 --goal-date 2027-07-01

ynab scheduled create --account Checking --payee Landlord --category Rent \
    --outflow 950 --date 2027-01-01 --frequency monthly
```

A split transaction takes one `--split AMOUNT:CATEGORY[:PAYEE[:MEMO]]` per
part. The amounts are signed like `--amount`, and they add up to the amount of
the transaction, which may then be left out. A payee of `>ACCOUNT` makes the
part a transfer to or from that account, such as the repayment of a loan:

```shell
ynab tx update 0a1b2c3d-... --split -62.12:Interest --split "-171.08::>Car Loan"
```

Commands that create or change something also take `--json FILE` (or `-` for
stdin) with the body as the API defines it, for fields the flags do not
cover:

```shell
ynab tx create --json transactions.json              # one transaction, or an array of them
echo '[{"id":"0a1b2c3d-...","cleared":"cleared"}]' | ynab tx update-many --json -
```

## Importing CSV exports

Accounts YNAB cannot link, such as a Postbank credit card, can be filled from
the CSV exports of online banking. `transactions import-csv` reads the
Postbank exports of a current account ("Umsätze") and of a credit card
("Kreditkartentransaktionen"):

```shell
ynab tx import-csv --account Mastercard ~/Downloads/Kreditkartentransaktionen_*.csv --dry-run
ynab tx import-csv --account Mastercard ~/Downloads/Kreditkartentransaktionen_*.csv
```

Each booking gets an import id from its amount, date and text, so bookings
already in YNAB are skipped and exports can be imported again, also when
they overlap. The ids differ from those of YNAB's own file import and bank
link, so use one or the other on an account.
YNAB matches a new booking to a transaction entered by hand or from a
schedule on the same account, with the same amount and a date at most 10
days apart. A booking goes to an existing payee whose name its merchant
starts with ("Lidl sagt Danke" to "Lidl"); others get a new payee. The
bookings are cleared and left for review in YNAB unless `--approved`.

## Syncing with the bank over FinTS

`transactions sync` fetches the bookings of bank accounts and credit cards
over FinTS with [AqBanking](https://www.aquamaniac.de/rdm/projects/aqbanking)
and imports them. It was written for Postbank (current accounts and the
Mastercard) and works with any bank AqBanking reaches. `ynab setup` sets it
up:

1. It checks for AqBanking 6.5.6 or later, which waits for approvals in the
   banking app (BestSign). Where it is missing, it shows how to install it:
   [aqbanking-deb](https://github.com/dgrieser/aqbanking-deb) has packages
   for Ubuntu 26.04 (amd64) and Raspberry Pi OS 11 (armhf), and builds them
   for other systems.
2. It adds your bank login to AqBanking with `aqhbci-tool4`, shows each
   command first and runs it on your terminal: AqBanking asks for your PIN,
   and the bank for an approval in the app. It selects the TAN method
   (BestSign-Push, approved in the app), names the device that approves (the
   TAN medium, which Postbank wants) and fetches your accounts.
3. It asks which YNAB account each bank account goes to
   (`aqbanking.accounts`), and how to match bookings (below). Where AqBanking
   fetches no bookings of an account, it sets the account flag
   `preferCamtDownload`: Postbank sends those of current accounts only as
   camt.
4. It offers a dry run, and a systemd timer that syncs on its own.

Then:

```shell
ynab tx sync --dry-run
ynab tx sync
```

AqBanking asks for the PIN, and for a BestSign approval when the bank wants
one. Without a terminal, as in the systemd service, it asks nothing: the PIN
comes from `aqbanking.pin_file`, a file only you can read, and a run for which
the bank wants an approval fails. Run `ynab tx sync` by hand then. See what
the service did with `journalctl --user -u ynab-sync`.

Another fetcher is any program that prints the bookings as `ynab-fints fetch`
does: the helper `ynab-fints` in [`fints/`](fints/README.md), based on
python-fints, needs a FinTS product id registered with the Deutsche
Kreditwirtschaft. Set `fetcher: ynab-fints` to use it.

`sync` works in one of two modes, set with `mode` for all accounts or per
account under `accounts`. The two do not mix: with `mode: plain`, the
settings of mode rules are an error.

- **plain** imports the bookings the way `import-csv` does: with import ids
  and the bank's payee names. YNAB does the rest: it matches them to what you
  entered or scheduled, applies its payee rename rules and categories.
  Reservations are left out. So are bookings up to the newest one YNAB holds
  from elsewhere (its bank link, `import-csv`, an earlier sync in mode rules),
  as YNAB would take them for new ones. Nothing else changes.
- **rules** (the default) does all of it itself, and YNAB matches nothing:
  bookings go in without import id. A booking held already is left out: one
  a transaction holds from an earlier sync (sync keeps which in
  `~/.local/state/ynab-cli/sync-links-*.json`), or one with a transaction
  from the bank link or `import-csv`, or entered by hand and cleared, of the
  same amount and at most `match_days` apart. Each other booking books, in
  this order:
  an open transaction of its amount at most `planned.exact_days` (10) apart,
  whatever its payee; a reservation; a planned transaction as below. Booked,
  it is cleared and takes the amount and date of the bank. Else it is entered
  from the next occurrence of a schedule of its payee and amount (within
  `planned.tolerance`) at most `match_days` apart, and the schedule moves on
  to the occurrence after, or goes when none follows. On a card, a booking
  into it may also be entered from a payment another account scheduled into
  the card (within `planned.payment_tolerance`), as the other side of that
  transfer: the bank of the card often books the payment first. The rest is
  entered in the category of the payee's latest transaction, or without a
  category where the amount is more than `categories.max_factor` (3) times the
  largest of the payee in that category (a refund: `categories.refund_factor`,
  1).

The bank gives every purchase paid by a payment service such as PayPal the same
name. For the services in `payees.services`, a booking goes by the shop its
purpose names ("Ihr Einkauf bei Nintendo"), and the name of the service teaches
no aliases. A payment planned as one to the service is still found. None is set
by default: `ynab setup` and `ynab setup edit shops` offer PayPal, and sync
points out PayPal bookings until that was answered. An empty list is a no.

```yaml
payees:
  services:
    - bank_name: '^paypal\b'                       # regular expressions, case ignored
      shop: 'Ihr\s+Einkauf\s+bei\s+(\S.*)'         # the first group is the shop
```

An occurrence entered from a booking on its day or later may be entered by
YNAB, or one of its apps, as well. For `7` days sync looks for such a copy
(YNAB gives it the id of the schedule and the date) and deletes it while it
is uncleared and not imported.

Card purchases the bank has only reserved so far ("Vorgemerkt") are entered
in mode rules uncleared, with a memo starting `Vorgemerkt:`
(`reservations.memo`; `reservations.enabled: false` leaves them out), unless
a transaction of that amount is entered already. Once the bank books one,
sync books the reservation with it, and its category stays; a reservation
the bank drops is deleted. Do not sync an account that YNAB itself links to
the bank: unlink it in YNAB once `sync` works for it.

Switching from rules to plain, the import starts after the newest booking
sync entered. Switching from plain to rules, the bookings imported already
are held by their transactions.

In mode rules, `sync` also brings what you planned in line with what the
bank booked. Card
accounts are synced first, so their payments are set before the current
account books them.

- **Planned transactions.** A transaction entered by hand or from a schedule
  and not yet cleared takes the amount and date of its booking when the bank
  booked a different amount. The booking must be of the same payee, within
  `planned.tolerance` (30 %) of the amount and at most `match_days` apart. A
  bank name counts as the same payee when earlier imports of it got that YNAB
  payee, so "Familienkasse" finds "Kindergeld", or when `payees.aliases`
  says so. Of an imported name such as "Klarna Bank AB - Purchase at Lidl",
  only the part before the first " - " counts.
- **Memos.** The memo of a planned transaction or an estimate can pick out
  its bookings when the payee names differ. `match: aral|shell` in the memo
  (`memo.key`) is a regular expression for the bank name and memo of the
  booking, case ignored, up to a `;` or the end of the memo; such a pair
  may be off by `memo.tolerance` percent where that allows more than
  `planned.tolerance` or `planned.payment_tolerance`. A reference in
  the memo, such as a customer or contract number of at least six letters and
  digits (`memo.reference_length`), matches a booking whose memo holds it
  too.
- **Estimates.** An outflow flagged orange (`estimates.flag`), or with one of
  `estimates.memo_words` ("Schätzung", "Platzhalter", ...) in its memo, stands
  for spending still to come. On a card that is until the next statement;
  elsewhere it is for `estimates.days`. New bookings of its payee, or else of
  its category, use it up. The booking of a reservation uses up only the
  estimates dated before the reservation: one entered on its day or later
  counted it already. What is left is deleted once the period is over,
  which on a card means once the bank has made the statement. A transfer
  marked this way is a planned card payment, and it takes the amount of a
  booking within `planned.payment_tolerance` (50 %) of it.
- **Card payments.** The payment of a card statement is planned as a transfer
  into the card, entered or scheduled once, at most `cards.payment_days` (25)
  after the statement. It takes what the card owes at the end of the
  statement period: an estimate, including the estimates and scheduled
  transactions still standing, while the period runs, and the amount due once
  it is over. Bookings the bank has not billed yet count for the next
  statement. Statements close on the days the bank names, or on
  `cards.statement_day` (10). With `cards.create_payments`, sync plans a payment where none is
  planned: a transfer scheduled once from `cards.payment_account` (else the
  account that paid the card last), on the day the bank takes it
  (`cards.payment_offset_days` after the statement, or the first
  `cards.payment_day` of the month after it, else at the end of
  `cards.payment_days`), for what the card owes. It then grows with the
  bookings like any planned payment. With `cards.estimate_minimum`
  (`average` or `median`), the payment of a statement still running is
  planned at no less than the card was used for in the last
  `cards.estimate_months` (6) statements, transfers left out.

`--dry-run` lists every change without making it. `--review` (mode rules)
starts after the last transaction you reconciled and asks before each change:
which transactions the bookings book, which are entered from a schedule, and
for each new booking whether to enter it, let a transaction you pick take it,
or ignore it for good (kept in the links file). Estimate changes,
reservations and card payments are asked too. `ynab setup` offers it for the
first sync, so nothing is entered twice when the regular syncs start.

### Settings

`sync` reads its settings from `~/.config/ynab-cli/sync.yaml`, or from the
file `--config` or `$YNAB_SYNC_CONFIG` names. Every key is optional; a key
the file misspells is an error. The section `accounts` holds settings of
single YNAB accounts, which go over the others. The flags `--approved`,
`--match-days`, `--estimate-flag`, `--statement-day`, `--payment-days` and
`--fetcher` go over both. `ynab tx sync --show-config` prints the settings in
effect, with every key. `ynab setup` writes the settings that differ from the
defaults, which are:

```yaml
fetcher: aqbanking      # or a program that prints what 'ynab-fints fetch' prints
aqbanking:
  command: aqbanking-cli
  config_dir: ""        # the configuration folder of AqBanking; "" for ~/.aqbanking
  pin_file: ""          # the PIN for runs without a terminal: PIN_<BLZ>_<user> = "..."
  accounts: {}          # IBAN or card number: YNAB account
mode: rules             # rules: sync matches itself; plain: import as from a file, YNAB matches
approved: false         # approve the bookings instead of leaving them for review
match_days: 5           # how far apart a booking and its transaction in YNAB may be
look_back_days: 45      # how far before the first booking to read the planned transactions
payees:
  min_word_length: 3    # the first word this long of a name must be in the other name
  learn_aliases: true   # a bank name stands for the YNAB payees earlier imports of it got
  aliases: {}           # YNAB payee: [regular expressions of bank names], case ignored
  services: null        # payment services: bank_name and shop, see above; []: none
categories:
  max_factor: 3         # times the payee's largest amount a booking may be to take its last category; 0: any
  refund_factor: 1      # the same for an amount the other way round
memo:
  key: "match:"         # "match: REGEX" in a memo picks out bookings; "" for none
  references: true      # a reference in the memo picks out bookings that hold it
  reference_length: 6   # letters and digits, with a digit in it
  tolerance: 50         # percent a pair picked out by "match:" may be off
  purpose: true         # once booked, a planned memo is followed by the bank's purpose
planned:
  adjust: true          # planned transactions take the amount the bank booked
  tolerance: 30         # percent, for a transaction of the same payee
  payment_tolerance: 50 # percent, for a planned payment (transfer)
  exact_days: 10        # how far apart an open transaction of the same amount, any payee, may be
estimates:
  enabled: true         # bookings use up estimates
  flag: orange          # the flag that marks an estimate; "" for none
  memo_words: [schätzung, schaetzung, platzhalter, estimate]
  days: 5               # how long an estimate stands outside a card
  by_payee: true        # bookings of its payee use it up
  by_category: true     # then bookings of its category
  delete_when_over: true
  settle_days: 3        # days after a period without a bank statement until it counts as over
cards:
  statement_day: 10     # where the bank does not name the statement days
  payment_days: 25      # how long after a statement its payment may be planned
  settle_payments: true # set the planned payments to what the card owes
  unbilled_to_next: true
  payment_offset_days: 0 # move scheduled payments to this many days after the statement; 0 leaves them
  payment_day: 0        # or to this day of the month after the statement; 0 leaves them
  estimate_minimum: ""  # average or median: plan a running statement at no less than the last ones
  estimate_months: 6    # how many statements estimate_minimum looks back on
  create_payments: false # plan the payment of a statement where none is planned
  payment_account: ""   # the account that pays the card; "" for the one that paid it last
reservations:
  enabled: true         # enter what the bank has only reserved, uncleared
  memo: "Vorgemerkt: "  # starts their memo: sync knows its own by it
accounts: {}
```

For example:

```yaml
aqbanking:
  accounts:
    DE12100100100123456789: Konto
    5232XXXXXXXX9649: Mastercard
payees:
  aliases:
    Kindergeld: ['familienkasse']
accounts:
  Mastercard:
    cards:
      statement_day: 10
      payment_days: 7
  Konto:
    estimates:
      days: 10
```

## Web pages

`ynab serve` shows all money in and out of a current account and a credit
card, month by month: what was entered, what is scheduled and the daily
spending still to come, each with the balances after it. The pages can be
searched, filtered and printed. They are in German or English and in light or
dark colors, as the browser asks for; both can be switched on the page.

What they show is set in `~/.config/ynab-cli/config.yaml`:

```yaml
web:
  account: Checking
  card: Visa
  spending: [Groceries, Fuel]   # categories of the daily spending, by the start of their names
  statement_day: 10             # optional: the day the card's statement closes on
  until_statement:              # optional: the most to spend by card up to it, by month
    2027-01: "230.00"
  first_month: 2027-01          # default: the current month; at most the last 12 are shown
```

The pages never ask YNAB: they show a snapshot
(`~/.local/state/ynab-cli/web.json`) that `ynab transactions sync` renews after
each run that succeeded, so changes to these settings show after the next one.

**There is no login.** The server listens on `127.0.0.1:8347` only, and answers
only to `localhost`, IP addresses and the names given with `--host`. To run it
on its own and show it below a path of a web server:

```ini
# ~/.config/systemd/user/ynab-serve.service
[Unit]
Description=Web pages of the YNAB plan

[Service]
ExecStart=/usr/local/bin/ynab serve --base-path /ynab --host home.example.com
Restart=on-failure

[Install]
WantedBy=default.target
```

```lighttpd
# the path and the host are passed on as they are, and only the home network gets in
$HTTP["url"] =~ "^/ynab(/|$)" {
    $HTTP["remoteip"] != "192.168.178.0/24" { url.access-deny = ( "" ) }
    proxy.server = ( "" => ( ( "host" => "127.0.0.1", "port" => 8347 ) ) )
}
```

## Commands

| Command | Operations |
|---|---|
| `user` | the user of the token |
| `plans list \| get \| settings \| use` | plans, a whole plan (or what changed since `--last-knowledge`), its formats, the default plan |
| `accounts list \| get \| create \| limit` | accounts, and how far below 0 they may go |
| `categories list \| get \| create \| update \| assign` | categories, also for one month (`--month`), the amount assigned in a month |
| `category-groups list \| create \| update` | category groups |
| `months list \| get` | plan months |
| `money-movements list \| groups` | money moved between categories, also by month |
| `transactions list \| get \| create \| update \| update-many \| approve \| delete` | transactions, listed for the plan or by account, category, payee or month |
| `transactions import-csv` | bookings of a bank or credit card CSV export |
| `transactions sync` | bookings of bank accounts and cards, fetched over FinTS with AqBanking |
| `scheduled list \| get \| create \| update \| delete` | scheduled transactions |
| `payees list \| get \| create \| update \| delete` | payees |
| `payee-locations list \| get` | payee locations, of all payees or one |
| `serve` | web pages with the money in and out of each month |
| `setup` | token, default plan and sync, step by step |
| `setup edit` | one group of the settings of the sync, or the limits of accounts |
| `auth login \| status \| logout` | the access token |

`transactions import` calls the import endpoint, which YNAB deprecated: it
imports nothing.

The listings take `--last-knowledge N` for what changed since the
`server_knowledge` of an earlier answer (`-o json`). `ynab completion` writes
shell completion scripts, which complete names of plans, accounts,
categories and payees. The names
offered are kept for ten minutes in the cache directory
(`~/.cache/ynab-cli`).

## Development

```shell
make test   # also checks that every operation of the spec has a client method
make lint
make spec   # fetches the current OpenAPI spec into internal/ynab/testdata
```

`internal/ynab` is the API client, one method per operation;
`internal/cli` holds the commands, `internal/web` the pages of `ynab serve`. `YNAB_BASE_URL` points the client at
another server, such as a test double.
