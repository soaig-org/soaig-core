# syntax=docker/dockerfile:1
# Load generator of the benchmark. Never published.
FROM openresty/openresty:noble@sha256:4692cf48bc500b67fc2bf7116b36999cda74d506ce1b61dfb00064fa54c7eb53
RUN apt-get update \
 && apt-get install -y --no-install-recommends wrk \
 && rm -rf /var/lib/apt/lists/*
COPY bench/wrk.c /tmp/wrk.c
# The OpenSSL of OpenResty: with the one of Ubuntu, wrk reaches its limit before a
# gateway of 4 CPUs in the test of TLS.
RUN openssl=/usr/local/openresty/openssl3 \
 && gcc -O2 -Wall -Wextra -shared -fPIC -I"$openssl/include" -o /usr/local/lib/wrk.so /tmp/wrk.c \
 && printf '#!/bin/sh\nLD_LIBRARY_PATH=%s/lib LD_PRELOAD=/usr/local/lib/wrk.so exec /usr/bin/wrk "$@"\n' "$openssl" > /usr/local/bin/wrk \
 && chmod 755 /usr/local/bin/wrk \
 && rm /tmp/wrk.c
