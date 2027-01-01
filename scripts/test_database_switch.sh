#!/bin/sh
# Use only disposable containers on a local Docker engine and loopback ports.
set -eu
cd "$(dirname "$0")/.."
export GOMAXPROCS=2
unset HOPAXIS_DB_DRIVER HOPAXIS_DB_DSN_FILE HOPAXIS_RUNTIME_TEST HOPAXIS_DB_SUITE
HOPAXIS_SWITCH_FIXTURE=$(openssl rand -hex 20)
export HOPAXIS_SWITCH_FIXTURE
mysql_id=$(docker run --pull=never -d --rm -p 127.0.0.1::3306 \
    -e MYSQL_DATABASE=hopaxis_switch -e MYSQL_ROOT_PASSWORD="$HOPAXIS_SWITCH_FIXTURE" mysql:8.4)
pg_id=""
cleanup() {
    docker rm -vf "$mysql_id" >/dev/null || :
    if [ -n "$pg_id" ]; then docker rm -vf "$pg_id" >/dev/null || :; fi
}
trap cleanup EXIT
pg_id=$(docker run --pull=never -d --rm -p 127.0.0.1::5432 \
    -e POSTGRES_DB=hopaxis_switch -e POSTGRES_USER=hopaxis_test \
    -e POSTGRES_PASSWORD="$HOPAXIS_SWITCH_FIXTURE" postgres:17-alpine)
HOPAXIS_SWITCH_MYSQL=$(docker port "$mysql_id" 3306/tcp | cut -d: -f2)
HOPAXIS_SWITCH_POSTGRES=$(docker port "$pg_id" 5432/tcp | cut -d: -f2)
export HOPAXIS_SWITCH_MYSQL HOPAXIS_SWITCH_POSTGRES
attempt=0
until docker exec "$mysql_id" mysqladmin ping --host=127.0.0.1 --silent >/dev/null &&
      docker exec "$pg_id" pg_isready -h 127.0.0.1 -U hopaxis_test >/dev/null
do
    attempt=$((attempt+1))
    if [ "$attempt" -ge 60 ]; then echo "数据库未就绪" >&2; exit 1; fi
    sleep 1
done
docker exec -e MYSQL_PWD="$HOPAXIS_SWITCH_FIXTURE" "$mysql_id" mysql -uroot -e 'CREATE DATABASE hopaxis_reverse; CREATE DATABASE hopaxis_initial; CREATE DATABASE hopaxis_console'
docker exec "$pg_id" createdb -U hopaxis_test hopaxis_reverse
docker exec "$pg_id" createdb -U hopaxis_test hopaxis_console
go test -p 2 -mod=readonly ./internal/control -count=1 -run '^TestDatabaseSwitch(Web)?Docker$' -v -timeout=4m
