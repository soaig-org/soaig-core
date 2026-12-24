#!/bin/sh
# bench/config.sh soaig|kong|apisix|traefik ROUTES PLUGINS
# Prints the same configuration for each gateway. PLUGINS is none, limit or
# limit+key. Traefik has no API keys in its open source version.
set -eu
gateway=$1 routes=$2 plugins=$3
key=benchmark-key

case $gateway in
  soaig)
    echo "format: soaig/v1"
    echo "services:"
    for i in $(seq "$routes"); do echo "  - {name: s$i, host: upstream, port: 8080}"; done
    echo "routes:"
    for i in $(seq "$routes"); do echo "  - {name: r$i, service: s$i, paths: [/service-$i]}"; done
    [ "$plugins" = none ] || {
      echo "plugins:"
      echo "  - {name: limit, plugin: rate-limiting, config: {limits: [{window: minute, limit: 1000000000}]}}"
    }
    [ "$plugins" != limit+key ] || {
      echo "  - {name: key, plugin: key-auth}"
      echo "consumers: [{name: load}]"
      echo "keys: [{name: load, consumer: load, sha256: $(printf %s "$key" | sha256sum | cut -d' ' -f1)}]"
    }
    ;;
  kong)
    echo "_format_version: '3.0'"
    echo "services:"
    for i in $(seq "$routes"); do
      echo "  - {name: s$i, url: 'http://upstream:8080', routes: [{name: r$i, paths: [/service-$i]}]}"
    done
    [ "$plugins" = none ] || {
      echo "plugins:"
      echo "  - {name: rate-limiting, config: {minute: 1000000000, policy: local}}"
    }
    [ "$plugins" != limit+key ] || {
      echo "  - {name: key-auth, config: {key_names: [X-API-Key], hide_credentials: true}}"
      echo "consumers: [{username: load, keyauth_credentials: [{key: $key}]}]"
    }
    ;;
  apisix)
    limit='limit-count: {count: 1000000000, time_window: 60, key: remote_addr, policy: local}'
    echo "routes:"
    for i in $(seq "$routes"); do echo "  - {id: r$i, uri: /service-$i/*, upstream_id: api}"; done
    echo "upstreams: [{id: api, type: roundrobin, nodes: {'upstream:8080': 1}}]"
    case $plugins in
      limit) echo "global_rules: [{id: 1, plugins: {$limit}}]" ;;
      limit+key)
        echo "global_rules: [{id: 1, plugins: {$limit, key-auth: {header: X-API-Key, hide_credentials: true}}}]"
        echo "consumers: [{username: load, plugins: {key-auth: {key: $key}}}]"
        ;;
    esac
    # APISIX only reads a file that ends with this line.
    echo "#END"
    ;;
  traefik)
    middlewares=""
    [ "$plugins" = none ] || middlewares=", middlewares: [limit]"
    echo "http:"
    echo "  routers:"
    for i in $(seq "$routes"); do echo "    r$i: {rule: 'PathPrefix(\`/service-$i/\`)', service: api$middlewares}"; done
    echo "  services: {api: {loadBalancer: {servers: [{url: 'http://upstream:8080'}]}}}"
    [ "$plugins" = none ] || echo "  middlewares: {limit: {rateLimit: {average: 1000000000, burst: 1000000000, period: 1m}}}"
    ;;
esac
