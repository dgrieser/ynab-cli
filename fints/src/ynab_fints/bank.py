"""The FinTS session: log in, approve with a TAN, list accounts, fetch bookings.

All questions and messages go to stderr, so stdout carries only the result.
"""

from __future__ import annotations

import datetime
import getpass
import logging
import os
import sys
import time
from dataclasses import dataclass, field
from pathlib import Path

import keyring
from fints.camt_parser import camt053_to_dict
from fints.client import FinTS3PinTanClient, NeedTANResponse
from fints.exceptions import FinTSUnsupportedOperation
from fints.models import Transaction

from . import bookings as bk
from . import creditcard
from .config import Config, normalize_id, state_path

KEYRING_SERVICE = "ynab-fints"
#: How long to wait for the approval of a decoupled TAN, as in the BestSign app.
DECOUPLED_TIMEOUT = 300
DECOUPLED_POLL = 3

log = logging.getLogger(__name__)


def say(*args):
    print(*args, file=sys.stderr, flush=True)


def ask(prompt: str) -> str:
    if not sys.stdin.isatty():
        raise SystemExit(f"ynab-fints: needs an answer, but stdin is not a terminal: {prompt.strip()}")
    print(prompt, end="", file=sys.stderr, flush=True)
    line = sys.stdin.readline()
    if not line:
        raise SystemExit("ynab-fints: no answer")
    return line.strip()


def choose(what: str, options: list[tuple[str, str]]) -> str:
    """Asks for one of options, given as (value, label)."""
    say(f"Choose the {what}:")
    for i, (_, label) in enumerate(options, 1):
        say(f"  {i}) {label}")
    while True:
        answer = ask("Number: ")
        if answer.isdigit() and 1 <= int(answer) <= len(options):
            return options[int(answer) - 1][0]


# PIN


def stored_pin(cfg: Config) -> str | None:
    try:
        return keyring.get_password(KEYRING_SERVICE, cfg.user_id)
    except keyring.errors.KeyringError as e:
        log.warning("keyring: %s", e)
        return None


def store_pin(cfg: Config, pin: str):
    keyring.set_password(KEYRING_SERVICE, cfg.user_id, pin)


def delete_pin(cfg: Config) -> bool:
    try:
        keyring.delete_password(KEYRING_SERVICE, cfg.user_id)
        return True
    except keyring.errors.PasswordDeleteError:
        return False


def pin_for(cfg: Config) -> str:
    pin = stored_pin(cfg)
    if pin:
        return pin
    if not sys.stdin.isatty():
        raise SystemExit("ynab-fints: no PIN in the keyring and stdin is not a terminal: run 'ynab-fints pin set'")
    return getpass.getpass(f"PIN of {cfg.user_id}: ", stream=sys.stderr)


# session


@dataclass
class Account:
    """An account of the user parameter data (UPD)."""

    id: str
    kind: str  # "giro" or "card"
    name: str
    iban: str | None
    account_number: str | None
    subaccount: str | None
    operations: list[str] = field(default_factory=list)
    sepa: object = None  # fints.models.SEPAAccount of a giro account


