"""The configuration file and the state ynab-fints keeps between runs."""

from __future__ import annotations

import os
import tomllib
from dataclasses import dataclass, field
from pathlib import Path

POSTBANK_BANK_CODE = "10010010"
POSTBANK_SERVER = "https://hbci.postbank.de/banking/hbci.do"

TEMPLATE = f"""\
# ynab-fints configuration. See fints/README.md in the ynab-cli repository.

# Product registration id of the FinTS client, from
# https://www.fints.org/de/hersteller/produktregistrierung (free; required by
# the bank): form by email to registrierung@hbci-zka.de.
product_id = ""

# Postbank: bank code and FinTS server.
bank_code = "{POSTBANK_BANK_CODE}"
server = "{POSTBANK_SERVER}"

# Your Postbank ID, the name you log in to online banking with.
user_id = ""
# Only when the bank gave you a customer id that differs from the user id.
# customer_id = ""

# Security function of the TAN procedure, e.g. "930"; asked for when empty.
# 'ynab-fints accounts' shows the procedures of the bank.
# tan_mechanism = ""

# Bank accounts and cards, by the id 'ynab-fints accounts' shows (IBAN or card
# number), and the YNAB account to import their bookings into. Accounts left
# out are not fetched.
[accounts]
# "DE00100100100000000000" = "Konto"
# "5415000000000000" = "Mastercard"
"""


class ConfigError(Exception):
    pass


@dataclass
class Config:
    path: Path
    product_id: str
    user_id: str
    bank_code: str = POSTBANK_BANK_CODE
    server: str = POSTBANK_SERVER
    customer_id: str | None = None
    tan_mechanism: str | None = None
    accounts: dict[str, str] = field(default_factory=dict)


def config_path() -> Path:
    if env := os.environ.get("YNAB_FINTS_CONFIG"):
        return Path(env)
    base = os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config"
    return Path(base) / "ynab-fints" / "config.toml"


def state_path() -> Path:
    base = os.environ.get("XDG_STATE_HOME") or Path.home() / ".local" / "state"
    return Path(base) / "ynab-fints" / "client.bin"


def write_template(path: Path) -> bool:
    """Writes the template to path unless a file is there; reports whether it did."""
    if path.exists():
        return False
    path.parent.mkdir(parents=True, exist_ok=True)
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        f.write(TEMPLATE)
    return True


def load(path: Path | None = None) -> Config:
    path = path or config_path()
    try:
        with open(path, "rb") as f:
            data = tomllib.load(f)
    except FileNotFoundError:
        raise ConfigError(f"{path} not found: run 'ynab-fints init' and fill it in") from None
    except tomllib.TOMLDecodeError as e:
        raise ConfigError(f"{path}: {e}") from None

    def text(key: str, required: bool = False) -> str | None:
        v = data.get(key)
        if v is not None and not isinstance(v, str):
            raise ConfigError(f"{path}: {key} must be a string")
        v = (v or "").strip() or None
        if required and not v:
            raise ConfigError(f"{path}: {key} is empty")
        return v

    accounts = data.get("accounts", {})
    if not isinstance(accounts, dict) or not all(
        isinstance(k, str) and isinstance(v, str) and v.strip() for k, v in accounts.items()
    ):
        raise ConfigError(f'{path}: [accounts] must map ids to YNAB account names, as "ID" = "Account"')
    return Config(
        path=path,
        product_id=text("product_id", True),
        user_id=text("user_id", True),
        bank_code=text("bank_code") or POSTBANK_BANK_CODE,
        server=text("server") or POSTBANK_SERVER,
        customer_id=text("customer_id"),
        tan_mechanism=text("tan_mechanism"),
        accounts={normalize_id(k): v.strip() for k, v in accounts.items()},
    )


def normalize_id(account_id: str) -> str:
    """IBANs and card numbers are compared without spaces, in upper case."""
    return "".join(account_id.split()).upper()
