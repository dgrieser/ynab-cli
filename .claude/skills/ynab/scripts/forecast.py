#!/usr/bin/env python3
"""Project the balance of a YNAB account from its scheduled transactions.

Reads the live plan through the ynab CLI (read-only), expands every
scheduled transaction that touches the account up to --until, and prints
each occurrence with the running balance. It counts:

  - scheduled transactions of the account itself,
  - scheduled transfers from other accounts into it (negated),
  - parts of split schedules of other accounts that transfer into it.

The expansion follows the same rules as 'occurrences' in
internal/cli/syncrun.go: month-based frequencies keep the day of the first
occurrence (clamped to the month's last day).

Balances are end of day. Occurrences already overdue (due before today, not
entered yet) are applied as of today. "debits first" is a lower bound for
the bank account: all outflows of a day before its inflows.

It is a projection of the schedule only: unscheduled spending is missing.

Usage:
  forecast.py --account ACCOUNT [--until YYYY-MM-DD | --days N] [--plan ID] [--json]

Plan and token are found by ynabsetup.py, as for scripts/context.sh.
"""

import argparse
import calendar
import datetime as dt
import json
import os
import subprocess
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from ynabsetup import command, setup  # noqa: E402

LIMIT = 5000  # occurrences per schedule

MONTHS = {"monthly": 1, "everyOtherMonth": 2, "every3Months": 3, "every4Months": 4,
          "twiceAYear": 6, "yearly": 12, "everyOtherYear": 24}
DAYS = {"daily": 1, "weekly": 7, "everyOtherWeek": 14, "every4Weeks": 28}


def ynab(cmd, *args):
    out = subprocess.run(cmd + list(args) + ["-o", "json"], check=True, capture_output=True, text=True).stdout
    return json.loads(out)


def month_day(year, month, day):
    year += (month - 1) // 12
    month = (month - 1) % 12 + 1
    return dt.date(year, month, min(day, calendar.monthrange(year, month)[1]))


def parse(v):
    try:
        return dt.date.fromisoformat(v)
    except (TypeError, ValueError):
        return None


def occurrences(s, end):
    d = parse(s.get("date_next"))
    first = parse(s.get("date_first")) or d
    if d is None:
        print(f"warning: schedule {s.get('id')} has no valid next date, left out", file=sys.stderr)
        return []
    freq = s["frequency"]
    out = []
    for _ in range(LIMIT):
        if d > end:
            break
        out.append(d)
        if freq == "never":
            break
        if freq in MONTHS:
            m = MONTHS[freq]
            k = (d.year * 12 + d.month - first.year * 12 - first.month) // m
            total = first.year * 12 + first.month - 1 + (k + 1) * m
            d = month_day(total // 12, total % 12 + 1, first.day)
        elif freq in DAYS:
            d += dt.timedelta(days=DAYS[freq])
        elif freq == "twiceAMonth":
            lo, hi = first.day, first.day + 15
            if lo > 15:
                lo, hi = lo - 15, lo
            h = month_day(d.year, d.month, hi)
            d = h if h > d else month_day(d.year, d.month + 1, lo)
        else:
            print(f"warning: schedule {s.get('id')}: unknown frequency {freq!r}, only its next date counted",
                  file=sys.stderr)
            break
    else:
        if d <= end:
            sys.exit(f"schedule {s.get('id')} has more than {LIMIT} occurrences up to {end}: shorten the horizon")
    return out


def main():
    p = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    p.add_argument("--account", required=True, help="account name or id")
    p.add_argument("--until")
    p.add_argument("--days", type=int, default=45)
    p.add_argument("--json", action="store_true")
    p.add_argument("--plan", help="plan id; default as described above")
    a = p.parse_args()
    ctx = command(setup(a.plan))
    today = dt.date.today()
    end = dt.date.fromisoformat(a.until) if a.until else today + dt.timedelta(days=a.days)

    accounts = [x for x in ynab(ctx, "accounts", "list")["accounts"] if not x.get("deleted")]
    found = [x for x in accounts if x["id"] == a.account]
    if not found:
        found = [x for x in accounts if x["name"].lower() == a.account.lower() and not x.get("closed")]
    if len(found) != 1:
        sys.exit(f"account {a.account!r}: {len(found)} matches; give its exact name or id")
    acc = found[0]
    sched = ynab(ctx, "scheduled", "list")["scheduled_transactions"]

    rows = []
    for s in sched:
        if s.get("deleted"):
            continue
        if s["account_id"] == acc["id"]:
            amount = s["amount"]
            label = s.get("category_name") or ""
        elif s.get("transfer_account_id") == acc["id"]:
            amount = -s["amount"]
            label = "transfer from " + s["account_name"]
        else:
            amount = -sum(x["amount"] for x in s.get("subtransactions", [])
                          if not x.get("deleted") and x.get("transfer_account_id") == acc["id"])
            if amount == 0:
                continue
            label = "split part from " + s["account_name"]
        for d in occurrences(s, end):
            due = d.isoformat()
            d = max(d, today)  # overdue: still to come, as of today
            rows.append({"date": d.isoformat(), "due": due, "payee": s.get("payee_name") or "", "label": label,
                         "memo": s.get("memo") or "", "amount": amount, "frequency": s["frequency"], "id": s["id"]})
    rows.sort(key=lambda r: (r["date"], -r["amount"]))
    bal = acc["balance"]
    low = (bal, today.isoformat())       # lowest end-of-day balance
    worst = (bal, today.isoformat())     # debits of a day before its credits
    for i, r in enumerate(rows):
        if i == 0 or rows[i - 1]["date"] != r["date"]:
            day = [x["amount"] for x in rows if x["date"] == r["date"]]
            debit = bal + sum(x for x in day if x < 0)
            if debit < worst[0]:
                worst = (debit, r["date"])
        bal += r["amount"]
        r["balance"] = bal
        if (i + 1 == len(rows) or rows[i + 1]["date"] != r["date"]) and bal < low[0]:
            low = (bal, r["date"])

    if a.json:
        json.dump({"account": acc["name"], "start_balance": acc["balance"], "until": end.isoformat(),
                   "rows": rows, "lowest_end_of_day": {"balance": low[0], "date": low[1]},
                   "lowest_debits_first": {"balance": worst[0], "date": worst[1]}}, sys.stdout, indent=2)
        print()
        return
    eur = lambda m: f"{m / 1000:>10.2f}"
    print(f"{acc['name']}: balance today {eur(acc['balance']).strip()}, until {end}")
    for r in rows:
        late = f" (due {r['due']})" if r["due"] != r["date"] else ""
        print(f"{r['date']}  {r['payee'][:24]:<24} {r['label'][:28]:<28} {eur(r['amount'])} {eur(r['balance'])}"
              f"  {r['memo'][:40]}{late}")
    print(f"lowest end of day {eur(low[0]).strip()} on {low[1]}; debits first {eur(worst[0]).strip()} on {worst[1]}; "
          f"end {eur(bal).strip()}")


if __name__ == "__main__":
    main()
