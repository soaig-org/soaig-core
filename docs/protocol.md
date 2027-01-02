# Protocol between the gateway and the control plane

How a gateway receives its configuration and reports its state. The contract is [`sync.proto`](../api/proto/soaig/sync/v1/sync.proto). This page says what the messages mean, and what each side does when something fails. The reasons are in the decisions [0002](adr/0002-agent-and-snapshots.md), [0007](adr/0007-pods-identified-by-kubernetes.md), [0009](adr/0009-clusters.md), [0023](adr/0023-revoked-certificates.md), [0037](adr/0037-costs.md), [0046](adr/0046-installed-plugins.md), [0050](adr/0050-cost-budgets.md), [0052](adr/0052-certificates-of-workspaces.md), [0053](adr/0053-automatic-certificates.md), [0057](adr/0057-active-settings.md), [0062](adr/0062-certificate-renewal.md), [0069](adr/0069-gateways-join-with-a-token.md), [0071](adr/0071-signing-key-rotation.md), [0072](adr/0072-mutual-tls.md), [0075](adr/0075-revoked-clients.md) and [0091](adr/0091-certificates-of-services.md).

## Who talks to whom

`soaig-agent` runs beside nginx, in the container of the gateway. It opens the connection, to port 8005 of the control plane. The control plane never calls a gateway.

```mermaid
sequenceDiagram
    participant G as nginx
    participant A as soaig-agent
    participant C as Control plane
    A->>C: TLS 1.3, certificate or token of the pod
    A->>G: GET /status
    A->>C: Hello (version on disk, cluster, identifier)
    C->>A: Headers: accepted
    C->>A: SigningKeys
    C->>A: Snapshot, if the version differs
    C->>A: Certificates
    A->>A: Check the signature
    A->>C: GetPackage, for each plugin that is not on the disk
    A->>A: Check the package, replace the file
    A->>G: POST /reload
    G->>A: Every worker runs it
    A->>C: Ack
    loop Every SOAIG_REPORT_PERIOD
        A->>C: Report
    end
    C->>A: Snapshot, after each change that concerns the gateways
```

Between the agent and nginx, everything goes through a file and a Unix socket private to the container.

## Identity

The control plane learns who the gateway is from the connection, never from a message.

| Proof | Name of the gateway | Receives |
| --- | --- | --- |
| Certificate with a common name | The common name | Everything |
| Certificate whose organizational unit is `cluster` | `<common name>.<instance_id>` | The workspaces of the cluster |
| Token of a Kubernetes pod | `<namespace>.<pod>` | The workspaces of the cluster that lists its service account, or everything if it is in `SOAIG_KUBERNETES_SERVICE_ACCOUNTS` |

A certificate wins over a token. Give each gateway its own certificate, or use a cluster: two gateways with the same common name are accepted, and the control plane shows them as one.

`Hello.cluster` is a claim. It must be equal to what the connection proves, or the stream ends with `PERMISSION_DENIED`.

The control plane reads its list of revoked certificates, `crl.pem`, and the gateways that an administrator removed, every 10 seconds, and checks the certificate of each open connection as often. A revoked or expired certificate ends the stream with `UNAUTHENTICATED`, and the connection is closed so that the agent comes back with the certificate that its folder holds by then. The token of a pod is only checked when the stream opens.

## Messages

From the agent:

