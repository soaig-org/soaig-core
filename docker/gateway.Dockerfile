# syntax=docker/dockerfile:1
# Data plane: OpenResty, the Lua gateway, the official plugins, the agent that
# receives the configuration and the engines of the plugins waf and data-mapper.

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
RUN waf/rules.sh /waf-rules
RUN mkdir /licenses \
 && cp LICENSE THIRD_PARTY.md /licenses/ \
 && licenses/collect.sh go ./cmd/gateway-commands > /licenses/go.txt

# cargo-auditable writes the list of the crates in the programs, which the scans of the
# image read. Not Rust 1.99 or later: its LLVM 23 compiles is_ascii_alphanumeric() to
# slower code, and the engine of the plugin waf inspects 4% fewer requests. Measure again
# before an update, and remove the limit from .github/dependabot.yml.
FROM rust:1.98.1-alpine@sha256:7cc1c22d77d9432f7fe012a70e6d3e555af54c2a6832700ed7d553f1769ae89f AS rust
RUN apk add --no-cache build-base \
 && cargo install --locked --version 0.7.8 cargo-auditable
WORKDIR /src

# Engine of the plugin waf.
FROM rust AS waf
COPY waf/Cargo.toml waf/Cargo.lock waf/rules.conf ./
COPY waf/src src
RUN cargo auditable build --release --locked
COPY licenses licenses
RUN licenses/collect.sh rust . > /licenses.txt

# Engine of the plugin data-mapper. The same lines are in control-plane.Dockerfile.
FROM rust AS mapper
COPY mapper/Cargo.toml mapper/Cargo.lock ./
COPY mapper/src src
RUN cargo auditable build --release --locked
COPY licenses licenses
RUN licenses/collect.sh rust . > /licenses.txt

# Folders of the plugins that have a program, for the packages of the marketplace. The
# image does not hold them: docker build --target package-waf --output FOLDER .
FROM scratch AS package-waf
COPY plugins/waf /
COPY --from=waf /src/target/release/soaig-waf /bin/
COPY --from=waf /licenses.txt /
COPY --from=build /waf-rules /rules

FROM scratch AS package-data-mapper
COPY plugins/data-mapper /
COPY --from=mapper /src/target/release/soaig-mapper /bin/
COPY --from=mapper /licenses.txt /

# HTTP client of the gateway, v0.18.0.
FROM scratch AS http-client
ADD https://github.com/ledgetech/lua-resty-http.git#03995ff9a08194d48d446ed2fa099cd6de38fbef /

# Countries of the addresses, for the plugin geoip. In the public domain (PDDL), see
# docs/adr/0027-countries.md. It changes every day under the same name: this is the
# only download without a fixed version.
FROM scratch AS countries
ADD --chmod=644 https://github.com/sapics/ip-location-db/releases/download/latest/user-country.mmdb /country.mmdb

# Folder of the plugin geoip with its database, for the marketplace.
FROM scratch AS package-geoip
COPY plugins/geoip /
COPY --from=countries /country.mmdb /

# OpenResty without what the gateway never loads: three modules of nginx for images, XSLT
# and GeoIP, which bring most of the libraries, the documentation and the tools. The rest
# stays, so that a new version of OpenResty does not lose a file in silence.
# tests/image.sh finds what is missing.
FROM openresty/openresty:1.31.9.1-2-alpine-slim@sha256:3497e3b9b47769ca458ec4269e9f701a6385f0171e9645214b83ad6a6ad4280c AS openresty
WORKDIR /usr/local/openresty
COPY licenses licenses
# Before the documentation goes: it holds the licenses of the Lua libraries.
RUN licenses/collect.sh pod pod > /licenses.txt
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

# Folder of the plugin compression with its libraries, for the marketplace: the image does
# not have them, see docs/adr/0079-compressed-answers.md. Brotli has two libraries: the
# first one looks for the other in its own folder.
FROM system AS encoders
RUN apk add --no-cache brotli-libs patchelf zstd-libs \
 && mkdir /lib-compression \
 && cp -L /usr/lib/libbrotlicommon.so.1 /usr/lib/libbrotlienc.so.1 /usr/lib/libzstd.so.1 /lib-compression/ \
 && patchelf --set-rpath '$ORIGIN' /lib-compression/libbrotlienc.so.1
COPY licenses licenses
RUN licenses/collect.sh texts brotli zstd > /licenses.txt

FROM scratch AS package-compression
COPY marketplace/plugins/compression /
COPY --from=encoders /lib-compression /lib
COPY --from=encoders /licenses.txt /

FROM system AS gateway
ENV PATH=$PATH:/usr/local/openresty/nginx/sbin:/usr/local/openresty/bin
COPY --from=openresty /usr/local/openresty /usr/local/openresty
COPY --from=openresty /licenses.txt /usr/share/licenses/soaig/openresty.txt
COPY --from=http-client /lib/resty /usr/local/openresty/site/lualib/resty
COPY --from=http-client /LICENSE /usr/share/licenses/soaig/lua-resty-http.txt
COPY --from=build /out/ /usr/local/bin/
COPY --from=waf /src/target/release/soaig-waf /usr/local/bin/
COPY --from=mapper /src/target/release/soaig-mapper /usr/local/bin/
COPY --from=build /licenses /usr/share/licenses/soaig
COPY --from=waf /licenses.txt /usr/share/licenses/soaig/waf.txt
COPY --from=mapper /licenses.txt /usr/share/licenses/soaig/data-mapper.txt
COPY --from=build /waf-rules /opt/soaig/waf-rules
COPY --from=countries /country.mmdb /opt/soaig/geoip/country.mmdb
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
