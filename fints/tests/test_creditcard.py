import datetime
from decimal import Decimal

import pytest
from fints.formals import KTI1
from fints.parser import FinTS3Parser
from fints.types import SegmentSequence

from ynab_fints import creditcard
from ynab_fints.creditcard import HKKKU1, ParseError, parse_entry, parse_hikku

HIKKU = (
    b"HIKKU:5:1:3+5415000011112222+1234+D:1237,34:EUR:20261210"
    b"+20261110+20261210"
    b"+5415000011112222:20261027:20261028::20261028:270,:DKK:D:7,4741:36,12:EUR:D"
    b":MOLS BOLSJER, 8400 Ebeltoft, DNK::::::::DNK:Mols Bolsjer:T1:J:REF1"
    b"+5415000011112222:20261121:20261124::20261124:::::14,82:EUR:C"
    b":PAYPAL *PICNIC GMBH PI, 40476 Duesseldorf?: 00, DEU::::::::DEU:PICNIC::N:REF2'"
)


def segments(data: bytes):
    return FinTS3Parser().parse_message(data).segments


def test_parse_hikku():
    st = parse_hikku(segments(HIKKU))
    assert st.card_number == "5415000011112222"
    assert st.balance == Decimal("-1237.34")
    assert st.balance_date == datetime.date(2026, 12, 10)
    assert st.last_statement == datetime.date(2026, 11, 10)
    assert st.next_statement == datetime.date(2026, 12, 10)
    assert len(st.bookings) == 2
    mols, picnic = st.bookings
    assert mols.date == datetime.date(2026, 10, 27)
    assert mols.amount == Decimal("-36.12")
    assert mols.original_amount == Decimal(-270)
    assert mols.original_currency == "DKK"
    assert mols.exchange_rate == Decimal("7.4741")
    assert mols.text == "MOLS BOLSJER, 8400 Ebeltoft, DNK"
    assert mols.merchant == "Mols Bolsjer"
    assert mols.billed and mols.reference == "REF1"
    assert picnic.amount == Decimal("14.82")
    assert picnic.original_amount is None
    assert picnic.text == "PAYPAL *PICNIC GMBH PI, 40476 Duesseldorf: 00, DEU"
    assert not picnic.billed


def test_parse_hikku_continuation():
    second = HIKKU.replace(b"HIKKU:5:1:3", b"HIKKU:6:1:3").replace(b"REF1", b"REF3")
    st = parse_hikku(segments(HIKKU) + segments(second))
    assert [b.reference for b in st.bookings] == ["REF1", "REF2", "REF3", "REF2"]


def test_parse_entry_as_text():
    b = parse_entry(b"5415:20261203:20261204::20261204:::::1.052,04:EUR:D:AMAZON?:X::::::::LUX:Amazon::N:R")
    assert b.amount == Decimal("-1052.04")
    assert b.text == "AMAZON:X"
    assert b.date == datetime.date(2026, 12, 3)


def test_parse_entry_errors():
    with pytest.raises(ParseError):
        parse_entry(["5415", "20261203"])
    with pytest.raises(ParseError):
        parse_entry("5415:2026-12-03::::::::1,00:EUR:D")
    with pytest.raises(ParseError):
        parse_entry("5415:20261203::::::::x:EUR:D")
    with pytest.raises(ParseError):
        parse_entry("5415:20261203::::::::::EUR:D")
    with pytest.raises(ParseError):
        _ = parse_entry("5415:::::::::1,00:EUR:D").date


def test_hkkku_serializes():
    seg = HKKKU1(
        account=KTI1(account_number="5415000011112222"),
        credit_card_number="5415000011112222",
        date_start=datetime.date(2026, 11, 1),
        date_end=datetime.date(2026, 12, 6),
    )
    seg.header.number = 3
    assert SegmentSequence([seg]).render_bytes() == (
        b"HKKKU:3:1+::5415000011112222+5415000011112222++20261101+20261206'")


class FakeBPD:
    def __init__(self, data: bytes):
        self.segs = segments(data)

    def find_segment_first(self, name):
        return next((s for s in self.segs if s.header.type == name), None)

    def find_segments(self, name):
        return [s for s in self.segs if s.header.type == name]


class FakeClient:
    def __init__(self, data: bytes):
        self.bpd = FakeBPD(data)


def test_account_required():
    assert creditcard.account_required(FakeClient(b"HIKKUS:10:1:4+1+1+0+180:J:J:J'"))
    assert not creditcard.account_required(FakeClient(b"HIKKUS:10:1:4+1+1+0+180:J:J:N'"))
    assert not creditcard.account_required(FakeClient(b"HISALS:10:5:4+1+1'"))


def test_request_factory():
    c = FakeClient(b"HIKKUS:10:1:4+1+1+0+180:J:J:J'")
    seg = creditcard.request_factory(c, "5415", None, "10010010", None, None)("TD1")
    assert seg.credit_card_number == "5415"
    assert seg.account.account_number == "5415"
    assert seg.account.bank_identifier.bank_code == "10010010"
    assert seg.touchdown_point == "TD1"
    with pytest.raises(Exception, match="no HKKKU version 1"):
        creditcard.request_factory(FakeClient(b"HIKKUS:10:2:4+1+1+0+180:J:J:J'"), "5415", None,
                                   "10010010", None, None)


def test_parse_hikku_bad_statement_dates():
    data = HIKKU.replace(b"+20261110+20261210", b"+20260230+00000000")
    st = parse_hikku(segments(data))
    assert st.last_statement is None and st.next_statement is None
    assert len(st.bookings) == 2