| Message | When | Content |
| --- | --- | --- |
| `Hello` | First, once | Version of the agent, version of the snapshot that runs, cluster, identifier of the instance, active settings, time between two reports |
| `Report` | At the start, then every `SOAIG_REPORT_PERIOD`, 5 seconds by default | Version that every worker runs, the status of the gateway, when the certificate of the agent starts and expires, and when the one that it replaced expires |
| `Ack` | After each attempt to apply a snapshot, and when the certificates or the signing keys fail or work again | The version, and an error if it does not run or if they are not saved |
| `LiveRequests` | Every second, while somebody watches the requests and some were captured | See [Live requests](#live-requests) |

`Hello.snapshot_version` is 0 when the gateway has no configuration, does not answer, or holds the one of another cluster. The agent sends no `Report` while nginx does not answer: the control plane then shows the gateway as offline, as described below.

`Hello.report_period` is the `SOAIG_REPORT_PERIOD` of the gateway. A gateway is offline when it missed three reports, and never before 30 seconds: that leaves the agents the time to come back when the control plane restarts. The control plane counts 10 seconds for an older agent, which does not send this field, and brings any value back between 1 second and 1 minute. An older control plane ignores the field: it shows a gateway as offline after 30 seconds, whatever its period.

`Hello.settings` is a JSON list of what the gateway read from its `SOAIG_` variables, for the administrators. The agent leaves the secrets out before it sends them. The control plane only shows this list, and accepts a gateway whose list it cannot read.

`Report.certificate_starts_at` and `Report.certificate_expires_at` are about the certificate on the disk of the agent, which may be newer than the one of the connection. The control plane only uses it to warn in time: the connection itself still ends with its own certificate. `Report.replaced_certificate_expires_at` is about the one of `SOAIG_TLS_DIR`, once the agent uses a certificate that it renewed: when it is over, the control plane warns that the gateway could not connect again without its folder.

From the control plane:

| Message | When | Content |
| --- | --- | --- |
| `SigningKeys` | First, once for each connection | Public keys in PEM, and a signature of this list by each of them |
| `Snapshot` | When its version is not the one that the agent has | Version, JSON document, signature of the document |
| `Certificates` | Once for each connection, then when they change | JSON list, signature |

Versions increase, but they are compared for equality only: after the restoration of a backup, a gateway goes back to the version of the database. An agent therefore accepts an older snapshot, if it is signed.

A gateway that is slow does not receive the versions in between, only the latest.

The agent writes a new snapshot in `snapshot.json.next`, beside the active one, then asks for the reload. The gateway checks it, and only then renames it to `snapshot.json`. A gateway that stops at any time, even during a refusal, starts again with the last configuration that it accepted.

## Signing keys

The first key of `signing.key` signs the snapshots and the certificates. `SigningKeys` holds the public part of every key of this file.

- A key is ECDSA on the curve P-384, with SHA-384 and a signature in DER, as every new one. Or it is Ed25519, as the ones that the versions before 0.13.0 made.
- Each signature covers `soaig signing keys`, a line feed, then the list. The agent accepts the list if a key that it trusts made one of them. The list then replaces the keys that it trusts.
- The control plane always sends it, before everything else: a gateway that was away when the key changed learns the new one before it receives what this key signed.
- The agent writes the list in `signing.pub`, beside the snapshot. If `SOAIG_TLS_DIR` also holds a `signing.pub`, the agent copies it to `signing-replaced.pub`. When these two differ, the administrator gave another file since, and this file wins.
- A list that is refused changes nothing. The agent sends an `Ack` with an error.
- As for a snapshot, nothing tells that a list is an old one. A key that the gateway still trusts must have signed it.

## Certificates

The certificates of the workspaces are not in the snapshot, which the database keeps in clear. `Certificates.body` is a JSON document that replaces the previous one: `{"certificates": [{"hosts": [...], "chain": "PEM", "key": "PEM"}], "challenges": {"host": "thumbprint"}, "clients": [{"workspace": "...", "name": "...", "chain": "PEM", "key": "PEM"}]}`, the certificate that lasts the longest first.

- The control plane always sends it after `Hello`, even empty, because nothing tells what the gateway has. A gateway of a cluster only receives the certificates of its workspaces.
- The signature covers `soaig certificates`, a line feed, then the body, so that a snapshot can never pass for a list.
- The agent checks the signature and replaces `certificates.json`, beside the snapshot. The gateway reads this file every 10 seconds.
- `challenges` names the hosts whose certificates come from an authority, with the thumbprint of the account of the control plane. The gateway answers `<token>.<thumbprint>` to `/.well-known/acme-challenge/<token>` for them, before any plugin. The field is missing when there are none.
- `clients` holds the certificates that the gateway shows to services, see [0072](adr/0072-mutual-tls.md). The field is missing when there are none.
- When a private key cannot be decrypted, the control plane sends nothing: the gateways keep the list that they have.

## Live requests

The portal shows the requests as they arrive, see [0100](adr/0100-live-requests.md). A gateway captures them only while somebody watches. `Watches.body` is a JSON list that replaces the previous one: `[{"id": "...", "workspaces": {"shop": true}, "service": "...", "route": "..."}]`. It is empty when nobody watches.

- Without `workspaces`, a watch takes every request, even those that no route accepts. `service` and `route` are optional names.
- A gateway of a cluster only receives the watches on its workspaces, and only learns the names of these ones.
- The list is not signed: it changes nothing in the configuration, and what it asks for goes back on the same connection.
- The agent gives the list to nginx every second and sends what was captured in `LiveRequests.body`: `{"requests": [...], "skipped": {"<id>": 12}}`. A gateway captures 50 requests each second for each watch at most. `skipped` counts the others.
- nginx forgets the watches after 5 seconds without the agent, and the agent when its connection ends.
- The control plane keeps the requests for 10 seconds, for all its instances. Nothing answers this message: what is lost is not sent again.
- A gateway older than 0.14.0 ignores `Watches`, and its requests never show.

## Joining

A gateway without certificate that has a token sends `Join`, before anything else. It is the only call that needs no identity.

- The token is `soaig_join_` and, in base64 for URLs, the public key of the authority (a point of P-384 on 97 bytes, or of P-256 on 65 bytes for an authority that a version before 0.13.0 created) then 32 random bytes. The agent accepts the certificate of the control plane if this key signed it, for the name `soaig-control-plane`. It never sends the token to another server.
- `request` is a certificate request (PKCS #10). Only its key counts. The name comes from the token: the one of the gateway, the one of the cluster, or `gateway-` and the beginning of the fingerprint of the key for the token of a file.
- The agent checks the answer, then writes `signing.pub`, `gateway-ca.pem` and `gateway.pem` beside the snapshot. From then on, it checks the name `soaig-control-plane` at each connection, whatever the address is.
- `UNAUTHENTICATED` means that the token is unknown, used or expired. The agent tries again, after a delay that grows to 10 seconds. It reads `SOAIG_JOIN_TOKEN_FILE` each time.
- When `SOAIG_TLS_DIR` holds a `ca.crt`, or while the certificate that it obtained is valid, the agent ignores the token.
- A control plane without the name `soaig-control-plane` in its `tls.crt` signs itself another certificate, in memory, if it has `ca.key`.

## Renewal

A gateway with a certificate asks for the next one with `RenewCertificate`, a request with an answer, on the same connection. It looks at the age of its certificate when it connects, then every hour, and asks once half of the life is over.

- `request` is a certificate request (PKCS #10) with a key that the agent has just drawn. The name, the cluster and the lifetime are the ones of the certificate of the connection.
- The answer holds the certificate and the one of the authority. The agent checks that they fit its key, its name and the key of the authority that it knows, then writes `gateway-ca.pem` and `gateway.pem`, beside the snapshot. `gateway.pem` also holds the private key.
- At each connection, the agent uses the most recent certificate between this one and the one of `SOAIG_TLS_DIR`, if both have the same name.
- A renewed certificate has the address `soaig-origin:<serial number>` of the first certificate of its line. The control plane refuses it when that one is revoked.
- `FAILED_PRECONDITION` means that the control plane has no `ca.key`, `UNIMPLEMENTED` that it is older. The agent says nothing and asks again an hour later.

## Costs

The calls and the tokens that the plugin `pricing` counts take another way, `ReportCosts`: a request with an answer, on the same connection. The control plane adds them to a history, so the agent must know what was saved. A gateway without this plugin never sends one. The decision [0064](adr/0064-prices-of-tokens.md) says why it counts tokens.

| Field | Content |
| --- | --- |
| `cluster`, `instance_id` | The same as in `Hello`, with the same checks |
| `run` | Random name of one start of the gateway |
| `sequence` | Grows with each new count of this run |
| `items` | JSON list: calls since the start of the gateway, by month, consumer, route and price. The tokens of the models have items of their own, with `provider`, `model`, `token_type`, the price of a million and `tokens` in place of `calls` |
| `budgets` | True when a budget may stop the calls of this gateway: the answer must tell what is spent |

- The agent asks nginx for new counts as often as it reports, with `GET /costs`. The answer is empty when the control plane has them all.
- The items are totals, not differences. The control plane remembers the last ones of each run and adds the difference. A report that is lost, sent twice or late changes nothing.
- When nginx stops, it writes its last totals in `costs-<run>.json`, beside the snapshot, and waits for 3 seconds at most. The agent looks for this file four times a second, sends it and removes it. If the control plane is away, the file waits for the next start of the gateway: keep its folder on a volume.
- A gateway that is killed loses the calls that it had not reported.
- The control plane leaves out the months before the last one, and what a cluster says of a workspace that it does not serve.
- With `budgets`, the answer holds JSON: the current month, and what every gateway spent of each budget of the cluster, this report included. When each consumer has its own budget, its name follows the identifier: `<id>/<consumer>`. The agent gives it to nginx, with `POST /cost-budgets`. Such a gateway always reports, with the sequence 0 and no item when nothing is new, and once more as soon as it has a new configuration.
- An older control plane leaves `budgets` out: each gateway then only counts its own calls.
- An older control plane answers `UNIMPLEMENTED`. The agent tries again, so an update within the month loses nothing.

## Installed plugins

A snapshot lists the plugins that an administrator installed, with their version and the SHA-256 of their package for each platform. The agent downloads the missing ones with `GetPackage`, a request with an answer, on the same connection.

- The agent checks the signature of the marketplace, with the key of Soaig or those of `SOAIG_MARKETPLACE_KEYS`. The signature of the snapshot is not enough: the control plane chooses the plugins, but cannot write one.
- Each version has its own folder, `plugins/<name>-<version>`, beside the snapshot. The snapshot is written once every plugin is there.
- The gateway loads the plugins with the snapshot, in each worker, without restarting nginx. A plugin that cannot be loaded refuses the snapshot, and the previous version keeps running.
- Once the snapshot runs, the agent removes the versions that it does not need. A gateway that restarts finds its plugins on the disk: keep its folder on a volume.
- `NOT_FOUND` means that another version was just installed: its snapshot follows.
- An administrator may also send a plugin as a file. Nobody signed it: the snapshot holds the hash of its archive in `uploaded`, and the agent only installs it when `SOAIG_PLUGINS` has `uploaded`. Otherwise, the gateway refuses the snapshot. Only the gateways that serve a route with this plugin find it in their snapshot. Its folder is `plugins/<name>-<version>@<hash>`, because the file may change without a new version.

## When something fails

| Failure | What happens |
| --- | --- |
| The control plane or its database stops | The gateway serves its last configuration, and can restart with it. The agent reconnects after a random delay that grows to 10 seconds |
| The signature is wrong, or the gateway does not trust its key | `Ack` with an error. The file is not touched |
| A plugin cannot be downloaded, or its signature is wrong | `Ack` with an error. The file is not touched, and the agent tries again every 10 seconds |
| The gateway refuses the snapshot | `Ack` with an error, and `snapshot.json` is not touched. The next publication or connection brings another snapshot |
| The disk is full, nginx does not answer, or some workers are late | `Ack` with an error. The agent tries the same snapshot every 10 seconds, until it works or a newer one arrives |
| The certificates cannot be saved | `Ack` with an error. The gateway keeps the previous ones, and the agent tries again every 10 seconds |
| A notification of the database is lost | Each instance of the control plane reads the latest version every 30 seconds |
| The network drops without closing the connection | Both sides send a keepalive after 20 seconds of silence, and give up 10 seconds later |

Codes that end a stream:

| Code | Meaning |
| --- | --- |
| `UNAUTHENTICATED` | No valid identity, or a certificate that is revoked or expired |
| `PERMISSION_DENIED` | The gateway names a cluster that is not its own |
| `INVALID_ARGUMENT` | The first message is not `Hello`, or the gateway of a cluster has no valid identifier |
| `UNAVAILABLE` | The control plane cannot read or record the clusters yet |
| `ABORTED` | The cluster of the pod changed: it must connect again |

The agent treats them all the same way: it keeps the configuration and tries again.

## The snapshot

A JSON document that holds the whole configuration, with every reference resolved. [`snapshot.go`](../internal/config/snapshot.go) defines it, and [`snapshot.lua`](../dataplane/soaig/snapshot.lua) reads it.

| Field | Content |
| --- | --- |
| `format` | Version of this format: `4` when a service has revocation lists, `3` when a workspace has some for its clients, `2` when the snapshot uses mutual TLS, `1` otherwise |
| `version` | Version of the configuration, the same as in the message |
| `services`, `routes` | The [entities](../api/schemas) with an `id` and a `workspace`. A route holds the plugins to run, with their `priority` when it is not the one of their type. A service with `workspace_authority` holds the authorities of its workspace in `authorities`, and what they revoked in `revocations` |
| `upstreams`, `consumers` | By identifier. A health check holds the `authorities` and the `revocations` of the services that use the upstream |
| `credentials` | By plugin, then by credential: the consumer, and the expiry if any |
| `installed_plugins` | By name: the version, and the SHA-256 of the package by platform in `sha256`, or the one of the archive in `uploaded` |
| `global_plugins` | Plugins of the `default` workspace that run on the requests without route |
| `lifted_bans` | Workspace, address and time of the bans that an editor lifted: the ones that began before do not count any more |
| `client_authorities` | By workspace: the authorities, in PEM, that must sign the certificates of its clients |
| `client_revocations` | By workspace: the revocation lists of these authorities, in PEM |
| `clusters` | Only in the snapshot of the gateways without cluster |

The agent accepts 256 MiB at most. In the other direction, the control plane reads messages of 4 MiB, and the agent does not send a status over 3 MiB.

The status is a JSON document too. The field `status` of `DataPlane` in [`openapi.yaml`](../api/openapi.yaml) describes it.

## Versions of Soaig

- Update the control plane first, then the gateways. The portal shows the ones that are late.
- A gateway refuses a `format` that it does not know, or a plugin that it does not have. It keeps its configuration and reports the error. A gateway older than 0.11.0 does so as soon as a workspace uses mutual TLS, one older than 0.12.0 as soon as a workspace has revocation lists, and one older than 0.13.0 as soon as a certificate of a service is revoked.
- The control plane compiles the configuration again each time it starts, and publishes it when the result is not the same: the gateways then receive what this version writes. When it refuses what a former version accepted, it logs an error and the gateways keep their configuration.
- During an update or a return to a former version, an older control plane that still runs writes without what it does not know. Stop it first when a workspace uses a new feature.
- Nothing tells the control plane what an older gateway can do. Update every gateway before you use a new feature.
- Fields and messages are only added to the contract. The agent ignores a message that it does not know.

## Keys

A new control plane creates its own, and a gateway that joins receives its own. `soaigctl certs` also creates them, for 365 days or for the number given with `--days`. With your own authority, `SOAIG_TLS_DIR` must hold the same files.

| File | Control plane | Gateway |
| --- | --- | --- |
| `ca.crt` | Authority that it trusts | The same |
| `tls.crt`, `tls.key` | Its certificate | Its certificate, not needed with a token |
| `signing.key` | One key or more. The first one signs the snapshots and the certificates | |
| `signing.pub` | | Checks them, until the control plane announces other keys |
| `encryption.key` | Encrypts the private keys of the workspaces and the authenticator applications of the users in the database. Optional: without it, there are none | |
| `ca.key` | Signs the certificates of the gateways that join, and renews all of them. Optional: without it, someone issues them, and again before their end | |
| `crl.pem` | Revoked certificates, optional, signed by an authority of `ca.crt` | |

A new `tls.crt` is used at the next connection, without restart, and so is a new `ca.crt` on a gateway. The other files, except `crl.pem`, are read when the process starts. In Kubernetes, add `crl.pem` to the secret of the authority: `soaigctl kubernetes-certs` publishes it at its next run.

To replace the signing key without an interruption, first update every gateway to 0.13.0 or later: the versions before do not know the keys on P-384 that this command makes. Then:

1. Run `soaigctl rotate-signing-key signing.key` on the file of the control plane, as the user who owns it. It adds a new key at the top, and writes `signing.pub` beside it. Copy the file to the other instances, and restart them all.
2. Wait until the portal shows every gateway online, without error: they have the new key. Also replace `signing.pub` in the `SOAIG_TLS_DIR` of the gateways that have this file. They need it if they lose the folder of their snapshot.
3. Run `soaigctl rotate-signing-key --finish signing.key`, which removes the previous keys. Copy the file and restart the instances again.

A gateway that did not learn the new key before step 3, because it was away or older than 0.13.0, says `the signature is not valid` and keeps the configuration that it has, even once it is updated. Give it the new key:

- With files, replace `signing.pub` in its `SOAIG_TLS_DIR`, then restart it.
- With a token, stop it and empty the folder of its snapshot. A minute later, the control plane gives a new token for its name: start it with this one. It serves nothing until it has joined.

Between two restarts, an instance that does not have the new key yet cannot read what another one publishes. It says so in its logs, and its gateways keep the configuration that they have.

With `soaigctl certs`, change `authority/signing.key`, then run `soaigctl certs` again with the same options: it writes the files of the control plane and of the gateways. In Kubernetes, put the new `signing.key` in the secret of the authority: `soaigctl kubernetes-certs` publishes it at its next run, with the keys that the pods trust. Then restart the control plane.

`encryption.key` holds one key by line, 32 random bytes in base64, as `openssl rand -base64 32` makes them. The first one encrypts and all of them decrypt. To replace it, add the new key as the last line on every instance of the control plane and restart them. Then move it to the first line and restart them again: the database is encrypted with the new key, and the old line can go. With `soaigctl`, change the file of the `authority` folder and run `soaigctl certs` again.
