#!/bin/sh
set -eu
if [ "$#" -ne 1 ]; then
  echo '用法：scripts/build_market_offline.sh 输出目录' >&2
  exit 2
fi
exec go run -mod=readonly ./internal/market/pack "$1"
