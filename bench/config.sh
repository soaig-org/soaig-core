#!/bin/sh
# bench/config.sh soaig|kong ROUTES PLUGINS
# Prints the same configuration for either gateway. PLUGINS is none, limit or
# limit+key.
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
esac
