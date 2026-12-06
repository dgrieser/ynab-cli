"""Credit card bookings over FinTS: the business transaction HKKKU.

python-fints knows only DKKKU, the older proprietary request. Postbank offers
its Mastercard with HKKKU ("Kreditkartenumsätze anfordern", DK G112), which
python-fints lacks. The layout here follows lib-fints (TypeScript), whose
HKKKU support was checked against Postbank statements:
https://github.com/robocode13/lib-fints/pull/40

The response segment HIKKU is not given a class: the parser keeps its data
elements as raw values, which parse_hikku reads by position.
"""

from __future__ import annotations

import datetime
import re
from dataclasses import dataclass
from decimal import Decimal, InvalidOperation

from fints.fields import DataElementField, DataElementGroupField
from fints.formals import KTI1, BankIdentifier
from fints.segments.base import FinTS3Segment


class HKKKU1(FinTS3Segment):
    """Kreditkartenumsätze anfordern, version 1"""

    account = DataElementGroupField(type=KTI1, required=False, _d="Kontoverbindung international")
    credit_card_number = DataElementField(type="id", _d="Kreditkartennummer")
    subaccount = DataElementField(type="id", required=False, _d="Unterkontomerkmal")
    date_start = DataElementField(type="dat", required=False, _d="Von Datum")
    date_end = DataElementField(type="dat", required=False, _d="Bis Datum")
    max_number_responses = DataElementField(type="num", max_length=4, required=False, _d="Maximale Anzahl Einträge")
    touchdown_point = DataElementField(type="an", max_length=35, required=False, _d="Aufsetzpunkt")


class ParseError(Exception):
    pass


@dataclass
class CardBooking:
    card_number: str
    receipt_date: datetime.date | None
    booking_date: datetime.date | None
    value_date: datetime.date | None
    amount: Decimal
    currency: str
    original_amount: Decimal | None
    original_currency: str | None
    exchange_rate: Decimal | None
    text: str
    country: str
    merchant: str
    # whether a statement holds the booking yet; None where the bank does not say
    billed: bool | None
    reference: str

    @property
    def date(self) -> datetime.date:
        """The day of the purchase, as the card statement and its CSV export show it."""
        d = self.receipt_date or self.booking_date or self.value_date
        if d is None:
            raise ParseError(f"booking {self.reference or self.text!r} has no date")
        return d


@dataclass
class CardStatement:
    card_number: str
    balance: Decimal | None
    balance_date: datetime.date | None
    bookings: list[CardBooking]
    #: The day of the last statement and of the next one, where the bank says.
    last_statement: datetime.date | None = None
    next_statement: datetime.date | None = None


def account_required(client) -> bool:
    """Whether the bank wants the account along with the card number (HIKKUS)."""
    params = client.bpd.find_segment_first("HIKKUS")
    if params is None:
        return False
    # HIKKUS: max number of tasks, min signatures, security class, then the
    # group storage period : max entries allowed : date range allowed : account required.
    values = _raw(params)
    group = values[-1] if values else None
    if isinstance(group, (list, tuple)) and len(group) >= 4:
        return group[3] == "J"
    return False


def request_factory(client, account_number: str, subaccount: str | None, bank_code: str,
                    start: datetime.date | None, end: datetime.date | None):
    """Returns the factory of HKKKU segments _fetch_with_touchdowns wants."""
    seg_class = find_hkkku(client)
    account = None
    if account_required(client):
        account = KTI1(
            account_number=account_number,
            subaccount_number=subaccount,
            bank_identifier=BankIdentifier(BankIdentifier.COUNTRY_ALPHA_TO_NUMERIC["DE"], bank_code),
        )

    def factory(touchdown):
        return seg_class(
            account=account,
            credit_card_number=account_number,
            subaccount=subaccount,
            date_start=start,
            date_end=end,
            touchdown_point=touchdown,
        )

    return factory