class Session:
    def __init__(self, cfg: Config, state: Path | None = None):
        self.cfg = cfg
        self.state = state or state_path()
        blob = None
        try:
            blob = self.state.read_bytes()
        except FileNotFoundError:
            pass
        self.client = FinTS3PinTanClient(
            cfg.bank_code,
            cfg.user_id,
            pin_for(cfg),
            cfg.server,
            customer_id=cfg.customer_id,
            product_id=cfg.product_id,
            from_data=blob,
        )

    def __enter__(self):
        self._setup_tan()
        self.client.__enter__()
        if self.client.init_tan_response:
            self.complete(self.client.init_tan_response)
        return self

    def __exit__(self, *exc):
        try:
            self.client.__exit__(*exc)
        finally:
            if exc[0] is None:
                self._save()

    def _save(self):
        blob = self.client.deconstruct(including_private=True)
        self.state.parent.mkdir(parents=True, exist_ok=True)
        tmp = self.state.with_suffix(".tmp")
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "wb") as f:
            f.write(blob)
        os.replace(tmp, self.state)

    def _setup_tan(self):
        c = self.client
        want = self.cfg.tan_mechanism
        current = c.get_current_tan_mechanism()
        # The saved state keeps the procedure chosen before; a configured one
        # that differs replaces it.
        if not current or (want and want != current):
            c.fetch_tan_mechanisms()
            mechanisms = c.get_tan_mechanisms()
            if want and want != current:
                c.selected_tan_medium = None
            if want:
                if want not in mechanisms:
                    raise SystemExit(f"ynab-fints: tan_mechanism {want} is not offered; the bank offers: "
                                     + ", ".join(f"{k} ({m.name})" for k, m in mechanisms.items()))
                c.set_tan_mechanism(want)
            elif len(mechanisms) > 1:
                c.set_tan_mechanism(choose("TAN procedure",
                                           [(k, f"{m.name} ({k})") for k, m in mechanisms.items()]))
        if c.selected_tan_medium is None and c.is_tan_media_required():
            _, media = c.get_tan_media()
            if not media:
                c.selected_tan_medium = ""
            elif len(media) == 1:
                c.set_tan_medium(media[0])
            else:
                names = [(str(i), m.tan_medium_name or str(i)) for i, m in enumerate(media)]
                c.set_tan_medium(media[int(choose("TAN medium", names))])

    def complete(self, response):
        """Answers TAN requests until the bank returns the result."""
        while isinstance(response, NeedTANResponse):
            if response.challenge:
                say(response.challenge)
            if response.decoupled:
                response = self._wait_decoupled(response)
            else:
                if response.challenge_matrix or response.challenge_hhduc:
                    say("This TAN procedure needs a code to scan or a TAN generator; "
                        "choose a procedure with an app, such as BestSign.")
                response = self.client.send_tan(response, ask("TAN: "))
        return response

    def _wait_decoupled(self, response):
        """Asks the bank until the request is approved, as often and as fast as
        the parameters of the TAN procedure allow; where they allow no automatic
        polling, asks only when you press Enter."""
        c = self.client
        mech = c.get_tan_mechanisms().get(c.get_current_tan_mechanism())
        first = getattr(mech, "wait_before_first_poll", None) or DECOUPLED_POLL
        then = getattr(mech, "wait_before_next_poll", None) or DECOUPLED_POLL
        max_polls = getattr(mech, "decoupled_max_poll_number", None) or None
        automatic = getattr(mech, "automated_polling_allowed", None) is not False
        if automatic:
            say("Approve the request in your banking app (BestSign); waiting up to "
                f"{DECOUPLED_TIMEOUT // 60} minutes ...")
        deadline = time.monotonic() + DECOUPLED_TIMEOUT
        polls = 0
        while True:
            if automatic:
                time.sleep(first if polls == 0 else then)
            else:
                ask("Approve the request in your banking app (BestSign), then press Enter: ")
            response = c.send_tan(response, "")
            polls += 1
            if not isinstance(response, NeedTANResponse) or not response.decoupled:
                return response
            if (max_polls and polls >= max_polls) or time.monotonic() > deadline:
                raise SystemExit("ynab-fints: the request was not approved in time")

    def accounts(self) -> list[Account]:
        sepa = self.complete(self.client.get_sepa_accounts()) or []
        by_iban = {normalize_id(a.iban): a for a in sepa if a.iban}
        out = []
        for upd in self.client.upd.find_segments("HIUPD"):
            ops = sorted({t.transaction for t in (upd.allowed_transactions or []) if t and t.transaction})
            info = upd.account_information
            number = info.account_number if info else None
            sub = info.subaccount_number if info else None
            iban = normalize_id(upd.iban) if upd.iban else None
            name = upd.account_product_name or ""
            if "HKKKU" in ops and number:
                out.append(Account(normalize_id(number), "card", name, iban, number, sub, ops))
            elif iban and ("HKKAZ" in ops or "HKCAZ" in ops):
                out.append(Account(iban, "giro", name, iban, number, sub, ops, by_iban.get(iban)))
            else:
                out.append(Account(iban or normalize_id(number or "?"), "other", name, iban, number, sub, ops))
        return out

    def fetch(self, account: Account, start: datetime.date, end: datetime.date,
              raw_dir: Path | None = None) -> tuple[list[dict], dict | None]:
        """Returns the bookings, and for a card what the bank says about its
        statements."""
        if account.kind == "giro":
            return self._fetch_giro(account, start, end), None
        if account.kind == "card":
            return self._fetch_card(account, start, end, raw_dir)
        raise FinTSUnsupportedOperation(f"{account.id}: the bank offers no bookings of this account")

    def _fetch_giro(self, account: Account, start, end) -> list[dict]:
        if account.sepa is None:
            raise FinTSUnsupportedOperation(f"{account.id}: not among the SEPA accounts of the bank")
        txs = self.complete(self.client.get_transactions(account.sepa, start, end)) or []
        if isinstance(txs, tuple):
            # camt (HKCAZ) after a TAN: python-fints returns the XML documents
            # of booked and pending bookings instead of the transactions.
            booked, _pending = txs
            txs = [Transaction(t) for s in booked for t in camt053_to_dict(s)]
        return [bk.from_statement(t) for t in txs]

    def _fetch_card(self, account: Account, start, end, raw_dir: Path | None) -> tuple[list[dict], dict]:
        c = self.client
        factory = creditcard.request_factory(c, account.account_number, account.subaccount,
                                             self.cfg.bank_code, start, end)
        with c._get_dialog() as dialog:
            # pylint: disable=protected-access
            segments = self.complete(c._fetch_with_touchdowns(dialog, factory, lambda r: r, "HIKKU"))
        if raw_dir:
            raw_dir.mkdir(parents=True, exist_ok=True)
            (raw_dir / f"{account.id}.hikku.txt").write_text(
                "\n".join(repr(s) for s in segments or []), encoding="utf-8")
        statement = creditcard.parse_hikku(segments or [])
        return [bk.from_card(b) for b in statement.bookings], bk.statement_info(statement)
