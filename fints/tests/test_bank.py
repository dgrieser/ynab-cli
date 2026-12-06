from types import SimpleNamespace

import pytest
from fints.client import NeedTANResponse

from ynab_fints import bank


class Pending(NeedTANResponse):
    def __init__(self):
        self.decoupled = True
        self.challenge = None


class FakeClient:
    def __init__(self, mech, approve_after):
        self.mech = mech
        self.approve_after = approve_after
        self.polls = 0

    def get_tan_mechanisms(self):
        return {"930": self.mech}

    def get_current_tan_mechanism(self):
        return "930"

    def send_tan(self, response, tan):
        self.polls += 1
        return "done" if self.polls >= self.approve_after else Pending()


def session(client):
    s = object.__new__(bank.Session)
    s.client = client
    return s


def test_wait_decoupled_honours_bank_parameters(monkeypatch):
    sleeps = []
    monkeypatch.setattr(bank.time, "sleep", sleeps.append)
    mech = SimpleNamespace(wait_before_first_poll=7, wait_before_next_poll=4,
                           decoupled_max_poll_number=5, automated_polling_allowed=True)
    c = FakeClient(mech, approve_after=3)
    assert session(c).complete(Pending()) == "done"
    assert sleeps == [7, 4, 4]


def test_wait_decoupled_stops_at_max_polls(monkeypatch):
    monkeypatch.setattr(bank.time, "sleep", lambda s: None)
    mech = SimpleNamespace(wait_before_first_poll=None, wait_before_next_poll=None,
                           decoupled_max_poll_number=2, automated_polling_allowed=True)
    c = FakeClient(mech, approve_after=10)
    with pytest.raises(SystemExit, match="not approved"):
        session(c).complete(Pending())
    assert c.polls == 2


def test_wait_decoupled_manual(monkeypatch):
    asked = []
    monkeypatch.setattr(bank, "ask", lambda prompt: asked.append(prompt) or "")
    monkeypatch.setattr(bank.time, "sleep", lambda s: pytest.fail("polled automatically"))
    mech = SimpleNamespace(automated_polling_allowed=False)
    assert session(FakeClient(mech, approve_after=2)).complete(Pending()) == "done"
    assert len(asked) == 2
