# syntax=docker/dockerfile:1
# Tests of the engine of the plugin data-mapper. Never published.
# The same version as in gateway.Dockerfile.
FROM rust:1.97-alpine@sha256:3c38f3f82c2f3d73da3b38e18d279393a04cb43ddded0e35088a8c3324d40900
RUN apk add --no-cache build-base \
 && rustup component add clippy llvm-tools rustfmt \
 && cargo install --locked --version 0.9.4 cargo-llvm-cov
WORKDIR /src
COPY mapper ./
ENTRYPOINT ["sh", "test.sh"]
