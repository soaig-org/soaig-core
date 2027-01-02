# Development guide

How the code is organized, how to change it, and what a change must pass.

## A tour of the code

Soaig is two programs that share nothing but a document, the snapshot. Follow one request, then one change of configuration, and you have seen most of it.

### A request

1. [`dataplane/nginx/`](../dataplane/nginx) holds the nginx configuration. It calls one Lua function for each phase.
2. [`runtime.lua`](../dataplane/soaig/runtime.lua) holds these functions. `access` is the main one: it reads as the list of the steps below.
3. [`router.lua`](../dataplane/soaig/router.lua) finds the route.
4. [`plugins.lua`](../dataplane/soaig/plugins.lua) has prepared, for that route, the ordered list of plugins to run. Each lives in [`plugins/<name>/`](../plugins) and only sees [`init.lua`](../dataplane/soaig/init.lua), the SDK.
5. [`balancer.lua`](../dataplane/soaig/balancer.lua) chooses the target, with [`dns.lua`](../dataplane/soaig/dns.lua) and [`health.lua`](../dataplane/soaig/health.lua). [`sessions.lua`](../dataplane/soaig/sessions.lua) finds the one of a session, and [`load.lua`](../dataplane/soaig/load.lua) the least busy one.
6. [`activity.lua`](../dataplane/soaig/activity.lua) notes how the service answered and which consumer asked. The agent reports it, and [`adminapi/activity.go`](../controlplane/adminapi/activity.go) joins the reports of every gateway.

[`live.lua`](../dataplane/soaig/live.lua) captures the answered requests that somebody watches in the portal, and nothing the rest of the time. [`agent/app/live.go`](../agent/app/live.go) takes them every second, [`syncserver/live.go`](../controlplane/syncserver/live.go) tells the gateways what to capture, and [`adminapi/live.go`](../controlplane/adminapi/live.go) gives each person what they may see. [`store/live.go`](../controlplane/store/live.go) holds them for a few seconds, for all the instances of the control plane.

