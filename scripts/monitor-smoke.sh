#!/bin/sh
# Check only our public monitor. No token or valid signature is used.
set -eu
base=https://ci-watch-uttampandit.onrender.com
check() {
  code=$(curl --max-time 120 -sS -X "$1" -o /dev/null -w '%{http_code}' "$base$2")
  printf '%s %s %s\n' "$1" "$2" "$code"
  [ "$code" = "$3" ]
}
check GET /health 200
check GET /tour 200
check GET '/tour?step=Receipt' 200
check GET /operator 200
check GET /operator/inbox 401
check GET /operator/drills 401
check POST /operator/drills 403
check GET /history 200
check GET /history/app.js 200
check GET /history/app.css 200
check POST /history 405
check GET / 200
check GET /playground 200
check GET /playground/timeout 200
check GET /playground/exhausted 200
check GET /playground/replay 200
check POST /playground/replay 405
curl -fsS --max-time 15 "$base/playground/replay" | grep -q 'notify-1042'
check POST /collect 401
check POST /webhook 404
check GET /v1/inbox 404
check GET /metrics 404
check GET /v1/events 404
check GET /control/scenarios 404
page=$(curl -fsS --max-time 15 "$base/")
echo "$page" | grep -q 'fresh sources'
if echo "$page" | grep -Eq 'postgres(ql)?://|QSTASH_|API_TOKEN|operation_id|request_key'; then
  echo 'Unexpected private field' >&2
  exit 1
fi
echo "$page" | grep -oE '[0-8] / 8' | head -1
