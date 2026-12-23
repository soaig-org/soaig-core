#!/bin/sh
# Fills the new control plane, and writes the directive of nginx that signs every
# visitor in as "demo", who can only read.
set -eu

api=127.0.0.1:8001
here=$(dirname "$0")

# post PATH TOKEN DOCUMENT
post() {
  wget -qO- --header "Authorization: Bearer $2" --header "Content-Type: application/json" --post-data "$3" "http://$api$1"
}

token_of() { sed -n 's/.*"token":"\([^"]*\)".*/\1/p'; }

post /v1/workspaces "$SOAIG_ADMIN_TOKEN" '{"name":"assistant"}' > /dev/null
for file in bookshop assistant; do
  SOAIG_ADMIN_URL=http://$api soaigctl apply "$here/$file.yaml" > /dev/null
done

password=$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')
post /v1/users "$SOAIG_ADMIN_TOKEN" "{\"name\":\"demo\",\"password\":\"$password\",\"roles\":{\"*\":\"viewer\"}}" > /dev/null
session=$(post /v1/session "" "{\"name\":\"demo\",\"password\":\"$password\"}" | token_of)
# A session ends after 12 hours, a token after a year.
expires=$(date -u -d "@$(($(date +%s) + 31536000))" +%Y-%m-%dT%H:%M:%SZ)
token=$(post /v1/me/tokens "$session" "{\"name\":\"visitors\",\"expires_at\":\"$expires\"}" | token_of)
[ -n "$token" ]
echo "proxy_set_header Authorization \"Bearer $token\";"
