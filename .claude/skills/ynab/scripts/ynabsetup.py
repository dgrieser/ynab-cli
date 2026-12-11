#!/usr/bin/env python3
"""Find the plan, token file and sync config the user's ynab setup uses.

Order, for each value:
  plan:        explicit argument, the sync service's --plan, YNAB_PLAN,
               'plan' in ~/.config/ynab-cli/config.yaml, else the id of
               the plan the CLI picks itself (pinned, so it cannot change)
  token file:  the sync service's --token-file, else (without YNAB_TOKEN)
               ~/.config/ynab-cli/token if it exists
  sync config: the sync service's --config, YNAB_SYNC_CONFIG,
               ~/.config/ynab-cli/sync.yaml; "" where that default is
               missing (sync_config_missing where an explicit one is)

Run as a script it prints the values as JSON.
"""

import json
import os
import re
import shlex
import subprocess
import sys

CFG_DIR = os.path.join(os.environ.get("XDG_CONFIG_HOME") or os.path.expanduser("~/.config"), "ynab-cli")
UNIT = "ynab-sync.service"


def service_args():
    """The --key=value arguments of the sync service's ExecStart, as written
    in the unit (quoted as 'ynab setup' quotes them)."""
    try:
        unit = subprocess.run(["systemctl", "--user", "cat", UNIT], capture_output=True, text=True).stdout
    except OSError:
        return {}
    # Drop-ins follow the unit: an empty ExecStart= resets the list, others
    # add to it. The effective command is the last one that runs ynab.
    starts = []
    for line in unit.splitlines():
        if line.startswith("ExecStart="):
            value = line[len("ExecStart="):].strip()
            starts = starts + [value] if value else []
    words = []
    for value in starts:
        try:
            w = shlex.split(value.lstrip("-@:+!"))
        except ValueError:
            continue
        if w and os.path.basename(w[0]) == "ynab":
            words = w
    out = {}
    for w in words:
        m = re.match(r"--(plan|token-file|config)=(.*)", w)
        if m:
            out[m.group(1)] = m.group(2).replace("$$", "$").replace("%%", "%")
    return out


def read_config(path):
    """The keys plan and plan_name of the CLI config; {} without it."""
    if not os.path.exists(path):
        return {}
    text = open(path).read()
    try:
        import yaml
        data = yaml.safe_load(text) or {}
        return data if isinstance(data, dict) else {}
    except ImportError:
        pass
    out = {}
    for key in ("plan", "plan_name"):
        m = re.search(r"^%s:[ \t]*(.*)$" % key, text, re.M)
        if m:
            v = m.group(1)
            if v and v[0] in "'\"":
                v = v[1:v.index(v[0], 1)] if v[0] in v[1:] else v[1:]
            else:
                v = re.sub(r"\s+#.*$", "", v).strip()
            out[key] = v
    return out


def resolve_plan(token):
    """The id of the plan the CLI picks by itself (default, else last used)."""
    cmd = ["ynab"] + (["--token-file=" + token] if token else []) + ["plans", "get", "-o", "json"]
    try:
        out = subprocess.run(cmd, capture_output=True, text=True, check=True).stdout
        data = json.loads(out)
    except (OSError, subprocess.CalledProcessError, ValueError):
        return "", ""
    p = data.get("plan") or data.get("budget") or data
    return p.get("id", ""), p.get("name", "")


def setup(plan_arg=None):
    svc = service_args()
    cfg = read_config(os.path.join(CFG_DIR, "config.yaml"))
    plan = plan_arg or svc.get("plan") or os.environ.get("YNAB_PLAN") or str(cfg.get("plan") or "")
    plan_name = str(cfg.get("plan_name") or "")
    token = svc.get("token-file")
    if not token and not os.environ.get("YNAB_TOKEN") and os.path.exists(os.path.join(CFG_DIR, "token")):
        token = os.path.join(CFG_DIR, "token")
    if not plan:
        # pin the plan the CLI would pick, so that it cannot change between calls
        plan, plan_name = resolve_plan(token)
    explicit = svc.get("config") or os.environ.get("YNAB_SYNC_CONFIG")
    config = explicit or os.path.join(CFG_DIR, "sync.yaml")
    missing = not os.path.exists(config)
    if missing and not explicit:
        config = ""  # no sync set up: the defaults apply
    return {"plan": plan, "plan_name": plan_name, "token_file": token or "", "sync_config": config,
            "sync_config_missing": bool(missing and explicit), "service": bool(svc)}


def command(s):
    """The ynab command prefix pinned to the setup's plan and token."""
    cmd = ["ynab"]
    if s["token_file"]:
        cmd.append("--token-file=" + s["token_file"])
    if s["plan"]:
        cmd.append("--plan=" + s["plan"])
    return cmd


if __name__ == "__main__":
    s = setup(sys.argv[1] if len(sys.argv) > 1 else None)
    s["command"] = shlex.join(command(s))
    # a shell assignment, safe to paste: Y=...
    s["assignment"] = "Y=" + shlex.quote(s["command"])
    json.dump(s, sys.stdout)
    print()
