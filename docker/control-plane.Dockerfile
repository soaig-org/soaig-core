# syntax=docker/dockerfile:1
# Control plane: static binaries in an image without shell.

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

# The admin portal, pinned by commit: https://github.com/soaig-org/soaig-portal
FROM --platform=$BUILDPLATFORM node:26-alpine@sha256:5f34ae846dc28d3666d2929d94301a3cf79ca946c36f467525ee869dfb171e33 AS portal
WORKDIR /portal
ADD https://github.com/soaig-org/soaig-portal.git#ac1e6895951f659341c1ea6ce5da73f13f53beb3 .
RUN npm ci --ignore-scripts --no-audit --no-fund && npm run build
# What the portal holds, for the SBOM of the image: its files do not say it.
RUN npm pkg delete devDependencies \
 && npm prune --offline --ignore-scripts --no-audit --no-fund \
 && npm sbom --sbom-format=cyclonedx > portal.cdx.json

# Rebuilds and restarts when a mounted Go file changes.
FROM source AS dev
COPY deploy/watch.sh /usr/local/bin/soaig-watch
COPY --from=portal /portal/dist /usr/share/soaig/portal
ENV GOCACHE=/var/cache/go-build
# Compiled once here, so that the first start is quick for any user.
RUN go build -o /dev/null ./cmd/soaig-control-plane && chmod -R a+rwX /var/cache/go-build
VOLUME /var/cache/go-build
ENTRYPOINT ["soaig-watch", "/src", "sh", "-c", "go build -o /tmp/soaig-control-plane ./cmd/soaig-control-plane && exec /tmp/soaig-control-plane"]

FROM source AS build
ARG TARGETOS TARGETARCH VERSION=0.12.0-dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X github.com/soaig-org/soaig-core/internal.Version=$VERSION" \
      -o /out/ ./cmd/soaig-control-plane
# A new volume takes the owner of the folder that it covers: the keys, and the token that the
# gateways of the same machine read.
RUN install -d -m 700 /folders/tls /folders/join
RUN mkdir /licenses \
 && cp LICENSE THIRD_PARTY.md /licenses/ \
 && licenses/collect.sh go ./cmd/soaig-control-plane > /licenses/go.txt

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/soaig-control-plane /usr/local/bin/
COPY --from=build --chown=65532:65532 /folders /etc/soaig
COPY --from=portal /portal/dist /usr/share/soaig/portal
COPY --from=portal /portal/portal.cdx.json /usr/share/soaig/
COPY --from=build /licenses /usr/share/licenses/soaig
EXPOSE 8001 8005
HEALTHCHECK --interval=10s --timeout=5s --start-period=30s --start-interval=1s CMD ["/usr/local/bin/soaig-control-plane", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/soaig-control-plane"]
