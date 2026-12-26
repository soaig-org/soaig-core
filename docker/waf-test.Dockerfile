# syntax=docker/dockerfile:1
# Tests of the engine of the plugin waf. Never published.
FROM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS reference
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY waf waf
RUN waf/rules.sh /out/crs && go run ./waf/reference > /out/reference.jsonl

# The same version as in gateway.Dockerfile.
FROM rust:1.99-alpine@sha256:44819b27be4c97b0e4d7203bd2e02c4820f97700211b6a37fb4c246a2de59383
RUN apk add --no-cache build-base \
 && rustup component add clippy llvm-tools rustfmt \
 && cargo install --locked --version 0.9.4 cargo-llvm-cov
WORKDIR /src/waf
# A test reads the schema of the plugin.
COPY plugins/waf/schema.json /src/plugins/waf/
COPY waf ./
COPY --from=reference /out/ ./
ENTRYPOINT ["sh", "test.sh"]
