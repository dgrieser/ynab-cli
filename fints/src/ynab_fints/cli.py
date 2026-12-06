"""ynab-fints: fetch the bookings of bank accounts and credit cards over FinTS."""

from __future__ import annotations

import argparse
import datetime
import json
import logging
import sys
from pathlib import Path

from fints.exceptions import FinTSError

from . import bank, creditcard
from .config import ConfigError, config_path, load, normalize_id, write_template

DEFAULT_DAYS = 30


def main(argv=None) -> int:
    p = argparse.ArgumentParser(
        prog="ynab-fints",
        description="Fetch the bookings of Postbank accounts and credit cards over FinTS, "
                    "for 'ynab transactions sync'. Questions and messages go to stderr.",
    )
    p.add_argument("-v", "--verbose", action="store_true", help="log the FinTS dialog to stderr")
    sub = p.add_subparsers(dest="command", required=True)

    sub.add_parser("init", help="write a configuration file to fill in")

    pin = sub.add_parser("pin", help="store the PIN in the keyring, or delete it")
    pin.add_argument("action", choices=["set", "delete"])

    sub.add_parser("accounts", help="list the accounts the bank offers and their ids")

    fetch = sub.add_parser("fetch", help="print the bookings of the configured accounts as JSON")
    fetch.add_argument("--since", type=_date, help=f"first day (default: {DEFAULT_DAYS} days ago)")
    fetch.add_argument("--until", type=_date, help="last day (default: today)")
    fetch.add_argument("--account", action="append", default=[], metavar="ID",
                       help="only this account (IBAN or card number); repeat for more")
    fetch.add_argument("--raw-dir", type=Path, help="also save what the bank answered for cards here, to debug")

    args = p.parse_args(argv)
    logging.basicConfig(stream=sys.stderr, level=logging.DEBUG if args.verbose else logging.WARNING,
                        format="%(levelname)s %(name)s: %(message)s")
    try:
        return {"init": cmd_init, "pin": cmd_pin, "accounts": cmd_accounts, "fetch": cmd_fetch}[args.command](args)
    except ConfigError as e:
        print(f"ynab-fints: {e}", file=sys.stderr)
        return 2
    except FinTSError as e:
        print(f"ynab-fints: bank: {e}", file=sys.stderr)
        return 1


def _date(s: str) -> datetime.date:
    try:
        return datetime.date.fromisoformat(s)
    except ValueError:
        raise argparse.ArgumentTypeError(f"not a date YYYY-MM-DD: {s}") from None


def cmd_init(args) -> int:
    path = config_path()
    if write_template(path):
        print(f"wrote {path}: fill in product_id and user_id, then run 'ynab-fints accounts'")
    else:
        print(f"{path} exists, left as is")
    return 0


def cmd_pin(args) -> int:
    cfg = load()
    if args.action == "delete":
        print("PIN deleted" if bank.delete_pin(cfg) else "no PIN stored", file=sys.stderr)
        return 0
    import getpass

    pin = getpass.getpass(f"PIN of {cfg.user_id}: ", stream=sys.stderr)
    if not pin:
        print("ynab-fints: empty PIN, nothing stored", file=sys.stderr)
        return 1
    bank.store_pin(cfg, pin)
    print(f"PIN stored in the keyring (service {bank.KEYRING_SERVICE}, user {cfg.user_id})", file=sys.stderr)
    return 0


def cmd_accounts(args) -> int:
    cfg = load()
    with bank.Session(cfg) as s:
        accounts = s.accounts()
        mechanisms = s.client.get_tan_mechanisms()
        current = s.client.get_current_tan_mechanism()
    rows = [("ID", "KIND", "PRODUCT", "YNAB ACCOUNT", "OPERATIONS")]
    for a in accounts:
        rows.append((a.id, a.kind, a.name, cfg.accounts.get(a.id, "-"), " ".join(a.operations)))
    widths = [max(len(r[i]) for r in rows) for i in range(4)]
    for r in rows:
        print("  ".join(c.ljust(w) for c, w in zip(r, widths)) + "  " + r[4])
    print()
    print("TAN procedures: " + ", ".join(
        f"{k} {m.name}" + (" (in use)" if k == current else "") for k, m in mechanisms.items()))
    unknown = set(cfg.accounts) - {a.id for a in accounts}
    for i in sorted(unknown):
        print(f"ynab-fints: {cfg.path}: account {i} is not offered by the bank", file=sys.stderr)
    return 0


def cmd_fetch(args) -> int:
    cfg = load()
    until = args.until or datetime.date.today()
    since = args.since or until - datetime.timedelta(days=DEFAULT_DAYS)
    if since > until:
        print("ynab-fints: --since is after --until", file=sys.stderr)
        return 2
    wanted = {normalize_id(a) for a in args.account} or set(cfg.accounts)
    if not wanted:
        print(f"ynab-fints: no accounts in [accounts] of {cfg.path}", file=sys.stderr)
        return 2
    out, failed = [], False
    with bank.Session(cfg) as s:
        offered = {a.id: a for a in s.accounts()}
        for account_id in sorted(wanted):
            a = offered.get(account_id)
            if a is None:
                print(f"ynab-fints: account {account_id} is not offered by the bank", file=sys.stderr)
                failed = True
                continue
            try:
                bookings, statement = s.fetch(a, since, until, args.raw_dir)
            except (FinTSError, ValueError, creditcard.ParseError) as e:
                print(f"ynab-fints: {account_id}: {e}", file=sys.stderr)
                failed = True
                continue
            # Not every bank honours the date range.
            bookings = [b for b in bookings if since.isoformat() <= b["date"] <= until.isoformat()]
            entry = {
                "id": a.id,
                "kind": a.kind,
                "name": a.name,
                "ynab_account": cfg.accounts.get(a.id),
                "bookings": bookings,
            }
            if statement:
                entry["statement"] = statement
            out.append(entry)
            print(f"{a.id} ({a.name}): {len(bookings)} bookings", file=sys.stderr)
    json.dump({"since": since.isoformat(), "until": until.isoformat(), "accounts": out},
              sys.stdout, ensure_ascii=False, indent=2)
    sys.stdout.write("\n")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
