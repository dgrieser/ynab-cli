"""Turns bank and card bookings into the bookings 'ynab transactions sync' reads.

A booking is a dict with:
  date       YYYY-MM-DD
  amount     milliunits, negative for money spent
  payee      who was paid or paid, as short as the bank allows
  memo       the rest of what the bank says about it
  reference  the bank's reference, where it has one

The fields follow the CSV exports of Postbank online banking, as
'ynab transactions import-csv' reads them, so both give the same payees.
"""

from __future__ import annotations

import datetime
from decimal import Decimal

from .creditcard import CardBooking, CardStatement


def milliunits(amount: Decimal) -> int:
    milli = amount * 1000
    if milli != milli.to_integral_value():
        raise ValueError(f"amount {amount} has more than three decimals")
    return int(milli)


def clean(s) -> str:
    return " ".join(str(s or "").split())


def card_payee(text: str) -> str:
    """The merchant in the text of a card booking, such as
    "PAYPAL *PICNIC GMBH PI, 40476 Düsseldorf, 00, DEU": the part before the
    first comma, without a payment service in front or an order number behind
    the asterisk. The same as cardPayee of the Go package bankcsv."""
    name = clean(text.split(",", 1)[0])
    if len(name) > 4 and name[:4].upper() == "WWW.":
        name = name[4:]
    if "*" in name:
        before, after = (p.strip() for p in name.split("*", 1))
        if before.upper() == "PAYPAL" and after:
            name = after
        elif before:
            name = before
        else:
            name = after
    return name.rstrip(". ")


def from_card(b: CardBooking) -> dict:
    memo = b.text
    if b.original_amount is not None and b.original_currency and b.original_currency != b.currency:
        memo += f" ({_german(b.original_amount)} {b.original_currency})"
    payee = card_payee(b.text) or b.merchant
    out = _booking(b.date, b.amount, payee, memo, b.reference)
    if b.billed is not None:
        out["billed"] = b.billed
    return out


def statement_info(st: CardStatement) -> dict:
    """What the bank says about the statements of a card: its balance, and
    the days of the last and the next statement. Unknown fields are left out."""
    out = {}
    if st.balance is not None:
        out["balance"] = milliunits(st.balance)
    for key, day in (("balance_date", st.balance_date), ("last_statement", st.last_statement),
                     ("next_statement", st.next_statement)):
        if day is not None:
            out[key] = day.isoformat()
    return out


def from_statement(t) -> dict:
    """Reads a booking of a current account: a transaction of the mt940 package,
    or a fints.models.Transaction from camt XML; both keep their fields in .data."""
    d = t.data
    day = d.get("guessed_entry_date") or d.get("entry_date") or d.get("date")
    payee = clean(d.get("applicant_name")) or clean(d.get("posting_text"))
    memo = clean(d.get("purpose"))
    ref = clean(d.get("bank_reference") or d.get("end_to_end_reference") or "")
    if ref.upper() in ("NONREF", "NOTPROVIDED"):
        ref = ""
    return _booking(day, d["amount"].amount, payee, memo, ref)


def _booking(day: datetime.date, amount: Decimal, payee: str, memo: str, reference: str) -> dict:
    if isinstance(day, datetime.datetime):
        day = day.date()
    payee = clean(payee)
    memo = clean(memo)
    if not payee:
        payee = memo[:50].strip()
    out = {"date": day.isoformat(), "amount": milliunits(Decimal(amount)), "payee": payee, "memo": memo}
    if reference:
        out["reference"] = reference
    return out


def _german(amount: Decimal) -> str:
    s = format(amount.normalize(), "f")
    return s.replace(".", ",")
