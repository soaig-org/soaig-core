#!/bin/sh
# bench/higress.sh FOLDER ROUTES PLUGINS
# Writes the configuration of bench/config.sh for Higress, which reads one file for each
# Kubernetes object, even outside Kubernetes. It refuses a domain without a dot, hence the
# second name of the upstream.
set -eu
folder=$1 routes=$2 plugins=$3
rate=1000000000

mkdir "$folder/mcpbridges" "$folder/ingresses" "$folder/wasmplugins"
cat > "$folder/mcpbridges/default.yaml" << END
apiVersion: networking.higress.io/v1
kind: McpBridge
metadata: {name: default, namespace: higress-system, resourceVersion: "1"}
spec:
  registries: [{name: api, type: dns, domain: upstream.bench, port: 8080, protocol: http}]
END

# The limit of Envoy, on the node. The burst of 5 times the rate would not fit in 32 bits.
limit=""
[ "$plugins" = none ] ||
  limit=", higress.io/route-limit-rpm: \"$rate\", higress.io/route-limit-burst-multiplier: \"1\""
for i in $(seq "$routes"); do
  cat > "$folder/ingresses/s$i.yaml" << END
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: s$i
  namespace: higress-system
  resourceVersion: "1"
  annotations: {higress.io/destination: "api.dns:8080"$limit}
spec:
  rules:
    - http:
        paths:
          - path: /service-$i
            pathType: Prefix
            backend: {resource: {apiGroup: networking.higress.io, kind: McpBridge, name: default}}
END
done

[ "$plugins" != limit+key ] || cat > "$folder/wasmplugins/key-auth.yaml" << END
apiVersion: extensions.higress.io/v1alpha1
kind: WasmPlugin
metadata: {name: key-auth, namespace: higress-system, resourceVersion: "1"}
spec:
  url: http://localhost:8002/plugins/key-auth/2.0.1/plugin.wasm
  phase: AUTHN
  priority: 310
  failStrategy: FAIL_CLOSE
  defaultConfigDisable: false
  defaultConfig:
    global_auth: true
    in_header: true
    in_query: false
    keys: [X-API-Key]
    consumers: [{name: load, credential: benchmark-key}]
END