def find_hkkku(client):
    from fints.exceptions import FinTSUnsupportedOperation

    versions = [s.header.version for s in client.bpd.find_segments("HIKKUS")]
    if 1 not in versions:
        raise FinTSUnsupportedOperation(
            f"the bank offers no HKKKU version 1 (it offers {tuple(versions) or 'none'})")
    return HKKKU1


def parse_hikku(segments) -> CardStatement:
    """Reads the HIKKU segments of one request, continuations included."""
    card, balance, balance_date, bookings = "", None, None, []
    last_statement = next_statement = None
    for i, seg in enumerate(segments):
        values = _raw(seg)
        if not values:
            continue
        if i == 0:
            card = _text(values[0])
            if len(values) > 2 and isinstance(values[2], (list, tuple)) and len(values[2]) >= 3:
                b = values[2]
                balance = _signed(_amount(b[1]), _text(b[0]))
                balance_date = _date(b[3]) if len(b) > 3 else None
            if len(values) > 4:
                last_statement = _optional_date(values[3])
                next_statement = _optional_date(values[4])
        for entry in values[5:]:
            if entry is None or entry == "":
                continue
            bookings.append(parse_entry(entry))
    return CardStatement(card, balance, balance_date, bookings, last_statement, next_statement)


def parse_entry(entry) -> CardBooking:
    """Reads one "Umsatz Kreditkartenkonto", as a group of values or as text."""
    if isinstance(entry, bytes):
        entry = entry.decode("iso-8859-1")
    if isinstance(entry, str):
        fields = _split(entry)
    else:
        fields = [_text(v) for v in entry]
    if len(fields) < 12:
        raise ParseError(f"credit card booking with {len(fields)} fields, want at least 12: {fields!r}")
    fields += [""] * (25 - len(fields))
    amount = _signed(_amount(fields[9]), fields[11])
    if amount is None:
        raise ParseError(f"credit card booking without amount: {fields!r}")
    original = _signed(_amount(fields[5]), fields[7])
    lines = [" ".join(t.split()) for t in fields[12:20]]
    return CardBooking(
        card_number=fields[0],
        receipt_date=_date(fields[1]),
        booking_date=_date(fields[2]),
        value_date=_date(fields[4]),
        amount=amount,
        currency=fields[10] or "EUR",
        original_amount=original,
        original_currency=fields[6] or None,
        exchange_rate=_amount(fields[8]),
        text=" ".join(t for t in lines if t),
        country=fields[20].strip(),
        merchant=" ".join(fields[21].split()),
        billed={"J": True, "N": False}.get(fields[23].strip().upper()),
        reference=fields[24].strip(),
    )


def _raw(seg) -> list:
    # A segment without a class keeps everything after its header here.
    return list(getattr(seg, "_additional_data", None) or [])


def _text(v) -> str:
    if v is None:
        return ""
    if isinstance(v, bytes):
        return v.decode("iso-8859-1")
    return str(v)


def _split(s: str) -> list[str]:
    """Splits a data element group at ':' that '?' does not escape."""
    out, cur, it = [], [], iter(s)
    for c in it:
        if c == "?":
            cur.append(next(it, ""))
        elif c == ":":
            out.append("".join(cur))
            cur = []
        else:
            cur.append(c)
    out.append("".join(cur))
    return out


def _amount(s) -> Decimal | None:
    s = _text(s).strip()
    if not s:
        return None
    try:
        return Decimal(s.replace(".", "").replace(",", "."))
    except InvalidOperation:
        raise ParseError(f"amount {s!r}") from None


def _signed(amount: Decimal | None, marker) -> Decimal | None:
    if amount is None:
        return None
    return -amount if _text(marker).strip().upper() == "D" else amount


_DATE = re.compile(r"^\d{8}$")


def _optional_date(s) -> datetime.date | None:
    """A date the bookings do not depend on: None where it cannot be read."""
    try:
        return _date(s)
    except (ParseError, ValueError):
        return None


def _date(s) -> datetime.date | None:
    s = _text(s).strip()
    if not s:
        return None
    if not _DATE.match(s):
        raise ParseError(f"date {s!r}")
    return datetime.date(int(s[:4]), int(s[4:6]), int(s[6:]))
