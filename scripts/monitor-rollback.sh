#!/bin/bash
# Use ephemeral data, isolated Postgres TLS, and only loopback-published HTTP.
set -eu
current=${1:?current image}
previous=${2:?previous image}
tag=drill-$(openssl rand -hex 6)
folder=$(mktemp -d)
db=$tag-db
web=$tag-web
cleanup(){
 docker rm -f "$web" "$db" >/dev/null 2>&1 || true
 docker network rm "$tag" >/dev/null || true
 rm -f "$folder/server.key" "$folder/server.crt"
 rmdir "$folder"
}
docker network create "$tag" >/dev/null
trap cleanup EXIT
openssl req -x509 -nodes -newkey rsa:2048 -subj /CN="$db" -days 1 -out "$folder/server.crt" -keyout "$folder/server.key" 2>/dev/null
export POSTGRES_PASSWORD=$(openssl rand -hex 24)
docker run --network "$tag" --name "$db" --tmpfs /var/lib/postgresql/data -e POSTGRES_PASSWORD -d postgres:17.11-bookworm >/dev/null
waitdb(){
 for i in {1..40};do
  if docker exec "$db" pg_isready -q -h 127.0.0.1 -U postgres;then return;fi
  sleep 1
 done
 exit 1
}
waitdb
docker cp "$folder/server.crt" "$db":/tmp/server.crt
docker cp "$folder/server.key" "$db":/tmp/server.key
docker exec "$db" sh -c 'chown postgres /tmp/server.*;chmod 600 /tmp/server.key'
docker exec -i "$db" sh -c 'cat >> "$PGDATA/postgresql.conf"' <<'PG'
ssl=on
ssl_cert_file='/tmp/server.crt'
ssl_key_file='/tmp/server.key'
PG
docker exec -u postgres "$db" pg_ctl reload -D /var/lib/postgresql/data >/dev/null
sql(){ docker exec -i "$db" psql -XqAt -U postgres -v ON_ERROR_STOP=1 -d "$1"; }
docker exec "$db" createdb -U postgres original
docker exec "$db" createdb -U postgres restored
export QSTASH_CURRENT_SIGNING_KEY=$(openssl rand -hex 32)
export QSTASH_NEXT_SIGNING_KEY=$(openssl rand -hex 32)
start(){
 export DATABASE_URL="postgres://postgres:$POSTGRES_PASSWORD@$db:5432/$1?sslmode=require"
 docker run -d --name "$web" -p 127.0.0.1::8080 --network "$tag" -e DATABASE_URL -e QSTASH_CURRENT_SIGNING_KEY -e QSTASH_NEXT_SIGNING_KEY -e RENDER_EXTERNAL_HOSTNAME=example.org -e PORT=8080 "$2" >/dev/null
 url=http://$(docker port "$web" 8080/tcp)
 for i in {1..30};do
  if curl -fs "$url/health" >/dev/null;then curl -fs "$url/history" |grep -q 'Recorded drill';return;fi
  sleep 1
 done
 exit 1
}
start original "$current"
docker rm -f "$web" >/dev/null
sql original <<'SQL'
INSERT INTO monitor_sources(tenant_id,provider,last_complete_at,checkpoint_ids)
SELECT id,'github',now(),ARRAY['synthetic'] FROM tenants;
INSERT INTO monitor_rounds(tenant_id,slot,completed_at,partial)
SELECT id,now(),now(),false FROM tenants;
SQL
docker exec "$db" pg_dump -U postgres -Fc -f /tmp/snapshot original
docker exec "$db" pg_restore -U postgres --exit-on-error --single-transaction -d restored /tmp/snapshot
check="SELECT checkpoint_ids[1],last_complete_at,slot,completed_at,partial,(SELECT count(*) FROM destinations) FROM monitor_sources JOIN monitor_rounds USING(tenant_id)"
before=$(echo "$check"|sql original)
for image in "$previous" "$current";do
 start restored "$image"
 [ -n "$before" ] && [ "$before" = "$(echo "$check"|sql restored)" ]
 docker rm -f "$web" >/dev/null
done
echo "Restored the synthetic database and verified both images against the same checkpoints."
