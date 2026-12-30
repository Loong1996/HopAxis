#!/bin/sh
# A separate, explicitly requested companion. Never fetch or include upstream
# sources during an ordinary HopAxis build.
set -eu
umask 077
if [ "$#" != 2 ];then
 echo "Usage: $0 /path/to/forwardx_wireguard_bind.go /new/path/to/helper" >&2
 exit 2
fi
src=$1
dest=$2
case "$src:$dest" in /*:/*) ;; *) echo 'Use absolute paths' >&2;exit 1;;esac
test ! -e "$dest" && test ! -L "$dest" || { echo 'Output already exists' >&2; exit 1; }
root=$(CDPATH="" cd -- "$(dirname "$0")/.." && pwd)
cd "$root"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp "$src" "$work/upstream.go"
digest(){
 if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi
}
expected=e2bd8002dd3b00a932cf13346fb737ad4d0aefab51e7fabbbc4fc259890d21e2
[ "$(digest "$work/upstream.go"|awk '{print $1}')" = "$expected" ] || { echo 'Wrong component or source revision' >&2;exit 1; }
cp integrations/forwardxwg/adapter.go.in "$work/adapter.go"
CGO_ENABLED=0 go build -mod=readonly -buildvcs=false -trimpath -o "$work/bridge" "$work/upstream.go" "$work/adapter.go"
install -m 0755 "$work/bridge" "$dest"
digest "$dest"
