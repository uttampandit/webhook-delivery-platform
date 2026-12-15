#!/bin/sh

set -eu

root_dir=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root_dir"

if [ ! -f .env ]; then
	printf '%s\n' 'Missing .env; run make init-env, then make verify.' >&2
	exit 2
fi

# Values are loaded into this process only. This script never prints .env or
# resolved Compose configuration.
set -a
. ./.env
set +a
# The release gate verifies the offline rules path without paid API calls.
export INCIDENT_AI_PROVIDER=rules
export OPENAI_API_KEY=

if [ -z "${TEST_DATABASE_ADMIN_URL:-}" ]; then
	printf '%s\n' 'TEST_DATABASE_ADMIN_URL is required for isolated PostgreSQL integration tests.' >&2
	exit 2
fi

scratch_dir=$(mktemp -d "${TMPDIR:-/tmp}/webhook-verify.XXXXXX")
project_name="webhook-verify-$(python3 -c 'import secrets; print(secrets.token_hex(6))')"

cleanup() {
	docker compose down --timeout 15 >/dev/null 2>&1 || true
	rm -rf "$scratch_dir"
}
trap cleanup EXIT HUP INT TERM

set -- $(python3 - <<'PY'
import socket

sockets = []
try:
    ports = []
    for _ in range(2):
        sock = socket.socket()
        sock.bind(("127.0.0.1", 0))
        sockets.append(sock)
        ports.append(sock.getsockname()[1])
    if ports[0] == ports[1]:
        raise SystemExit("failed to reserve distinct local port numbers")
    print(*ports)
finally:
    for sock in sockets:
        sock.close()
PY
)
if [ "$#" -ne 2 ]; then
	printf '%s\n' 'Could not select isolated API and PostgreSQL host ports.' >&2
	exit 1
fi
export API_HOST_PORT=$1
export PG_HOST_PORT=$2
export COMPOSE_PROJECT_NAME=$project_name
export COMPOSE_SMOKE_MARKER="$scratch_dir/compose-smoke-event.json"

# Keep the configured credentials and maintenance database, but direct the
# tests to this run's newly created Compose PostgreSQL instance.
export TEST_DATABASE_ADMIN_URL=$(python3 - "$PG_HOST_PORT" <<'PY'
import os
import sys
from urllib.parse import urlsplit, urlunsplit

try:
    parsed = urlsplit(os.environ["TEST_DATABASE_ADMIN_URL"])
    if parsed.scheme not in ("postgres", "postgresql") or parsed.path != "/postgres":
        raise ValueError
    userinfo = parsed.netloc.rsplit("@", 1)[0] + "@" if "@" in parsed.netloc else ""
    print(urlunsplit((parsed.scheme, userinfo + "127.0.0.1:" + sys.argv[1], parsed.path, parsed.query, parsed.fragment)))
except (KeyError, ValueError):
    print("TEST_DATABASE_ADMIN_URL must point to the PostgreSQL postgres maintenance database.", file=sys.stderr)
    raise SystemExit(2)
PY
)

printf '%s\n' 'Running clean-room release verification in an isolated Compose project.'
make doctor

formatting=$(find . \
	-type d \( -name .git -o -name node_modules -o -name bin \) -prune -o \
	-type f -name '*.go' -exec gofmt -l {} +)
if [ -n "$formatting" ]; then
	printf '%s\n' 'Go formatting check failed:' "$formatting" >&2
	exit 1
fi
printf '%s\n' 'Go formatting check passed.'

make vet
make test
make test-race
make build

cd web
npm ci --no-audit --no-fund
cd "$root_dir"
make web-check

# Keep PostgreSQL's temporary Unix-socket server around long enough to catch a
# readiness check that starts the TCP-only initializer before final startup.
printf '%s\n' 'SELECT pg_sleep(8);' > "$scratch_dir/slow-init.sql"
cat > "$scratch_dir/slow-init.yaml" <<'YAML'
services:
  postgres:
    volumes:
      - type: bind
        source: ${VERIFY_SLOW_INIT_SQL:?}
        target: /docker-entrypoint-initdb.d/01-verify-slow-init.sql
        read_only: true
YAML
COMPOSE_FILE="$root_dir/compose.yaml:$scratch_dir/slow-init.yaml" \
  VERIFY_SLOW_INIT_SQL="$scratch_dir/slow-init.sql" make up
export GOFLAGS=-count=1
make test-integration
make test-crash
unset GOFLAGS

make demo
docker compose exec -T api /app/democtl outage-drill > "$scratch_dir/outage-drill.json"
printf '%s\n' 'Destination outage drill passed.'
python3 - "$API_HOST_PORT" <<'PYTHON'
import json
import os
import sys
from urllib.request import Request, urlopen

base_url = f"http://127.0.0.1:{sys.argv[1]}"
headers = {"Authorization": "Bearer " + os.environ["API_TOKEN"]}

def fetch(path, method="GET"):
    request = Request(base_url + path, headers=headers, method=method)
    with urlopen(request, timeout=10) as response:
        return json.load(response)

result = fetch("/v1/destinations/activity/explanation", "POST")
links = [link for finding in result["findings"] for link in finding["evidence"]]
unique_attempts = {link["attempt_id"] for link in links}
if (result["source"] != "rules" or not 0 < len(unique_attempts) == result["sample_size"] <= 20 or
        not any(row["destination"] == "fulfillment" and row["cause"] == "http_503" for row in links) or
        not any(row["destination"] == "notification" and row["cause"] == "acknowledged" for row in links)):
    sys.exit("Incident smoke failed to retain outage and acknowledgment evidence.")

events = {}
for link in links:
    event_id = link["event_id"]
    if event_id not in events:
        events[event_id] = fetch("/v1/events/" + event_id)
    if not any(delivery["destination_code"] == link["destination"] and
               any(attempt["id"] == link["attempt_id"] and attempt["attempt_no"] == link["attempt_no"]
                   for attempt in delivery["attempts"])
               for delivery in events[event_id]["deliveries"]):
        sys.exit("Incident citation did not resolve to an observed attempt.")
print(f"Incident rules summary passed against the real outage. Verified {len(unique_attempts)} unique attempt links.")
PYTHON
make compose-smoke
make down
make up
make compose-smoke

python3 ./scripts/release-secret-scan.py
git diff --check
git diff --cached --check

printf 'Release verification passed. Compose project: %s; API port: %s; PostgreSQL port: %s.\n' \
	"$COMPOSE_PROJECT_NAME" "$API_HOST_PORT" "$PG_HOST_PORT"
printf '%s\n' 'The verification stack is stopped by cleanup; its PostgreSQL volume is retained.'
