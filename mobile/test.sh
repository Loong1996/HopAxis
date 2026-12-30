#!/bin/sh
set -eu
cd "$(dirname "$0")"
case "${1:-all}" in
  android|ios|all) ;;
  *) echo "usage: $0 [android|ios|all]" >&2; exit 2 ;;
esac
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
if [ "${1:-all}" != ios ]; then
  javac --release 8 -Xlint:-options -encoding UTF-8 -d "$tmp" android/src/main/java/io/hopaxis/mobile/Controller.java android/src/main/java/io/hopaxis/mobile/Subscription.java tests/Check.java
  java -ea -cp "$tmp" io.hopaxis.mobile.Check tests/urls.tsv
fi
if [ "${1:-all}" != android ]; then
  swiftc ios/Controller.swift tests/main.swift -o "$tmp/check"
  "$tmp/check" tests/urls.tsv
fi
