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

Create a personal access token at <https://app.ynab.com/settings/developer>.
Then either store it in the keyring (a file only you can read where there is
no keyring):

```shell
ynab auth login
```

or set it in the environment:

```shell
export YNAB_TOKEN=...
```

`--token-file FILE` reads it from a file, or from stdin with `-`.
`ynab auth status` checks the token, `ynab auth logout` removes the stored one.

Commands work on the plan you used last. Pick another with `--plan NAME`, or
set `YNAB_PLAN`.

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

`transactions sync` fetches the bookings of Postbank current accounts and of
the Postbank Mastercard over FinTS. It uses the helper `ynab-fints` in
[`fints/`](fints/README.md), which is based on python-fints. Set it up once:

1. Register a FinTS product id. It is free and the bank requires it.
2. Install the helper: `uv tool install ./fints`.
3. Run `ynab-fints init`, then fill in the product id and your Postbank ID.
4. Run `ynab-fints accounts` and map the accounts to YNAB accounts in its
   configuration.

Then:

```shell
ynab tx sync --dry-run
ynab tx sync
```

`ynab-fints` asks for the PIN, unless the keyring holds it, and for a
BestSign approval when the bank wants one. `sync` leaves out bookings YNAB
already holds: those an earlier sync imported, and those with a transaction
from the bank link or `import-csv` with the same amount and a date at most
`--match-days` apart. It imports the rest the way `import-csv`
does. Do not sync an account that YNAB itself links to the bank.

## Commands

| Command | Operations |
|---|---|
| `user` | the user of the token |
| `plans list \| get \| settings` | plans, a whole plan (or what changed since `--last-knowledge`), its formats |
| `accounts list \| get \| create` | accounts |
| `categories list \| get \| create \| update \| assign` | categories, also for one month (`--month`), the amount assigned in a month |
| `category-groups list \| create \| update` | category groups |
| `months list \| get` | plan months |
| `money-movements list \| groups` | money moved between categories, also by month |
| `transactions list \| get \| create \| update \| update-many \| approve \| delete` | transactions, listed for the plan or by account, category, payee or month |
| `transactions import-csv` | bookings of a bank or credit card CSV export |
| `transactions sync` | bookings of bank accounts and cards, fetched over FinTS with `ynab-fints` |
| `scheduled list \| get \| create \| update \| delete` | scheduled transactions |
| `payees list \| get \| create \| update \| delete` | payees |
| `payee-locations list \| get` | payee locations, of all payees or one |
| `auth login \| status \| logout` | the access token |

`transactions import` calls the import endpoint, which YNAB deprecated: it
imports nothing.

The listings take `--last-knowledge N` for what changed since the
`server_knowledge` of an earlier answer (`-o json`). `ynab completion` writes
shell completion scripts, which complete names of plans, accounts,
categories and payees.

## Development

```shell
make test   # also checks that every operation of the spec has a client method
make lint
make spec   # fetches the current OpenAPI spec into internal/ynab/testdata
```

`internal/ynab` is the API client, one method per operation;
`internal/cli` holds the commands. `YNAB_BASE_URL` points the client at
another server, such as a test double.
