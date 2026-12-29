#!/bin/sh
# Run both real engines and the test binary on a private loopback, without
# publishing ports, mounting host paths, or using any operator DSNs.
set -eu
cd "$(dirname "$0")/.."
work=$(mktemp -d)
pg=
my=
cleanup() {
    if [ -n "$my" ]; then docker rm -fv "$my" >/dev/null || :; fi
    if [ -n "$pg" ]; then docker rm -fv "$pg" >/dev/null || :; fi
    rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

arch=$(docker version --format '{{.Server.Arch}}')
GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go test -tags database_integration -c -o "$work/database.test" ./internal/persist/backends
password=$(openssl rand -hex 20)
pg=$(docker run -d --network none -e POSTGRES_DB=hopaxis_test -e POSTGRES_USER=archive \
    -e POSTGRES_PASSWORD="$password" postgres:17-alpine)
my=$(docker run -d --network "container:$pg" -e MYSQL_DATABASE=hopaxis_test \
    -e MYSQL_USER=archive -e MYSQL_PASSWORD="$password" -e MYSQL_RANDOM_ROOT_PASSWORD=yes mysql:8.4)
docker cp "$work/database.test" "$pg:/tmp/database.test"
attempt=0
until docker exec "$pg" pg_isready -q -h 127.0.0.1 -U archive -d hopaxis_test &&
      docker exec -e MYSQL_PWD="$password" "$my" mysql -h127.0.0.1 -uarchive hopaxis_test -e 'SELECT 1' >/dev/null 2>&1
do
    attempt=$((attempt + 1))
    [ "$attempt" -lt 90 ] || { echo "等待测试数据库启动超时" >&2; exit 1; }
    sleep 1
done
docker exec -e HOPAXIS_TEST_DB_PASSWORD="$password" "$pg" /tmp/database.test -test.v -test.timeout=3m
