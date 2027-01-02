#!/bin/sh
# Lints and tests the Lua code. Run it through "./start.sh test".
set -eu
minimum=99

# The tools below use the Lua of the distribution, not the one of OpenResty.
distribution() {
  env -u LUA_CPATH LUA_PATH="/opt/luacov/src/?.lua;;" "$@"
}

distribution luacheck --quiet dataplane plugins tests/plugins

rm -f /tmp/luacov.*.out
resty --shdict 'soaig_activity 1m' --shdict 'soaig_bans 4m' --shdict 'soaig_budgets 2m' --shdict 'soaig_cache 1m' --shdict 'soaig_control 1m' --shdict 'soaig_costs 1m' --shdict 'soaig_counters 1m' --shdict 'soaig_findings 2m' --shdict 'soaig_findings_details 6m' --shdict 'soaig_health 1m' --shdict 'soaig_live 1m' --shdict 'soaig_metrics 1m' --shdict 'soaig_plugins 1m' \
  -I /usr/share/lua/5.1 -I dataplane -I . -I /opt/luacov/src --errlog-level crit dataplane/spec/run.lua
distribution lua5.1 /opt/luacov/src/bin/luacov

awk '
  /^Summary/ { summary = 1 }
  summary
  summary && /^Total/ { sub("%", "", $NF); total = $NF }
  END { if (total + 0 < minimum) { print "coverage is below " minimum "%"; exit 1 } }
' minimum="$minimum" /tmp/luacov.report.out
