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

Without --spend it is a projection of the schedule only: unscheduled
spending is missing. --spend CATEGORY[=ACCOUNT] adds what the plan holds
for spending in a category (its name, "GROUP: NAME" or its id), spent
evenly day by day, less what its scheduled transactions spend: what is Available in
it this month, then what is assigned to it in the months after (none where
nothing is assigned yet). It is spent from ACCOUNT, the forecast account
when none is given:

  - from the forecast account itself: an outflow each day;
  - from a credit card the forecast account pays: added to the scheduled
    payment of the statement it falls into, which is raised to what the
    card owes for that statement plus that spending, if that is more. The
    statement date is read from the payment's memo ("Abrechnung DD.MM.", as
    the sync writes it); spending after the last scheduled payment's
    statement is reported, not counted.

Usage:
  forecast.py --account ACCOUNT [--until YYYY-MM-DD | --days N]
              [--spend CATEGORY[=ACCOUNT]]... [--plan ID] [--json]

Where the account has a limit (ynab accounts limit: an overdraft or the limit
of a card), it tells what is left of it at the lowest balance, or from when it
is exceeded.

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


def account_limit(cmd, account_id):
    """How far below 0 the account may go, None where that is not set."""
    try:
        limits = ynab(cmd, "accounts", "limit")["limits"]
    except subprocess.CalledProcessError as e:
        print(f"warning: the limits cannot be read: {(e.stderr or '').strip()}", file=sys.stderr)
        return None
    for x in limits:
        if x["account_id"] == account_id:
            return x["limit"]
    return None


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


def find_account(accounts, key):
    found = [x for x in accounts if x["id"] == key]
    if not found:
        found = [x for x in accounts if x["name"].lower() == key.lower() and not x.get("closed")]
    if len(found) != 1:
        sys.exit(f"account {key!r}: {len(found)} matches; give its exact name or id")
    return found[0]


def month_start(d):
    return d.replace(day=1)


def next_month(d):
    return month_day(d.year, d.month + 1, 1)


def find_category(cats, key):
    """A category by id, "GROUP: NAME" or a name only one category has."""
    found = [c for c in cats if c["id"] == key]
    if not found:
        found = [c for c in cats if f"{c.get('category_group_name')}: {c['name']}" == key]
    if not found:
        found = [c for c in cats if c["name"] == key]
    if len(found) != 1:
        sys.exit(f"category {key!r}: {len(found)} matches; give its exact name, "
                 f"\"GROUP: NAME\" or its id")
    return found[0]


def card_delta(s, card):
    """What one occurrence of a schedule adds to the card's balance."""
    if s["account_id"] == card:
        return s["amount"]
    if s.get("transfer_account_id") == card:
        return -s["amount"]
    return -sum(x["amount"] for x in s.get("subtransactions", [])
                if not x.get("deleted") and x.get("transfer_account_id") == card)


def scheduled_in(sched, cat_id, lo, hi, today):
    """What the schedules spend in a category from lo to hi (inclusive),
    overdue occurrences counted as of today, as the forecast does."""
    total = 0
    for s in sched:
        if s.get("deleted"):
            continue
        amount = s["amount"] if s.get("category_id") == cat_id else 0
        amount += sum(x["amount"] for x in s.get("subtransactions", [])
                      if not x.get("deleted") and x.get("category_id") == cat_id)
        if amount:
            total -= amount * len([d for d in occurrences(s, hi) if max(d, today) >= lo])
    return total


def planned_spending(ctx, names, sched, today, end):
    """Per day from today to end: what each category holds for spending
    beyond its scheduled transactions, which the forecast has already."""
    by_day = {}
    m = month_start(today)
    while m <= end:
        month = ynab(ctx, "months", "get", m.strftime("%Y-%m"))
        cats = [c for c in month["categories"] if not c.get("deleted")]
        first = max(m, today)
        last = min(next_month(m) - dt.timedelta(days=1), end)
        days = (next_month(m) - first).days  # the month's days still to come
        for name in names:
            c = find_category(cats, name)
            total = c["balance"] if m == month_start(today) else c["budgeted"]
            total -= scheduled_in(sched, c["id"], first, next_month(m) - dt.timedelta(days=1), today)
            if total <= 0:
                continue
            d = first
            while d <= last:
                by_day.setdefault(d, {}).setdefault(name, 0)
                by_day[d][name] += total // days
                d += dt.timedelta(days=1)
        m = next_month(m)
    return by_day


def statement_date(memo, paid):
    """The statement date of a card payment from its memo, "" if none."""
    import re
    mt = re.search(r"Abrechnung (\d{1,2})\.(\d{1,2})\.", memo or "")
    if not mt:
        return None
    day, month = int(mt.group(1)), int(mt.group(2))
    for year in (paid.year, paid.year - 1):
        try:
            d = dt.date(year, month, day)
        except ValueError:
            return None
        if d <= paid:
            return d
    return None


