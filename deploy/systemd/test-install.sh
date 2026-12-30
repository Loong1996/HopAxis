#!/bin/sh
# Isolated installer regression. Expects a Linux image with systemd-analyze.
set -eu
image=${1:?Pass a local Linux image containing systemd-analyze and GNU coreutils}
arch=$(docker image inspect --format '{{.Architecture}}' "$image")
[ "$arch" != arm ] || arch=armv7
test -s "bin/hopaxis-linux-$arch"
docker run --rm --network none --entrypoint /bin/sh -i \
    -v "$PWD/install.sh:/install.sh:ro" \
    -v "$PWD/scripts/setup-bbr.sh:/release/setup-bbr.sh:ro" \
    -v "$PWD/deploy/systemd:/units:ro" \
    -v "$PWD/bin/hopaxis-linux-$arch:/release/hopaxis-linux-$arch:ro" \
    -e "arch=$arch" "$image" -eu <<'CHECK'
cd /release
failif() { if "$@"; then echo 'Unexpected successful installation' >&2; exit 1; fi; }
install_release() { sh /install.sh --offline /release "$@"; }
cp /units/*.service .
sha256sum hopaxis-* setup-bbr.sh > SHA256SUMS
mkdir -p /var/lib/realmctl /usr/local/bin
echo legacy >/var/lib/realmctl/keep
echo changed >>hopaxis-node.service
failif install_release both
test ! -f /usr/local/bin/hopaxis
cp /units/hopaxis-node.service .
install_release
test ! -f /etc/systemd/system/hopaxis-controller.service
/usr/local/bin/hopaxis version
install_release both
install_release both
mkdir -p "drivers/$arch"
for tool in realm gost LICENSE.realm LICENSE.gost; do echo fixture >"drivers/$arch/$tool"; done
sha256sum ./drivers/"$arch"/* >>SHA256SUMS
install_release both --drivers
test -x /usr/local/lib/hopaxis/realm
test -x /usr/local/lib/hopaxis/gost
systemd-analyze verify /etc/systemd/system/hopaxis-bbr.service /etc/systemd/system/hopaxis-controller.service /etc/systemd/system/hopaxis-node.service
echo '# new revision' >>hopaxis-node.service
sha256sum hopaxis-* setup-bbr.sh > SHA256SUMS
failif install_release node
/usr/local/bin/hopaxis controller --listen 127.0.0.1:0 --data /tmp/demo &
pid=$!
trap 'kill "$pid" 2>/dev/null || :' EXIT
sleep 1
kill -0 "$pid"
failif install_release node --upgrade
kill "$pid"
wait "$pid"
trap - EXIT
install_release node --upgrade
cmp hopaxis-node.service /etc/systemd/system/hopaxis-node.service
echo '# local change' >>/etc/systemd/system/hopaxis-node.service
failif install_release node --upgrade
test "$(cat /var/lib/realmctl/keep)" = legacy
echo 'PASS install, upgrade, in-use guard, checksums, local edits, systemd verification'
CHECK
