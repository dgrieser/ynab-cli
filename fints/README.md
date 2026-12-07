# ynab-fints

`ynab-fints` fetches the bookings of Postbank current accounts and the Postbank
Mastercard over FinTS (HBCI with PIN/TAN). `ynab transactions sync` runs it and
imports what it prints into YNAB. Use it for accounts YNAB cannot link, such as
the Postbank credit card.

`ynab transactions sync` fetches with AqBanking by default, which needs no
product registration of its own (see the README of ynab-cli). To use
`ynab-fints` instead, set it as the fetcher in `~/.config/ynab-cli/sync.yaml`:

```yaml
fetcher: ynab-fints
```

It builds on [python-fints](https://github.com/raphaelm/python-fints):

- Current accounts are fetched with HKKAZ (MT940) or HKCAZ (camt).
- python-fints has no support for credit cards with HKKKU, the request Postbank
  offers for its Mastercard. `ynab_fints.creditcard` adds HKKKU, following the
  [lib-fints implementation](https://github.com/robocode13/lib-fints/pull/40).
  That implementation was checked against Postbank card statements, but
  `ynab-fints` has not been tested against the bank yet.

## Before the first run: register a product id

Banks only accept FinTS clients that are registered with Die Deutsche
Kreditwirtschaft. Registering is free: download the form from
<https://www.fints.org/de/hersteller/produktregistrierung>, fill it in
completely (product category "PC/MacOS-Software") and email it to
registrierung@hbci-zka.de. The registration id comes by email, usually within
10 to 15 working days, and goes into `product_id` in the configuration. Do not
use the id of another program.

## Install

Python 3.11 or later and [uv](https://docs.astral.sh/uv/):

```sh
uv tool install ./fints     # from the root of the repository; puts ynab-fints on PATH
```

Install it again after changing the code (`uv tool install --reinstall ./fints`).

## Set up

```sh
ynab-fints init             # writes ~/.config/ynab-fints/config.toml (mode 0600)
$EDITOR ~/.config/ynab-fints/config.toml   # product_id, user_id (your Postbank ID)
ynab-fints pin set          # optional: keep the PIN in the keyring; otherwise it is asked each run
ynab-fints accounts         # log in, approve in BestSign, list the accounts and their ids
```

1. `ynab-fints accounts` asks you to choose a TAN procedure. Choose BestSign
   (decoupled: you approve in the app, there is no TAN to type).
2. It lists each account with its id (the IBAN, or for a card the card number),
   its kind (`giro`, `card` or `other`) and the FinTS operations the bank allows
   for it.
3. A `card` with `HKKKU` among its operations can be fetched.
4. Map the accounts to YNAB accounts in `[accounts]` of the configuration:

```toml
[accounts]
"DE00100100100000000000" = "Konto"
"5415000000000000" = "Mastercard"
```

Only mapped accounts are fetched.

Do not map an account that is linked to the bank in YNAB. Both would import
its bookings, so each one would appear twice.

## Sync

```sh
ynab transactions sync --dry-run    # fetch and show what would be imported
ynab transactions sync              # import the last 30 days
ynab transactions sync --since 2026-11-01 --approved
```

`sync` runs `ynab-fints fetch`, which logs in and may ask for a BestSign
approval, and prints the bookings of all mapped accounts as JSON. For each
account, `sync` then:

1. Leaves out the bookings YNAB holds already: those an earlier sync
   imported, and those with a transaction from the bank link or `import-csv`
   with the same amount and a date at most `--match-days` (default 5) apart.
2. Imports the rest with an import id from amount, date and text. YNAB matches
   them to transactions you entered by hand or from a schedule, as with
   `import-csv`.

The bookings are cleared, and left for review unless `--approved`. Then
`sync` brings planned transactions, estimates and card payments in line with
the bookings; the main [README](../README.md#syncing-with-the-bank-over-fints)
tells how.

For a card, `fetch` also prints what the bank says about its statements: the
balance and the days of the last and the next statement. Each card booking
says whether it was `billed` on a statement yet.

Fetching and importing can also be done in two steps:

```sh
ynab-fints fetch --since 2026-11-01 > bookings.json
ynab transactions sync --input bookings.json
```

### Approvals

PSD2 rules decide when the bank asks for an approval:

- Logging in asks for one about every 90 days.
- Bookings older than 90 days may need one each time.

`ynab-fints` keeps the client state the bank assigns (system id, bank and user
parameters, TAN procedure) in `~/.local/state/ynab-fints/client.bin`, mode 0600.
The PIN is never written there.

## When the card does not work

The HKKKU answer is parsed by position. If `fetch` fails on a card or shows
wrong amounts, save what the bank answered:

```sh
ynab-fints fetch --account CARDNUMBER --raw-dir /tmp/hikku -v
```

`/tmp/hikku/CARDNUMBER.hikku.txt` holds the raw segments. They contain your
bookings, so delete the folder when you are done.

## Development

```sh
cd fints
uv run pytest
```