The image has the plugins that almost every API needs, in [`plugins/`](../plugins). The others are in [soaig-marketplace](https://github.com/soaig-org/soaig-marketplace) with their programs, their libraries and their tests. What several of them share stays here, in the SDK.

The plugins `jwt` and `oidc` check tokens with [`tokens.lua`](../dataplane/soaig/tokens.lua). [`documents.lua`](../dataplane/soaig/documents.lua) reads the keys of their provider, and keeps them. To sign people in, [`sessions.lua`](https://github.com/soaig-org/soaig-marketplace/blob/main/plugins/oidc/sessions.lua) puts everything in cookies that only the gateways can read.

The plugin `token-budget` counts tokens in [`counters.lua`](../dataplane/soaig/counters.lua). [`budgets.lua`](../dataplane/soaig/budgets.lua) reports them the same way, and [`adminapi/budgets.go`](../controlplane/adminapi/budgets.go) joins them.

The plugin `pricing` counts the calls that have a price in [`costs.lua`](../dataplane/soaig/costs.lua). Their history is kept: the agent sends the counts with [`costs.go`](../agent/app/costs.go), and [`store/costs.go`](../controlplane/store/costs.go) adds what is new to the month. The answer tells the gateway what is spent of the budgets, and [`cost_budgets.lua`](../dataplane/soaig/cost_budgets.lua) refuses the calls over them. [`consumption.lua`](../dataplane/soaig/consumption.lua) tells `pricing` and `token-budget` how many tokens a call to a model consumes, before and after it.

When `llm-proxy` names other providers, [`fallback.lua`](../dataplane/soaig/fallback.lua) sends the request to the next one after a failure, through two more locations of nginx.

The plugin `geoip` holds all its code: [`countries.lua`](https://github.com/soaig-org/soaig-marketplace/blob/main/plugins/geoip/countries.lua) finds the country of the client in a database that [`mmdb.lua`](https://github.com/soaig-org/soaig-marketplace/blob/main/plugins/geoip/mmdb.lua) reads, and that the package of the plugin brings. [`traffic.lua`](https://github.com/soaig-org/soaig-marketplace/blob/main/plugins/geoip/traffic.lua) counts the requests by country in [`memory.lua`](../dataplane/soaig/memory.lua), the plugin reports them, and [`adminapi/traffic.go`](../controlplane/adminapi/traffic.go) joins the counts for the map of the portal.

A gRPC call follows the same steps, then changes location in nginx: [`grpc.lua`](../dataplane/soaig/grpc.lua) holds what differs.

Apart from the requests, each worker measures how full it is, in [`saturation.lua`](../dataplane/soaig/saturation.lua).

The plugin `waf` gives the request to [`soaig-waf`](https://github.com/soaig-org/soaig-marketplace/tree/main/plugins/waf/source), a Rust process beside nginx, which runs the rules of OWASP. [`findings.lua`](../dataplane/soaig/findings.lua) keeps what it finds for a day, and [`adminapi/findings.go`](../controlplane/adminapi/findings.go) joins it for the portal. When `geoip` runs on the route too, both hold the country of the client.

The plugin `data-mapper` gives bodies to [`soaig-mapper`](https://github.com/soaig-org/soaig-marketplace/tree/main/plugins/data-mapper/source), other Rust processes beside nginx, which run filters of jq. [`held.lua`](../dataplane/soaig/held.lua) keeps an answer until the plugin has changed it. The control plane tries a filter with the program of the installed package, through [`internal/jq`](../internal/jq).

Both programs start with a file named `engine`, in the folder of the plugin. [`engines.lua`](../dataplane/soaig/engines.lua) tells which ones the configuration needs, and [`gateway-engines.sh`](../deploy/gateway-engines.sh) starts and stops them.

The plugin `compression` runs after all the others, on the parts of the answer that nginx sends. [`encoders.lua`](https://github.com/soaig-org/soaig-marketplace/blob/main/plugins/compression/encoders.lua) calls the libraries of gzip, Brotli and Zstandard. Its package brings these libraries, see [ADR 0079](adr/0079-compressed-answers.md). [`client_headers.lua`](../dataplane/soaig/client_headers.lua) remembers which encodings the client accepts, when another plugin hides them from the service.

The plugin `semantic-cache` calls two models itself, through `soaig.service.call`. [`conversation.lua`](https://github.com/soaig-org/soaig-marketplace/blob/main/plugins/semantic-cache/conversation.lua) finds the question of an agent in its requests, and [`questions.lua`](https://github.com/soaig-org/soaig-marketplace/blob/main/plugins/semantic-cache/questions.lua) the ones that are close.

The plugin `ban` counts these attacks by address, and the requests that `rate-limiting`, `connection-limiting` and `under-attack` refuse to one. [`bans.lua`](../dataplane/soaig/bans.lua) keeps the bans and shares them through [`redis.lua`](../dataplane/soaig/redis.lua), and [`adminapi/bans.go`](../controlplane/adminapi/bans.go) lists and lifts them.

An administrator installs a plugin of the [marketplace](https://github.com/soaig-org/soaig-marketplace) with [`adminapi/marketplace.go`](../controlplane/adminapi/marketplace.go). [`store/plugins.go`](../controlplane/store/plugins.go) keeps its package, [`agent/app/plugins.go`](../agent/app/plugins.go) puts it on the disk of each gateway, and [`plugins.lua`](../dataplane/soaig/plugins.lua) loads it. [`internal/marketplace`](../internal/marketplace) checks the signature on both sides. A plugin sent as a file follows the same path from [`adminapi/uploads.go`](../controlplane/adminapi/uploads.go), without a signature: see [ADR 0067](adr/0067-uploaded-plugins.md).

An administrator gives a certificate to a workspace with [`adminapi/certificates.go`](../controlplane/adminapi/certificates.go). [`store/certificates.go`](../controlplane/store/certificates.go) keeps it, with its private key encrypted by [`internal/keyring`](../internal/keyring). It never enters a snapshot: [`syncserver/certificates.go`](../controlplane/syncserver/certificates.go) sends it apart, and [`certificates.lua`](../dataplane/soaig/certificates.lua) chooses it during the handshake. [`mtls.lua`](../dataplane/soaig/mtls.lua) asks the clients for theirs, shows one to the services and checks theirs, with [`internal/config/mtls.go`](../internal/config/mtls.go) for the rules of the configuration. [`store/clientcertificates.go`](../controlplane/store/clientcertificates.go) and [`store/servercertificates.go`](../controlplane/store/servercertificates.go) hold the authorities that a workspace has for its clients and for its services, which sign with [`internal/certificates`](../internal/certificates). [`controlplane/acmeserver`](../controlplane/acmeserver) lets the servers ask for theirs with ACME, and [`store/renewals.go`](../controlplane/store/renewals.go) knows which ones may. [`controlplane/issuer`](../controlplane/issuer) obtains the automatic ones from an authority, and [`store/automatic.go`](../controlplane/store/automatic.go) tells it which hosts to look at.

[`adminapi/settings.go`](../controlplane/adminapi/settings.go) shows the active settings. [`internal/settings`](../internal/settings) lists those of the gateway, that the agent sends without the secrets, and [`app/settings.go`](../controlplane/app/settings.go) those of the control plane. [`settings.md`](settings.md) describes them all.

When an administrator opens the sign-up, [`adminapi/signup.go`](../controlplane/adminapi/signup.go) sends a link to those who ask for an account, and [`store/signup.go`](../controlplane/store/signup.go) creates the user and their workspace together. Those who come from the identity provider without any right go through [`store/external_signup.go`](../controlplane/store/external_signup.go).

The command `soaig-control-plane admin-link` writes the link of the first administrator, in [`app/adminlink.go`](../controlplane/app/adminlink.go). [`adminapi/adminlink.go`](../controlplane/adminapi/adminlink.go) receives its code, and [`store/adminlink.go`](../controlplane/store/adminlink.go) keeps its hash.

When an administrator requires a second factor, [`adminapi/secondfactor.go`](../controlplane/adminapi/secondfactor.go) answers a right password with a challenge, and chooses between an application and an email. [`store/challenges.go`](../controlplane/store/challenges.go) checks the code and opens the session, in one transaction, and [`controlplane/totp`](../controlplane/totp) computes the codes of the applications.

With `SOAIG_MONITORING=on`, [`controlplane/monitoring`](../controlplane/monitoring) reads all these reports every 10 seconds, and its [rules](../controlplane/monitoring/rules.go) find the problems. [`adminapi/observer.go`](../controlplane/adminapi/observer.go) gives it what it sees, and [`store/problems.go`](../controlplane/store/problems.go) keeps when each problem began and ended. [`controlplane/mcp`](../controlplane/mcp) is the protocol that the agents speak, and [`adminapi/agent.go`](../controlplane/adminapi/agent.go) the tools that they find there. [`controlplane/alerts`](../controlplane/alerts) sends the same problems by email, and [`controlplane/status`](../controlplane/status) turns them into the public status pages. A tool never repeats a text that a client of the gateways can choose.

### A change of configuration

1. [`controlplane/adminapi`](../controlplane/adminapi) receives it, and checks in [`access.go`](../controlplane/adminapi/access.go) that the caller may do it. The contract is [`api/openapi.yaml`](../api/openapi.yaml).
2. [`controlplane/store`](../controlplane/store) opens a transaction, applies the change and records its author in the audit log.
3. [`internal/config`](../internal/config) checks the result and compiles it into a snapshot. An error cancels the transaction. So does a route on a host that its workspace may not serve, see [`hosts.go`](../internal/config/hosts.go). [`provided.go`](../internal/config/provided.go) adds the services and the routes that the plugins bring.
4. [`controlplane/syncserver`](../controlplane/syncserver) sends the signed snapshot to every gateway.
5. [`agent/app`](../agent/app) checks the signature, writes the file and asks the gateway to load it.
6. [`config.lua`](../dataplane/soaig/config.lua) and [`snapshot.lua`](../dataplane/soaig/snapshot.lua) turn the file into tables, then swap them in every worker.

Steps 4 and 5 are a protocol of their own, described in [`protocol.md`](protocol.md).

The admin portal is a client of the Admin API like any other. Its code is in [soaig-portal](https://github.com/soaig-org/soaig-portal). The image of the control plane builds it from the commit named in [`control-plane.Dockerfile`](../docker/control-plane.Dockerfile), and [`controlplane/portal`](../controlplane/portal) serves its files. To use a newer portal, change this commit.

[`ingress`](../ingress) is the controller of the Ingress objects of Kubernetes and of its Gateway API, started by `soaigctl ingress`. [`translate.go`](../ingress/translate.go) turns them into services and routes, with [`gateways.go`](../ingress/gateways.go) and [`httproutes.go`](../ingress/httproutes.go) for the Gateway API. [`controller.go`](../ingress/controller.go) gives them to the Admin API, with their certificates, and [`status.go`](../ingress/status.go) tells people what became of their objects. [`internal/kubernetes`](../internal/kubernetes) reads the cluster, and [`adminapi/controllers.go`](../controlplane/adminapi/controllers.go) recognizes the controller.

[`cli/app`](../cli/app) is `soaigctl`, and [`cmd/`](../cmd) only holds the entry points. The reasons behind this design are in the [architecture decisions](adr/README.md).

## Set up

Docker is enough to run and test everything with `./start.sh`. To check a change before each commit and each push, install [Go](https://go.dev/dl/), [golangci-lint](https://golangci-lint.run/docs/welcome/install/), and optionally `luacheck` and `shellcheck`, then:

```bash
go install github.com/evilmartians/lefthook/v2@v2.3.3
go install github.com/zricethezav/gitleaks/v8@v8.30.1
lefthook install
```

A commit is checked for secrets, format and message, a push for everything that needs no Docker.

### Keep the data of PostgreSQL 17

The development stack uses PostgreSQL 19, which cannot read the data of version 17: it stops with an error on a database made before. `./start.sh reset` starts again without any data. To keep yours, copy it to the new version:

```bash
./start.sh stop
docker run --detach --name soaig-former --volume soaig_postgres:/var/lib/postgresql/data postgres:17-alpine
until docker exec soaig-former pg_isready --username soaig; do sleep 1; done
docker exec soaig-former pg_dump --username soaig soaig > soaig.sql
```

Check that `soaig.sql` holds your data, because the next command deletes the former database:

```bash
docker rm --force soaig-former && docker volume rm soaig_postgres
docker compose --env-file deploy/dev/.env --file deploy/docker-compose.dev.yml up --detach --wait postgres
docker exec --interactive soaig-postgres-1 psql --quiet --username soaig < soaig.sql
./start.sh
```

## Test

| Command | What it checks | Needs |
| --- | --- | --- |
| `go test ./...` | Go code. Tests that need PostgreSQL are skipped | Go |
| `go test ./internal/config -fuzz FuzzParseFile -fuzztime 5m` | Reads configuration files made at random. Without `-fuzz`, only the examples run | Go |
| `./start.sh test go` | Go code, with PostgreSQL and the coverage | Docker |
| `./start.sh test lua` | Lua linter, unit tests and coverage | Docker |
| `./start.sh test stack` | The whole product, then with parts of it broken | Docker |
| `tests/image-size.sh` | That no image of a registry is larger than its limit, with the names of the two images. The CI runs it | Docker, jq |
| `tests/sbom.sh` | That the SBOM of the images names what a scanner does not see by itself, with the names of the two images. The CI runs it | Docker, jq |
| `./start.sh test endurance 600` | 10 minutes of load while the configuration changes | Docker |
| `./start.sh test chaos` | Two gateways, while everything breaks at random. About 10 minutes | Docker |

A test sits next to what it tests: `x_test.go` for Go and `spec/` for Lua. CI refuses a coverage under 97% for Go and 99% for Lua. A line that is hard to cover is often a sign that a function does too much.

### Chaos

`./start.sh test chaos` runs two gateways and sends them seven kinds of requests. The gateways reach the control plane, Valkey, the services and the receiver of the logs through the container of the test, which slows, cuts or loses what passes. It also crashes and freezes the containers and the processes of the gateways, fills their disk and floods them. One to three faults happen at once.

The test fails when:

- a client gets an error that the faults of the moment do not explain. [`faults_test.go`](../tests/chaos/faults_test.go) says which ones each fault may cause: most of them, none;
- a client gets what is never acceptable: a request without key that passes, an attack that reaches the service, a hidden field, an answer that was cut and looks complete, a write sent twice;
- 45 seconds after the repair, a request still fails or a gateway does not have the last configuration;
- a gateway takes more than 768 MB, or its log shows an error of the code.

The log begins with a seed. `./start.sh test chaos 1 <seed>` plays the same faults again, in the same order and with the same delays. `SOAIG_CHAOS_ONLY=engine` keeps the faults with this word in their name, to look for the cause of a failure.

## Write

- A function does one thing, at one level of detail. The linters set the limits: complexity, length, nesting, number of arguments.
- A file has one subject, and its first lines say which.
- A name says what a thing is, so that a comment only has to say why.
- An error says what failed and with which value, and is handled once.
- On the path of a request, nothing blocks and nothing is computed that could have been prepared when the configuration was loaded.
- A task of the control plane that runs beside the requests starts in a `guard.Group`: its panic does not stop the others, and the control plane waits for its end.
- A new dependency is a last resort.

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/): `fix: reject keys that have expired`, 72 characters at most. The types are feat, fix, docs, test, refactor, perf, build, ci and chore.

Each branch belongs to an issue of the repository, and is named after its type and its number: `fix/123-expired-keys`. The pull request says `Closes #123`.

## Common changes

**Add a field to an entity.** Add it to its schema in [`api/schemas`](../api/schemas) and to its description in [`api/openapi.yaml`](../api/openapi.yaml), then carry it to the snapshot in [`compile.go`](../internal/config/compile.go), and use it in the gateway. A field for people only, such as `notes`, stops before the snapshot. A test fails when the two contracts disagree.

**Add an official plugin.** Its place is [soaig-marketplace](https://github.com/soaig-org/soaig-marketplace), see [ADR 0081](adr/0081-minimal-core.md). When it needs something new from the SDK, that comes here first. To test what the core does with a plugin that names services, has paths or has a price, use the stand-ins of [`internal/testplugins`](../internal/testplugins). [`tests/plugins/inspector`](../tests/plugins/inspector) stands in for the plugins that have a program.

**Add a plugin to the image.** This needs a new decision record. Create `plugins/<name>/` with `README.md`, `plugin.yaml`, `schema.json`, `logo.svg`, `handler.lua` and `spec/`, list `grpc` in its `protocols` if it never needs a body, and mark with `"x-soaig-entity": "service"` a field that names a service. Then add its name to `BUNDLED` in [`runtime.lua`](../dataplane/soaig/runtime.lua). The [`acl`](../plugins/acl) plugin is a short example.

**Present a plugin.** The portal shows what the folder of the plugin holds, see [ADR 0088](adr/0088-presentation-of-plugins.md): in `plugin.yaml`, a `summary` of one line, a `description` of 1000 characters at most that says for whom it is and what to know before turning it on, `issues`, the address where to report a problem, and `source`, the address of its code. The catalog of the marketplace already knows the code of its plugins: `source` is for the others. `logo.svg` is a drawing on a grid of 24 that reads well on a light and on a dark background, without a text nor a file from elsewhere, in 16 KiB at most. The portal holds the French of the official plugins.

**Add an option to a plugin.** Give it a description, which the portal and the documentation show, with the names of values and of other options between backticks: a test fails without one. Give it a safe default when there is one. Name it like the ones of the other plugins:

| Option | Name |
| --- | --- |
| Name of a header or of a query parameter | `header_name`, `query_name`, or `header_names` and `query_names` for a list. `headers` holds headers with their values |
| Duration | Seconds, or milliseconds for a `timeout` and a `delay`. The description says which |
| Size | Bytes, with a name that starts with `max_` |
| Who may pass | `allow` and `deny`, and `deny` wins |
| Password, key or token | `secret`, the name of a file in `SOAIG_SECRETS_DIR` |
| Counters or answers in common between gateways | `shared` |
| Share of the requests, from 0 to 1 | `sampling_ratio` |

When the values of an option do not speak for themselves, `x-soaig-choices` gives each one a `label` in plain words, and the portal shows them as a list. A choice with a `name` can be followed by one, as in `ARGS:page`.

Once a version of Soaig has an option, its name and its values stay: a saved configuration must still be accepted. To give one up, set `deprecated` in its schema, start its description with what replaces it, and remove it in the next major version.

**Let a plugin work apart from the requests.** Give its handler `init(folder)` to read a file before it serves, `every_second()` to work in each worker, and `report()` to tell the control plane. Counts that the workers share go in `soaig.memory("my-plugin")`. The plugin `geoip` uses the four, see [ADR 0054](adr/0054-geoip-outside-the-core.md).

**Send what happened to another product.** `soaig.receiver` sends entries in batches, in the format and with the token that the product expects. The plugin [`http-log`](../plugins/http-log) uses it. A product that wants another envelope is a new format in [`receiver.lua`](../dataplane/soaig/receiver.lua), not a plugin, see [ADR 0056](adr/0056-formats-of-receivers.md).

**Give a program to a plugin.** Add an executable file `engine` to its folder, which answers on the Unix socket that it receives. Call `soaig.start_engine(_M)` in `prepare`: it returns this socket. [ADR 0051](adr/0051-programs-of-plugins.md) says how packages hold it.

**Give paths to a plugin.** Add `paths` to its `scopes`, then to `plugin.yaml` the `services` that it knows and the `guard` that protects its paths. `x-soaig-scopes` in `schema.json` keeps an option for some scopes. A plugin that reads secrets returns their names from a function `secrets(config)`, so that the portal can say which ones are missing. One that reads or writes a secret in a header or in the query calls `soaig.request.mark_secret`, so that no log shows it. [`llm-proxy`](https://github.com/soaig-org/soaig-marketplace/tree/main/plugins/llm-proxy) does all of this, and [ADR 0034](adr/0034-plugins-with-their-own-paths.md) says why.

**Change an official plugin.** Each one has its own version, in `plugin.yaml` and in `handler.lua`, that the portal shows. When a plugin changes for the first time since the last version of Soaig, raise its number: the second for a feature, the third for the rest. A new plugin starts at 0.1.0.

**Change the database.** Add a file with the next number to the [migrations](../controlplane/store/migrations). A published migration never changes. The previous version runs beside the new one during a deployment: a migration adds, it does not remove or rename what that version uses.

**Publish a version.** Start the workflow [`chaos.yml`](../.github/workflows/chaos.yml) on `main`, and fix what it finds. Write the number of the version in [`init.lua`](../dataplane/soaig/init.lua), [`openapi.yaml`](../api/openapi.yaml), [`version.go`](../internal/version.go) and the [Dockerfiles](../docker), and merge. Then create a release with the tag `vX.Y.Z` on GitHub: [`release.yml`](../.github/workflows/release.yml) runs every test and the chaos again, publishes the very images that passed them on the registry of GitHub, for amd64 and arm64, signs them, and attaches `soaigctl` and the SBOM of each image. Every day, [`published-images.yml`](../.github/workflows/published-images.yml) scans the last version: when it opens an issue, fix the cause and publish a new version. The [public demonstration](https://demo.soaig.org/) then follows from [soaig-demo](https://github.com/soaig-org/soaig-demo).
