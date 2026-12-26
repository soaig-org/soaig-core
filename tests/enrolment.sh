# shellcheck shell=sh
# Runs a gateway that only has a join token, then removes it. Sourced by "./start.sh test",
# after tests/clusters.sh, which defines wait_for and serves.

fleet() { admin_call GET /v1/data-planes; }

SOAIG_JOIN_TOKEN=$(soaigctl join-token edge)
export SOAIG_JOIN_TOKEN
clustered=$(compose run --detach --no-deps -e SOAIG_JOIN_TOKEN -e SOAIG_SNAPSHOT=/tmp/snapshot.json \
  -e SOAIG_TLS_DIR=/nowhere gateway)
wait_for "a gateway joins with a token" 'fleet | grep -q "\"name\":\"edge\""'
wait_for "it receives the configuration" 'in_cluster grep -q orders /tmp/snapshot.json 2> /dev/null'

second=$(compose run --detach --no-deps -e SOAIG_JOIN_TOKEN -e SOAIG_SNAPSHOT=/tmp/snapshot.json -e SOAIG_TLS_DIR=/nowhere gateway)
# shellcheck disable=SC2016 # wait_for evaluates it.
wait_for "the token does not work twice" 'docker logs "$second" 2>&1 | grep -q "the join token is unknown, used or expired"'
docker rm --force "$second" > /dev/null
unset SOAIG_JOIN_TOKEN

soaigctl remove-gateway edge > /dev/null
# shellcheck disable=SC2016 # wait_for evaluates it.
wait_for "a removed gateway is cut off" 'docker logs "$clustered" 2>&1 | grep -q "the certificate is revoked"'
! fleet | grep -q '"name":"edge"' || failed "a removed gateway is still listed"
echo "ok: a removed gateway is not listed any more"
docker rm --force "$clustered" > /dev/null
