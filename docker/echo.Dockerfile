# syntax=docker/dockerfile:1
# Upstream for development and tests. Never published.
FROM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY go.mod ./
COPY cmd/echo cmd/echo
RUN CGO_ENABLED=0 go build -o /out/echo ./cmd/echo

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/echo /usr/local/bin/
ENTRYPOINT ["/usr/local/bin/echo"]
