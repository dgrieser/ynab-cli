import datetime
from decimal import Decimal
from types import SimpleNamespace

import pytest

from ynab_fints import bookings as bk
from ynab_fints.creditcard import parse_entry


@pytest.mark.parametrize("text,want", [
    ("PAYPAL *PICNIC GMBH PI, 40476 211, 00, DEU", "PICNIC GMBH PI"),
    ("PAYPAL * BIBLETOURS, CA12BT 07539291671, GBR", "BIBLETOURS"),
    ("AMZN Mktp DE*BF8JD3UV5, L2338 LUXEMBOURG", "AMZN Mktp DE"),
    ("WWW.AMAZON.* BB1FE0S84, 1855 LUXEMBOURG", "AMAZON"),
    ("Lidl sagt Danke, 32312 Luebbecke, DEU", "Lidl sagt Danke"),
    ("*ONLY, X", "ONLY"),
])
def test_card_payee(text, want):
    assert bk.card_payee(text) == want


def test_from_card_foreign():
    b = parse_entry("5415:20261027:20261028::20261028:270,:DKK:D:7,4741:36,12:EUR:D"
                    ":MOLS BOLSJER, 8400 Ebeltoft, DNK, DNK::::::::DNK:Mols::J:REF1")
    assert bk.from_card(b) == {
        "date": "2026-10-27",
        "amount": -36120,
        "payee": "MOLS BOLSJER",
        "memo": "MOLS BOLSJER, 8400 Ebeltoft, DNK, DNK (-270 DKK)",
        "reference": "REF1",
        "billed": True,
    }


def test_from_card_merchant_fallback():
    b = parse_entry("5415:20261027::::::::1,5:EUR:C::::::::::Shop::N:")
    assert bk.from_card(b) == {"date": "2026-10-27", "amount": 1500, "payee": "Shop", "memo": "", "billed": False}


def test_from_statement():
    t = SimpleNamespace(data={
        "date": datetime.date(2026, 12, 2),
        "entry_date": datetime.date(2026, 12, 1),
        "amount": SimpleNamespace(amount=Decimal("3500.00"), currency="EUR"),
        "applicant_name": "Employer  GmbH",
        "purpose": "Abschlag  fuer 11/2026",
        "bank_reference": "NONREF",
    })
    assert bk.from_statement(t) == {
        "date": "2026-12-01", "amount": 3500000, "payee": "Employer GmbH", "memo": "Abschlag fuer 11/2026"}


def test_from_statement_without_name():
    t = SimpleNamespace(data={
        "date": datetime.date(2026, 12, 2),
        "amount": SimpleNamespace(amount=Decimal("-4.5"), currency="EUR"),
        "applicant_name": None,
        "posting_text": "Entgelt",
        "purpose": None,
        "end_to_end_reference": "E2E1",
    })
    assert bk.from_statement(t) == {
        "date": "2026-12-02", "amount": -4500, "payee": "Entgelt", "memo": "", "reference": "E2E1"}


def test_milliunits_rejects_fractions():
    with pytest.raises(ValueError):
        bk.milliunits(Decimal("1.2345"))


def test_statement_info():
    from ynab_fints.creditcard import CardStatement
    st = CardStatement("5415", Decimal("-1237.34"), datetime.date(2026, 12, 10), [],
                       datetime.date(2026, 11, 10), datetime.date(2026, 12, 10))
    assert bk.statement_info(st) == {"balance": -1237340, "balance_date": "2026-12-10",
                                     "last_statement": "2026-11-10", "next_statement": "2026-12-10"}
    assert bk.statement_info(CardStatement("5415", None, None, [])) == {}


def test_from_card_billed_unknown():
    b = parse_entry("5415:20261027::::::::1,5:EUR:C::::::::::Shop:::")
    assert "billed" not in bk.from_card(b)
