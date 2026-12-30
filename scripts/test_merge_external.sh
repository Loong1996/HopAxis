#!/bin/sh
# Only disposable local images, private loopback, no host ports or host DSNs.
set -eu
umask 077
cd "$(dirname "$0")/.."
case "${DOCKER_HOST:-$(docker context inspect "$(docker context show)" --format '{{.Endpoints.docker.Host}}')}" in
 unix://*) ;;
 *) printf '%s\n' 'D03 tests require a local Docker socket' >&2; exit 2 ;;
esac
mkdir -p bin/next-release/commerce
dir=$(mktemp -d "$PWD/bin/next-release/commerce/databases.XXXXXXXX")
pg=
my=
finish_merge_tests() {
    [ -z "$my" ] || docker rm -fv "$my" >/dev/null
    [ -z "$pg" ] || docker rm -fv "$pg" >/dev/null
    rm -rf "$dir"
}
trap finish_merge_tests EXIT
trap 'exit 1' HUP INT TERM
arch=$(docker version --format '{{.Server.Arch}}')
docker image inspect postgres:17-alpine mysql:8.4 >/dev/null
export TMPDIR="$dir" GOMAXPROCS=2
GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go test -p 2 -mod=readonly -c -o "$dir/merge.test" ./internal/control
pw=$(openssl rand -hex 20)
pg=$(docker run -d --pull=never --network none -e POSTGRES_PASSWORD="$pw" postgres:17-alpine)
my=$(docker run -d --pull=never --network "container:$pg" -e MYSQL_ROOT_PASSWORD="$pw" mysql:8.4)
docker cp "$dir/merge.test" "$pg:/tmp/merge.test"
i=0
until docker exec "$pg" pg_isready -q -h 127.0.0.1 -U postgres &&
      docker exec -e MYSQL_PWD="$pw" "$my" mysql -h127.0.0.1 -uroot -e 'SELECT 1' >/dev/null 2>&1
do
    i=$((i+1))
    if [ "$i" -gt 90 ];then echo 'isolated database startup timed out' >&2; exit 1;fi
    sleep 1
done
failed=0
for engine in mysql postgres;do
    for role in source target recovery;do
        db="qa_$role"
        if [ "$engine" = mysql ]; then
            docker exec -e MYSQL_PWD="$pw" "$my" mysql -uroot -e "CREATE DATABASE $db"
            dsn="root:$pw@tcp(127.0.0.1:3306)/$db?timeout=5s"
        else
            docker exec "$pg" createdb -U postgres "$db"
            dsn="postgres://postgres:$pw@127.0.0.1:5432/$db?sslmode=disable&connect_timeout=5"
        fi
        printf '%s\n' "$dsn" | docker exec -i "$pg" sh -ec "umask 077; cat > /tmp/merge-$role.dsn"
    done
    printf '%s\n' "Testing isolated $engine"
    docker exec -e GOMAXPROCS=2 -e HOPAXIS_RUNTIME_TEST=MergeExternalPrimary -e HOPAXIS_MERGE_ISOLATED=1 \
        -e HOPAXIS_DB_DRIVER="$engine" -e HOPAXIS_DB_DSN_FILE=/tmp/merge-source.dsn \
        -e TEST_MERGE_DSN=/tmp/merge-target.dsn -e TEST_MERGE_RECOVERY=/tmp/merge-recovery.dsn \
        "$pg" /tmp/merge.test -test.run '^TestMergeExternalPrimary$' -test.v -test.timeout 240s || failed=1
done
exit "$failed"
