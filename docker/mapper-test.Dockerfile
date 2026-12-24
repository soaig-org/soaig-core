# syntax=docker/dockerfile:1
# Tests of the engine of the plugin data-mapper. Never published.
# The same version as in gateway.Dockerfile.
FROM rust:1.99-alpine@sha256:44819b27be4c97b0e4d7203bd2e02c4820f97700211b6a37fb4c246a2de59383
RUN apk add --no-cache build-base \
 && rustup component add clippy llvm-tools rustfmt \
 && cargo install --locked --version 0.9.4 cargo-llvm-cov
WORKDIR /src
COPY mapper ./
ENTRYPOINT ["sh", "test.sh"]
