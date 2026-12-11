#!/usr/bin/env bash
# Print the user's ynab setup, read from the CLI config, the sync service
# and the sync settings. Read-only. Bank account numbers are masked.
#
# Output: the plan and token the sync service uses, a ready "Y=" command
# prefix, the sync timer state, the sync settings in effect (synced YNAB
# accounts and per-account overrides) and the accounts of the plan.
set -euo pipefail

unit=ynab-sync.service
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# plan, token file and sync config, as scripts/ynabsetup.py finds them
setup="$(python3 -I "$here/ynabsetup.py")"
get() { python3 -c 'import json,sys; print(json.loads(sys.argv[1])[sys.argv[2]])' "$setup" "$1"; }
plan="$(get plan)"
token_file="$(get token_file)"
sync_config="$(get sync_config)"

Y=(ynab)
[[ -n "$token_file" ]] && Y+=(--token-file="$token_file")
[[ -n "$plan" ]] && Y+=(--plan="$plan")
config_arg=()
[[ -n "$sync_config" ]] && config_arg=(--config="$sync_config")

echo "## Setup"
echo "plan:        ${plan:-<none: CLI default>}"
echo "plan name:   $(get plan_name)"
echo "token file:  ${token_file:-<none: YNAB_TOKEN or keyring>}"
echo "sync config: ${sync_config:-<none: defaults>}"
[[ "$(get sync_config_missing)" == True ]] && echo "ERROR: the sync config $sync_config is missing: the sync service fails"
get assignment
if [[ -n "$plan" ]]; then
	name="$("${Y[@]}" plans get -o json 2>/dev/null | python3 -c 'import json,sys; d=json.load(sys.stdin); print((d.get("plan") or d.get("budget") or d).get("name",""))' 2>/dev/null || true)"
	[[ -n "$name" ]] && echo "plan name (live): $name"
fi

echo
echo "## Sync service"
if [[ "$(get service)" == True ]]; then
	echo "service: $(systemctl --user is-active "$unit" 2>/dev/null || true)"
	systemctl --user list-timers ynab-sync.timer --no-pager 2>/dev/null | head -2 || true
	journalctl --user -u "$unit" -n 400 -o cat --no-pager 2>/dev/null |
		grep -E '^(INFO|WARN|ERROR)|^Finished|^Starting|[Ff]ailed' | tail -8 |
		sed -E 's/\b[A-Z]{2}[0-9]{2}[0-9A-Z]{10,30}\b/<IBAN>/g' || true
else
	echo "no $unit installed"
fi

echo
echo "## Sync settings in effect (bank account numbers masked)"
{ "${Y[@]}" transactions sync --show-config "${config_arg[@]}" 2>&1 || true; } |
	sed -E '/^aqbanking:/,/^[a-z]/{s/^(    )"?[A-Za-z0-9]{6,}"?:/\1<bank account>:/}; s/^(  pin_file: ).+/\1<set>/'

echo
echo "## Accounts"
"${Y[@]}" accounts list
