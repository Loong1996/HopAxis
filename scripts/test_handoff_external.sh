#!/bin/sh
set -eu
# Disposable loopback only. Both images must already be present locally.
cd "$(dirname "$0")/.."
mkdir -p bin/next/test-8
dir=$(mktemp -d "$PWD/bin/next/test-8/handoff.XXXXXXXX")
export TMPDIR="$dir"
pg=
my=
cleanup(){
 rm -rf "$dir"
 if [ -n "$my" ];then docker rm -fv "$my" >/dev/null;fi
 if [ -n "$pg" ];then docker rm -fv "$pg" >/dev/null;fi
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
arch=$(docker version --format '{{.Server.Arch}}')
for suite in control cli;do
 GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go test -p 2 -c -o "$dir/$suite.test" "./internal/$suite"
done
pw=$(openssl rand -hex 20)
pg=$(docker run --pull=never -d --network none -e POSTGRES_PASSWORD="$pw" postgres:17-alpine)
my=$(docker run --pull=never -d --network "container:$pg" -e MYSQL_ROOT_PASSWORD="$pw" mysql:8.4)
docker cp "$dir/control.test" "$pg:/tmp/control.test"
docker cp "$dir/cli.test" "$pg:/tmp/cli.test"
i=0
until docker exec "$pg" pg_isready -q -h 127.0.0.1 -U postgres &&
 docker exec -e MYSQL_PWD="$pw" "$my" mysql -h127.0.0.1 -uroot -e 'SELECT 1' >/dev/null 2>&1
do
 i=$((i+1)); [ "$i" -lt 90 ] || exit 1; sleep 1
done
failure=0
for engine in mysql postgres;do
 for suite in control cli;do
 echo "--- $engine $suite"
 for kind in src dst bak;do
  db="${suite}_${kind}"
  if [ "$engine" = mysql ];then
   docker exec -e MYSQL_PWD="$pw" "$my" mysql -uroot -e "CREATE DATABASE $db"
   dsn="root:$pw@tcp(127.0.0.1:3306)/$db?timeout=5s"
  else
   docker exec "$pg" createdb -U postgres "$db"
   dsn="postgres://postgres:$pw@127.0.0.1:5432/$db?sslmode=disable&connect_timeout=5"
  fi
  printf '%s\n' "$dsn" | docker exec -i "$pg" sh -ec "umask 077; cat >/tmp/$kind.dsn"
 done
 docker exec -e HOPAXIS_RUNTIME_TEST=HandoffExternalPrimary -e HOPAXIS_DB_DRIVER="$engine" -e HOPAXIS_DB_DSN_FILE=/tmp/src.dsn -e TEST_HANDOFF_DSN_FILE=/tmp/dst.dsn -e TEST_RECOVERY_DSN_FILE=/tmp/bak.dsn "$pg" "/tmp/$suite.test" -test.run '^TestHandoffExternalPrimary$' -test.v -test.timeout 90s || failure=1
 done
done
exit "$failure"
