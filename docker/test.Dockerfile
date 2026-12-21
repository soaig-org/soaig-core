# syntax=docker/dockerfile:1
# Tools for the Lua linter and unit tests. Never published.
FROM openresty/openresty:noble@sha256:4692cf48bc500b67fc2bf7116b36999cda74d506ce1b61dfb00064fa54c7eb53
RUN apt-get update \
 && apt-get install -y --no-install-recommends lua-busted lua-check \
 && rm -rf /var/lib/apt/lists/*
# LuaCov 0.16.0 is not packaged by this distribution.
ADD https://github.com/lunarmodules/luacov.git#2634de4f4ad366ebd266d884eecd01c3ccc61ec8 /opt/luacov
# The same version as in gateway.Dockerfile.
ADD https://github.com/ledgetech/lua-resty-http.git#03995ff9a08194d48d446ed2fa099cd6de38fbef /opt/lua-resty-http
RUN cp -r /opt/lua-resty-http/lib/resty /usr/local/openresty/site/lualib/
WORKDIR /src
ENTRYPOINT ["sh", "dataplane/spec/run.sh"]
