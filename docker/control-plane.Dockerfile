# syntax=docker/dockerfile:1
# Control plane: a static binary in an image without shell.

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

# The admin portal, pinned by commit: https://github.com/soaig-org/soaig-portal
FROM --platform=$BUILDPLATFORM node:24-alpine@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f AS portal
WORKDIR /portal
ADD https://github.com/soaig-org/soaig-portal.git#f7991d0832beeff6a86fd822740f6b2a1848237b .
RUN npm ci --ignore-scripts --no-audit --no-fund && npm run build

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
ARG TARGETOS TARGETARCH VERSION=0.3.0-dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X github.com/soaig-org/soaig-core/internal.Version=$VERSION" \
      -o /out/ ./cmd/soaig-control-plane

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/soaig-control-plane /usr/local/bin/
COPY --from=portal /portal/dist /usr/share/soaig/portal
EXPOSE 8001 8005
HEALTHCHECK --interval=10s --timeout=5s --start-period=30s --start-interval=1s CMD ["/usr/local/bin/soaig-control-plane", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/soaig-control-plane"]
