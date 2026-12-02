#!/usr/bin/env bash
set -euo pipefail
umask 077

usage() {
  cat <<'EOF'
Usage: scripts/netfleet-cloud-enroll.sh --host <ssh-target> --site-id <id> [options]

Options:
  --host <ssh-target>       SSH destination alias or user@host running OpenWrt netfleetd
  --site-id <id>            Target NetFleet Cloud site ID (e.g. lab, home, office)
  --name <display-name>     Optional human-friendly site name
  --cloud-origin <url>      OPL Cloud discovery origin (default: https://cloud.medopl.com)
  --state-dir <path>        Optional remote NetFleet state dir override
  --gateway-token-stdin     Read OPL Gateway bearer token from stdin instead of $OPL_GATEWAY_TOKEN
  --dry-run                 Mint/verify short-lived grant locally without running SSH
  -h, --help                Show help
EOF
}

die() {
  printf 'netfleet-cloud-enroll: %s\n' "$1" >&2
  exit 1
}

host=''
site_id=''
site_name=''
cloud_origin=${OPL_CLOUD_ORIGIN:-https://cloud.medopl.com}
state_dir=''
gateway_token_stdin=0
dry_run=0

while (($#)); do
  case "$1" in
    --host) (($# >= 2)) || die '--host requires a value'; host=$2; shift 2;;
    --site-id) (($# >= 2)) || die '--site-id requires a value'; site_id=$2; shift 2;;
    --name) (($# >= 2)) || die '--name requires a value'; site_name=$2; shift 2;;
    --cloud-origin) (($# >= 2)) || die '--cloud-origin requires a URL'; cloud_origin=$2; shift 2;;
    --state-dir) (($# >= 2)) || die '--state-dir requires a path'; state_dir=$2; shift 2;;
    --gateway-token-stdin) gateway_token_stdin=1; shift;;
    --dry-run) dry_run=1; shift;;
    -h|--help) usage; exit 0;;
    *) die "unknown option: $1";;
  esac
done

[[ "$site_id" =~ ^[a-z][a-z0-9-]{1,47}$ ]] || die '--site-id must match ^[a-z][a-z0-9-]{1,47}$'
[[ "$dry_run" == 1 || -n "$host" ]] || die '--host is required unless --dry-run is set'
cloud_origin=${cloud_origin%/}
[[ "$cloud_origin" == https://* ]] || die '--cloud-origin must use HTTPS'

if [[ "$gateway_token_stdin" == 1 ]]; then
  gw_token=$(cat | tr -d '\r\n')
else
  gw_token=${OPL_GATEWAY_TOKEN:-}
fi
[[ -n "$gw_token" ]] || die 'set OPL_GATEWAY_TOKEN or pass --gateway-token-stdin'

command -v curl >/dev/null 2>&1 || die 'curl is required'
command -v python3 >/dev/null 2>&1 || die 'python3 is required'
[[ "$dry_run" == 1 ]] || command -v ssh >/dev/null 2>&1 || die 'ssh is required'

work=$(mktemp -d "${TMPDIR:-/tmp}/netfleet-cloud-enroll.XXXXXX")
cleanup() {
  rm -rf -- "$work"
}
trap cleanup EXIT INT TERM

grant_resp="$work/service-grant.json"
curl_cfg="$work/curl.cfg"
printf 'header = "Authorization: Bearer %s"\n' "$gw_token" >"$curl_cfg"
chmod 0600 "$curl_cfg"
unset gw_token

http_code=$(curl -sS --config "$curl_cfg" --proto '=https' --max-redirs 0 \
  --connect-timeout 10 --max-time 20 \
  -H 'Accept: application/json' -H 'Content-Type: application/json' \
  -d '{"service":"netfleet_cloud","scope":"device:enroll"}' \
  -o "$grant_resp" -w '%{http_code}' \
  "$cloud_origin/api/v2/client/service-grant")

[[ "$http_code" == 200 ]] || die "OPL Cloud service-grant failed (HTTP $http_code)"

enroll_payload=$(python3 - "$grant_resp" "$site_id" "$site_name" <<'PY'
import json, sys
from pathlib import Path

raw = json.loads(Path(sys.argv[1]).read_text())
site_id, site_name = sys.argv[2], sys.argv[3]
if not raw.get("enabled") or not isinstance(raw.get("origin"), str) or not isinstance(raw.get("grant_token"), str):
    raise SystemExit("service-grant response did not grant device:enroll access")
payload = {
    "origin": raw["origin"].rstrip("/"),
    "grant_token": raw["grant_token"],
    "site_id": site_id,
}
if site_name:
    payload["name"] = site_name
print(json.dumps(payload, separators=(",", ":")))
PY
)

if [[ "$dry_run" == 1 ]]; then
  python3 - "$grant_resp" "$site_id" <<'PY'
import json, sys
from pathlib import Path
raw = json.loads(Path(sys.argv[1]).read_text())
print(json.dumps({"ok": True, "dry_run": True, "origin": raw["origin"], "site_id": sys.argv[2], "expires_at": raw.get("expires_at")}))
PY
  exit 0
fi

remote_cmd="netfleetd cloud enroll --grant-stdin"
if [[ -n "$state_dir" ]]; then
  remote_cmd="$remote_cmd --state-dir $(printf '%q' "$state_dir")"
fi

printf '%s\n' "$enroll_payload" | ssh -o BatchMode=yes -o ConnectTimeout=15 "$host" "$remote_cmd"
