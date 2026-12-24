#!/bin/sh
# bench/tyk.sh FOLDER ROUTES PLUGINS
# Writes the configuration of bench/config.sh for Tyk, which reads one file for each
# API: tyk.conf, apps/, and key.json, the session of the key.
set -eu
folder=$1 routes=$2 plugins=$3
rate=1000000000

mkdir "$folder/apps"
cat > "$folder/tyk.conf" << EOF
{
  "listen_port": 8000, "secret": "benchmark-admin", "app_path": "/opt/tyk-gateway/apps",
  "template_path": "/opt/tyk-gateway/templates", "middleware_path": "/opt/tyk-gateway/middleware",
  "storage": {"type": "redis", "host": "redis", "port": 6379, "optimisation_max_idle": 2000, "optimisation_max_active": 4000},
  "enable_analytics": false, "policies": {"policy_source": "file"},
  "hash_keys": true, "max_idle_connections_per_host": 500
}
EOF

keyless=true limit=""
[ "$plugins" != limit+key ] || keyless=false
[ "$plugins" != limit ] || limit="\"global_rate_limit\": {\"rate\": $rate, \"per\": 60},"
rights=""
for i in $(seq "$routes"); do
  cat > "$folder/apps/s$i.json" << EOF
{
  "name": "s$i", "api_id": "s$i", "org_id": "bench", "active": true, "use_keyless": $keyless, $limit
  "auth": {"auth_header_name": "X-API-Key"}, "strip_auth_data": true,
  "proxy": {"listen_path": "/service-$i/", "target_url": "http://upstream:8080/", "strip_listen_path": true},
  "version_data": {"not_versioned": true, "versions": {"Default": {"name": "Default"}}}
}
EOF
  rights="$rights${rights:+, }\"s$i\": {\"api_id\": \"s$i\", \"api_name\": \"s$i\", \"versions\": [\"Default\"]}"
done
echo "{\"org_id\": \"bench\", \"rate\": $rate, \"per\": 60, \"quota_max\": -1, \"access_rights\": {$rights}}" > "$folder/key.json"