def main():
    p = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    p.add_argument("--account", required=True, help="account name or id")
    p.add_argument("--until")
    p.add_argument("--days", type=int, default=45)
    p.add_argument("--spend", action="append", default=[], metavar="CATEGORY[=ACCOUNT]",
                   help="add the plan's spending of a category, paid from ACCOUNT (default: --account)")
    p.add_argument("--json", action="store_true")
    p.add_argument("--plan", help="plan id; default as described above")
    a = p.parse_args()
    ctx = command(setup(a.plan))
    today = dt.date.today()
    end = dt.date.fromisoformat(a.until) if a.until else today + dt.timedelta(days=a.days)

    accounts = [x for x in ynab(ctx, "accounts", "list")["accounts"] if not x.get("deleted")]
    acc = find_account(accounts, a.account)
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
    notes = []
    if a.spend:
        add_spending(ctx, a.spend, accounts, acc, sched, rows, today, end, notes)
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

    limit = account_limit(ctx, acc["id"])
    over = None
    if limit is not None:
        if acc["balance"] < -limit:
            over = today.isoformat()  # even where an inflow of today ends it
        else:
            days = {r["date"]: r["balance"] for r in rows}  # the last of a day
            over = next((d for d, b in days.items() if b < -limit), None)

    if a.json:
        json.dump({"account": acc["name"], "start_balance": acc["balance"], "until": end.isoformat(),
                   "notes": notes,
                   "rows": rows, "lowest_end_of_day": {"balance": low[0], "date": low[1]},
                   "lowest_debits_first": {"balance": worst[0], "date": worst[1]},
                   "limit": limit, "left_at_lowest": None if limit is None else low[0] + limit,
                   "over_limit_from": over}, sys.stdout, indent=2)
        print()
        return
    eur = lambda m: f"{m / 1000:>10.2f}"
    print(f"{acc['name']}: balance today {eur(acc['balance']).strip()}, until {end}")
    for r in rows:
        late = f" (due {r['due']})" if r["due"] != r["date"] else ""
        print(f"{r['date']}  {r['payee'][:24]:<24} {r['label'][:28]:<28} {eur(r['amount'])} {eur(r['balance'])}"
              f"  {r['memo'][:40]}{late}")
    for n in notes:
        print("note: " + n)
    print(f"lowest end of day {eur(low[0]).strip()} on {low[1]}; debits first {eur(worst[0]).strip()} on {worst[1]}; "
          f"end {eur(bal).strip()}")
    if limit is None:
        print("no limit set for this account (ynab accounts limit ACCOUNT AMOUNT)")
    elif over:
        print(f"OVER THE LIMIT of {eur(limit).strip()} from {over}: by {eur(-low[0] - limit).strip()} on {low[1]}")
    else:
        print(f"limit {eur(limit).strip()}: {eur(low[0] + limit).strip()} left at the lowest end of day; "
              f"{eur(worst[0] + limit).strip()} with debits first")


def add_spending(ctx, specs, accounts, acc, sched, rows, today, end, notes):
    """Adds the planned spending of --spend to rows, see the module doc."""
    by_source = {}
    for spec in specs:
        name, _, source = spec.partition("=")
        src = find_account(accounts, source) if source else acc
        if src["id"] != acc["id"] and src["type"] not in ("creditCard", "lineOfCredit"):
            sys.exit(f"{spec}: {src['name']} is neither {acc['name']} nor a credit card it pays")
        by_source.setdefault(src["id"], (src, []))[1].append(name)
    eur = lambda m: f"{m / 1000:.2f}"
    for src, names in by_source.values():
        spending = planned_spending(ctx, names, sched, today, end)
        if src["id"] == acc["id"]:
            for d, cats in sorted(spending.items()):
                rows.append({"date": d.isoformat(), "due": d.isoformat(), "payee": "planned spending",
                             "label": ", ".join(cats), "memo": "", "amount": -sum(cats.values()),
                             "frequency": "daily", "id": ""})
            continue
        # The card's payments from this account, by statement: transfers
        # scheduled on either side, or parts of a split of this account.
        def is_payment(s):
            if s["account_id"] == acc["id"]:
                return card_delta(s, src["id"]) != 0
            return s["account_id"] == src["id"] and s.get("transfer_account_id") == acc["id"]
        paid = {s["id"]: card_delta(s, src["id"]) for s in sched if not s.get("deleted") and is_payment(s)}
        pays = sorted((r for r in rows if r["id"] in paid), key=lambda r: r["due"])
        card_sched = [s for s in sched if not s.get("deleted") and not is_payment(s)
                      and card_delta(s, src["id"])]
        owed = -src["balance"]  # what the card owes today; below 0 a credit
        prev = None
        for r in pays:
            stmt = statement_date(r["memo"], dt.date.fromisoformat(r["due"]))
            pay = paid[r["id"]]  # what the row pays into the card
            if stmt is None:
                notes.append(f"payment to {src['name']} due {r['due']}: no statement date in its memo, "
                             "left as it is; counted as paying the card's debt")
                owed -= pay
                continue
            lo = prev or dt.date.min
            spend = sum(v for d, cats in spending.items() if lo < d <= stmt for v in cats.values())
            charges = sum(-card_delta(s, src["id"]) * len([d for d in occurrences(s, stmt) if max(d, today) > lo]) for s in card_sched)
            if stmt >= today:
                need = owed + charges + spend
                if need > pay:
                    notes.append(f"payment to {src['name']} due {r['due']} (statement {stmt}): "
                                 f"{eur(pay)} raised to {eur(need)}, {eur(spend)} of it planned spending")
                    r["amount"] -= need - pay
                    r["label"] += " +planned spending"
                    pay = need
                # The card's debt today is in the first open statement; what
                # the payment pays beyond it is a credit for the next.
                owed = need - pay
            else:
                owed -= pay  # a statement already closed: paid by this payment
            prev = stmt
        left = sum(v for d, cats in spending.items() if (prev is None or d > prev) for v in cats.values())
        if left:
            notes.append(f"{eur(left)} planned spending on {src['name']} after "
                         f"{prev or 'today'} has no scheduled payment yet, not counted")


if __name__ == "__main__":
    main()
