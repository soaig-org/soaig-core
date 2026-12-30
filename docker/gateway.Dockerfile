# syntax=docker/dockerfile:1
# Data plane: OpenResty, the Lua gateway, its plugins and the agent that receives the
# configuration. The other plugins are in https://github.com/soaig-org/soaig-marketplace

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH VERSION=0.12.0-dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X github.com/soaig-org/soaig-core/internal.Version=$VERSION" \
      -o /out/soaig-agent ./cmd/gateway-commands \
 && ln -s soaig-agent /out/soaigctl
RUN mkdir /licenses \
 && cp LICENSE THIRD_PARTY.md /licenses/ \
 && licenses/collect.sh go ./cmd/gateway-commands > /licenses/go.txt

# HTTP client of the gateway, v0.18.0.
FROM scratch AS http-client
ADD https://github.com/ledgetech/lua-resty-http.git#03995ff9a08194d48d446ed2fa099cd6de38fbef /

# OpenResty without what the gateway never loads: three modules of nginx for images, XSLT
# and GeoIP, which bring most of the libraries, the documentation and the tools. The rest
# stays, so that a new version of OpenResty does not lose a file in silence.
# tests/image.sh finds what is missing.
FROM openresty/openresty:1.31.9.1-2-alpine-slim@sha256:3497e3b9b47769ca458ec4269e9f701a6385f0171e9645214b83ad6a6ad4280c AS openresty
WORKDIR /usr/local/openresty
COPY licenses licenses
# Before the documentation goes: it holds the licenses of the Lua libraries, and the
# versions for the SBOM.
RUN licenses/collect.sh pod pod > /licenses.txt
COPY docker/openresty-sbom.sh /
COPY --from=http-client /lib/resty site/lualib/resty
RUN /openresty-sbom.sh site/lualib/resty > openresty.cdx.json
RUN rm -r licenses pod resty.index nginx/modules luajit/bin luajit/include pcre2/include \
      openssl3/lib/cmake pcre2/lib/libpcre2-16.* pcre2/lib/libpcre2-32.* pcre2/lib/libpcre2-posix.* \
 && find . -name pkgconfig -prune -exec rm -r {} + \
 && find . -name '*.la' -delete \
 && find bin -type f -delete

# Its own stage for licenses/list.sh, which reads the packages.
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS system
# With the security fixes published since the base image was built. The entrypoint gives
# jemalloc to nginx, see docs/adr/0076-memory-allocator.md.
RUN apk upgrade --no-cache \
 && apk add --no-cache jemalloc libgcc tzdata zlib \
 && addgroup -g 65532 soaig \
 && adduser -D -H -u 65532 -G soaig -s /sbin/nologin soaig \
 && install -d -o soaig -g soaig /var/lib/soaig

FROM system AS gateway
ENV PATH=$PATH:/usr/local/openresty/nginx/sbin:/usr/local/openresty/bin
COPY --from=openresty /usr/local/openresty /usr/local/openresty
COPY --from=openresty /licenses.txt /usr/share/licenses/soaig/openresty.txt
COPY --from=http-client /LICENSE /usr/share/licenses/soaig/lua-resty-http.txt
COPY --from=build /out/ /usr/local/bin/
COPY --from=build /licenses /usr/share/licenses/soaig
COPY deploy/gateway-entrypoint.sh /usr/local/bin/soaig-gateway
COPY deploy/gateway-engines.sh /usr/local/bin/soaig-engines
COPY dataplane /opt/soaig/dataplane
COPY plugins /opt/soaig/plugins
USER 65532:65532
VOLUME /var/lib/soaig
EXPOSE 8000 8443 8100
STOPSIGNAL SIGQUIT
HEALTHCHECK --interval=10s --timeout=3s --start-period=30s --start-interval=1s \
  CMD wget -qO /dev/null "http://127.0.0.1:${SOAIG_STATUS_PORT:-8100}/health" || exit 1
ENTRYPOINT ["soaig-gateway"]

# The production image, plus a reload when a mounted Lua file changes.
FROM gateway AS dev
COPY deploy/watch.sh /usr/local/bin/soaig-watch
ENV SOAIG_WATCH=/opt/soaig

FROM gateway
