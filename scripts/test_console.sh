#!/bin/sh
# Run with an existing locally built HopAxis binary. All controllers, Nodes,
# sessions and checkout fixtures are disposable. Ignore deployment credentials.
set -eu
cd "$(dirname "$0")/.."
binary=${1:-bin/hopaxis}
test -x "$binary" || { echo "请先运行 make build 或提供本机构建的程序路径" >&2; exit 2; }
for key in $(env | sed -n 's/^\(HOPAXIS_[a-zA-Z0-9_]*\)=.*/\1/p'); do unset "$key"; done
export PYTHONDONTWRITEBYTECODE=1

for name in ui modules console_wave group_paths batch ny_import admin_factor staff_ui commerce_extended; do
    python3 "scripts/test_$name.py" --binary "$binary" --browser both
done
for name in service_selection exit_view large_lists i18n new_i18n wave_i18n themes plan_periods status_i18n payments; do
    python3 "scripts/test_$name.py" --browser both
done
for engine in chromium webkit; do
    python3 scripts/test_groups.py --binary "$binary" --browser "$engine"
    python3 scripts/test_dns_groups.py --browser "$engine"
    python3 scripts/test_theme_market.py --binary "$binary" --browser "$engine"
    python3 scripts/test_target_pools.py "$binary" --browser "$engine"
done
python3 scripts/test_nic_limits.py
python3 scripts/test_release_console.py --binary "$binary"
python3 scripts/test_route_columns.py
python3 scripts/test_notifications.py "$binary"
python3 internal/commerce/testdata/portal.py "$binary"
python3 internal/commerce/testdata/confirmation.py "$binary"
python3 internal/commerce/testdata/portal_views.py "$binary"
python3 internal/commerce/testdata/tickets.py "$binary"
node --test internal/assistant/dashboard_test.mjs
