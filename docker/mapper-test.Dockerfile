# syntax=docker/dockerfile:1
# Tests of the engine of the plugin data-mapper. Never published.
# The same version as in gateway.Dockerfile.
FROM rust:1.98.1-alpine@sha256:7cc1c22d77d9432f7fe012a70e6d3e555af54c2a6832700ed7d553f1769ae89f
RUN apk add --no-cache build-base \
 && rustup component add clippy llvm-tools rustfmt \
 && cargo install --locked --version 0.9.4 cargo-llvm-cov
WORKDIR /src
COPY mapper ./
ENTRYPOINT ["sh", "test.sh"]
