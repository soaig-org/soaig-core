# syntax=docker/dockerfile:1
# Public demonstration: a gateway, its control plane, their database and a sample API
# in one container, that visitors can only read. See deploy/demo/README.md.
ARG GATEWAY_IMAGE=ltoinel/soaig-gateway:latest
ARG CONTROL_PLANE_IMAGE=ltoinel/soaig-control-plane:latest
FROM ${GATEWAY_IMAGE} AS gateway
USER 0
# The documentation of a library shows an example of a private key, which the search
# for secrets takes for a real one. The rest stays: it holds the license.
RUN sed -i '/BEGIN RSA PRIVATE KEY/,/END RSA PRIVATE KEY/d' /usr/local/openresty/pod/lua-resty-rsa-*/*.pod
FROM ${CONTROL_PLANE_IMAGE} AS control-plane

# The same Alpine as the gateway, whose programs run here as they are.
FROM postgres:17-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325
COPY --from=gateway /usr/local/openresty /usr/local/openresty
COPY --from=gateway /usr/local/bin/soaig* /usr/local/bin/
COPY --from=gateway /opt/soaig /opt/soaig
COPY --from=control-plane /usr/local/bin/soaig-control-plane /usr/local/bin/
COPY --from=control-plane /usr/share/soaig /usr/share/soaig
COPY --from=gateway /usr/share/licenses/soaig /usr/share/licenses/soaig-gateway
COPY --from=control-plane /usr/share/licenses/soaig /usr/share/licenses/soaig-control-plane
COPY licenses/texts/postgresql.txt /usr/share/licenses/postgresql/COPYRIGHT
COPY deploy/demo /opt/demo
# The catalog that visitors look at, without the packages: nothing can be installed from it.
ADD --chmod=755 --checksum=sha256:1529f1136adbae8d9e7b4548624525140b492a3a9123f397fa4a9a61495f58ff \
  https://raw.githubusercontent.com/soaig-org/soaig-marketplace/ce83f29f65dbc8bbe1780bf8320502cd6dc9c497/marketplace.json \
  /opt/demo/marketplace/
# The corrections of Alpine since this version of PostgreSQL. Nothing uses gosu here.
RUN apk upgrade --no-cache && rm /usr/local/bin/gosu
# initdb refuses a user without a name.
RUN adduser -D -H -u 65532 -s /sbin/nologin soaig
ENV PATH=/usr/local/openresty/bin:$PATH
USER 65532:65532
EXPOSE 8080
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=10s --timeout=3s --start-period=60s --start-interval=1s \
  CMD wget -qO /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/opt/demo/start.sh"]
