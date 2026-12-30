# syntax=docker/dockerfile:1
# Load generator of tests/endurance.sh. Never published.
FROM openresty/openresty:noble@sha256:4692cf48bc500b67fc2bf7116b36999cda74d506ce1b61dfb00064fa54c7eb53
RUN apt-get update \
 && apt-get install -y --no-install-recommends wrk \
 && rm -rf /var/lib/apt/lists/*
COPY tests/load.c /tmp/load.c
RUN gcc -O2 -Wall -Wextra -shared -fPIC -o /usr/local/lib/load.so /tmp/load.c \
 && rm /tmp/load.c
ENV LD_PRELOAD=/usr/local/lib/load.so
