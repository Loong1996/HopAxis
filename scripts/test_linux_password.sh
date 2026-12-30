#!/bin/sh
# Exercise the actual passwd executable and two-step login on throwaway SQLite.
set -eu
umask 077
cd "$(dirname "$0")/.."
work=$(mktemp -d "${TMPDIR:-/tmp}/hopaxis-passwd.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
python3 -I -B - "$work" <<'PY'
from pathlib import Path
import json
import sys
source = Path("scripts/testdata/linux_password_test.go").resolve()
target = Path("internal/control/linux_manager_password_test.go").absolute()
if target.exists():
    raise SystemExit("Overlay target exists")
Path(sys.argv[1], "overlay.json").write_text(json.dumps({"Replace": {str(target): str(source)}}))
PY
# Strip all database and application configuration, including external credentials.
env -i HOME="$HOME" PATH="$PATH" TMPDIR="$work" GOTMPDIR="$work" GOPROXY=off \
    GOTOOLCHAIN="${GOTOOLCHAIN:-auto}" GOMAXPROCS=2 TEST_PASSWORD_CLI="$work/hopaxis" sh -ec '
    go build -p 2 -mod=readonly -buildvcs=false -o "$TEST_PASSWORD_CLI" ./cmd/hopaxis
    go test -p 2 -mod=readonly -overlay "$TMPDIR/overlay.json" -count=1 -v ./internal/control \
        -run "^Test(AdminFactor|LinuxManagerOfflinePassword)"
'
