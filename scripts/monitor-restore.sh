#!/bin/sh
# Offline recovery drill. No host port, cloud connection or host volume.
set -eu
cd "$(dirname "$0")/.."
db=$(docker run --rm -d --network none --tmpfs /var/lib/postgresql/data:rw \
  -e POSTGRES_HOST_AUTH_METHOD=trust postgres:17.11-bookworm)
trap 'docker stop -t 2 "$db" >/dev/null' EXIT
i=0
until docker exec "$db" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1; do
  i=$((i+1))
  [ "$i" -lt 45 ] || exit 1
  sleep 1
done
docker exec "$db" createdb -U postgres original
docker exec "$db" createdb -U postgres restored
sql() {
  docker exec -i "$db" psql -XqAt -U postgres -v ON_ERROR_STOP=1 -d "$1"
}
for file in migrations/*.sql; do sql original < "$file"; done
sql original <<'SQL'
INSERT INTO tenants(id,name) VALUES ('00000000-0000-4000-8000-000000000001','fixture');
INSERT INTO monitor_sources(tenant_id,provider,last_complete_at,checkpoint_ids)
SELECT id,'github',now(),ARRAY['synthetic'] FROM tenants;
INSERT INTO monitor_rounds(tenant_id,slot,completed_at,partial)
SELECT id,now(),now(),false FROM tenants;
SQL
docker exec "$db" pg_dump -U postgres -Fc -f /tmp/monitor.dump original
docker exec "$db" pg_restore -U postgres --exit-on-error --single-transaction -d restored /tmp/monitor.dump
check="SELECT checkpoint_ids[1],last_complete_at,slot,completed_at,partial FROM monitor_sources JOIN monitor_rounds USING(tenant_id)"
before=$(echo "$check" | sql original)
after=$(echo "$check" | sql restored)
[ -n "$before" ] && [ "$before" = "$after" ]
echo "Synthetic PostgreSQL 17 checkpoint and round restored."
