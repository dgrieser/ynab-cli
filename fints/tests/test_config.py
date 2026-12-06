import pytest

from ynab_fints import config


def test_template_round_trip(tmp_path):
    path = tmp_path / "c" / "config.toml"
    assert config.write_template(path)
    assert not config.write_template(path)
    assert path.stat().st_mode & 0o777 == 0o600
    with pytest.raises(config.ConfigError, match="product_id is empty"):
        config.load(path)
    path.write_text(path.read_text().replace('product_id = ""', 'product_id = "ABC"')
                    .replace('user_id = ""', 'user_id = "me"')
                    .replace('# "DE00100100100000000000" = "Konto"', '"de00 1001 0010 0000 0000 00" = " Konto "'))
    cfg = config.load(path)
    assert cfg.product_id == "ABC"
    assert cfg.user_id == "me"
    assert cfg.bank_code == config.POSTBANK_BANK_CODE
    assert cfg.server == config.POSTBANK_SERVER
    assert cfg.customer_id is None and cfg.tan_mechanism is None
    assert cfg.accounts == {"DE00100100100000000000": "Konto"}


def test_load_errors(tmp_path):
    with pytest.raises(config.ConfigError, match="ynab-fints init"):
        config.load(tmp_path / "missing.toml")
    bad = tmp_path / "bad.toml"
    bad.write_text('product_id = "A"\nuser_id = "u"\n[accounts]\nX = 1\n')
    with pytest.raises(config.ConfigError, match="accounts"):
        config.load(bad)
    bad.write_text('product_id = 1\nuser_id = "u"\n')
    with pytest.raises(config.ConfigError, match="must be a string"):
        config.load(bad)
