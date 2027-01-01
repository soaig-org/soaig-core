# Settings

The gateway and the control plane read these environment variables when they start. A test checks that the code knows every one of them. The same list, with examples, is on [soaig.org](https://soaig.org/settings/).

## Gateway

| Variable | Default | Meaning |
| --- | --- | --- |
| `SOAIG_CONTROL_PLANE` | | Address of the control plane, such as `control-plane:8005` |
| `SOAIG_TOKEN_FILE` | | Token of the Kubernetes pod, presented to the control plane in place of a certificate |
| `SOAIG_JOIN_TOKEN` | | Token that gives the gateway its certificate, when it has none |
| `SOAIG_JOIN_TOKEN_FILE` | | File that holds this token, written by the control plane of the same machine |
| `SOAIG_CLUSTER` | | Cluster of this gateway. Its certificate or its service account must prove it. Not needed with a token |
| `SOAIG_REPORT_PERIOD` | `5s` | Time between two reports to the control plane, from `1s` to `60s`. A shorter one shows the traffic sooner in the portal, a longer one spares the network and the database of a large fleet. The budgets that stop the calls follow it too. The gateway is offline after three missed reports, 30 seconds at least. Update the control plane before you choose more than `10s` |
| `SOAIG_CONFIG` | | Declarative file, to run without control plane. Read at startup |
| `SOAIG_PLUGINS` | `bundled,installed` | Plugins that may run: `bundled` for those of the image, `installed` for those that the control plane installs, `uploaded` for those that an administrator [sent as a file](https://soaig.org/marketplace/) and nobody signed, or names, such as `bundled,my-plugin`. Your own are read in `/etc/soaig/plugins/<name>`. One with the name of an official plugin replaces it, even with an older version: update the plugins that you installed when you update Soaig |
| `SOAIG_TLS_CERTIFICATE`, `SOAIG_TLS_KEY` | | Files of the default public certificate |
| `SOAIG_HTTPS` | `on` with a default certificate, else `off` | Opens the port 8443. Without a default certificate, a host that has none receives one that no client trusts |
| `SOAIG_CERTIFICATES_DIR` | | Certificates by host: `<name>/tls.crt` and `<name>/tls.key`. Changes are applied within 10 seconds |
| `SOAIG_TLS_MIN_VERSION` | `1.2` | Oldest version of TLS that clients may use: `1.2` or `1.3`. TLS 1.0 and 1.1 are always refused |
| `SOAIG_TLS_CIPHERS` | the ["intermediate"](https://docs.tlsref.org/server-side-tls.html) ones | Only ciphers that clients may use, with their OpenSSL names, such as `TLS_AES_256_GCM_SHA384,ECDHE-RSA-AES256-GCM-SHA384`. The gateway takes the first one that the client has, except when the client prefers ChaCha20. At least one for each version of TLS that is allowed. The gateway does not start with an unknown or weak one |
| `SOAIG_TLS_GROUPS` | `X25519MLKEM768`, `SecP384r1MLKEM1024`, `X25519`, `secp256r1`, `X448`, `secp384r1`, `secp521r1` | Only groups that clients may use for the key exchange, such as `SecP384r1MLKEM1024,secp384r1`. `SecP256r1MLKEM768` is also known. A client that has one of the hybrids with ML-KEM, which resist a quantum computer, uses it. TLS 1.2 needs a group without ML-KEM |
| `SOAIG_SECRETS_DIR` | | Keys that plugins present to other services: `<workspace>/<name>`. Also the certificates that the gateway shows to services, each with its key in the same file, in PEM. Changes are applied within 10 seconds |
| `SOAIG_GEOIP_DATABASE` | the one of the installed plugin | Countries of the addresses, for the plugin [`geoip`](https://github.com/soaig-org/soaig-marketplace/tree/main/plugins/geoip): a file in the MaxMind DB format. Changes are applied within a minute |
| `SOAIG_TRUSTED_PROXIES` | | Load balancers in front, such as `10.0.0.0/8`, whose `X-Forwarded-For` and `X-Forwarded-Proto` are believed. They must replace the `X-Forwarded-Proto` of the client |
| `SOAIG_REDIS_URL` | | Redis or Valkey for shared quotas, bans and answers of models, such as `rediss://user:password@redis:6379/0` |
| `SOAIG_WORKERS` | `auto` | Worker processes. Set it when the container has a CPU limit |
| `SOAIG_WORKER_CONNECTIONS` | `16384` | Connections that each worker can hold, with clients and with services |
| `SOAIG_UPSTREAM_KEEPALIVE` | `1024` | Idle connections to your APIs that each worker keeps |
| `SOAIG_MAX_BODY_SIZE` | `10m` | Largest request body of a service without `max_body_size` |
| `SOAIG_BODY_SIZE_CEILING` | `100m` | Largest `max_body_size` that this gateway applies. A body sent without its length is stored up to there before it is refused. A gRPC call only meets it when it announces its length |
| `SOAIG_CACHE_SIZE` | `64m` | Memory for the answers that the plugins `response-cache`, `llm-cache` and `semantic-cache` keep |
| `SOAIG_COUNTERS_SIZE` | `64m` | Memory for the counters, such as those of the quotas |
| `SOAIG_METRICS_SIZE` | `16m` | Memory for the metrics |
| `SOAIG_ACCESS_LOG` | `on` | JSON access log on the standard output. A line can come up to a second after its request |
| `SOAIG_LOG_LEVEL` | `notice` | Least serious messages of the error log: `debug`, `info`, `notice`, `warn`, `error` or `crit` |
| `SOAIG_HTTP_PORT`, `SOAIG_HTTPS_PORT`, `SOAIG_STATUS_PORT` | `8000`, `8443`, `8100` | Ports. The status port serves `/health`, `/ready`, `/status` and `/metrics`: keep it private |

## Control plane

| Variable | Default | Meaning |
| --- | --- | --- |
| `SOAIG_DATABASE_URL` | required | PostgreSQL address |
| `SOAIG_ADMIN_TOKEN` | none | Token that opens everything, for scripts, 32 characters or more. People use an account: see [users and roles](https://soaig.org/admin-api/#users-and-roles) |
| `SOAIG_ADMIN_LISTEN`, `SOAIG_SYNC_LISTEN` | `:8001`, `:8005` | Admin API and gateway channel |
| `SOAIG_ADMIN_TLS_LISTEN` | | Address where the Admin API and the portal also listen in HTTPS, such as `:8443`, with the certificate that the gateways check: a client needs its `ca.crt`, and calls it by one of its names: `soaig-control-plane` when the control plane created its keys. The servers of the services also renew their certificates there, see [0092](adr/0092-renewal-by-the-servers.md) |
| `SOAIG_JOIN_TOKEN_FILE` | | File where the control plane writes a token for the gateways of the same machine, such as `/etc/soaig/join/token`. Whoever reads it can add a gateway |
| `SOAIG_ADMIN_ALLOWED_IPS` | | Addresses and ranges that may reach the Admin API and the portal, such as `10.0.0.0/8,192.0.2.7`. The status pages stay open. Everyone without it |
| `SOAIG_ADMIN_TRUSTED_PROXIES` | | Proxies in front of the Admin API, whose `X-Forwarded-For` and `X-Forwarded-Proto` are believed |
| `SOAIG_OIDC_ISSUER` | | Address of the OpenID Connect provider. Without it, people sign in with a password |
| `SOAIG_OIDC_CLIENT_ID`, `SOAIG_OIDC_CLIENT_SECRET` | | What the provider gave you for Soaig. Required with an issuer |
| `SOAIG_PUBLIC_URL` | | Address of the control plane in the browsers, in HTTPS. Required with an issuer, and to let people create their account. The emails link to it |
| `SOAIG_OIDC_NAME` | `SSO` | Name of the provider on the button of the portal |
| `SOAIG_OIDC_GROUPS_CLAIM` | `groups` | Field of the identity token that lists the groups |
| `SOAIG_PLUGINS_DIR` | | Folder with the schemas of your own plugins. Give it the same plugins as the gateways |
| `SOAIG_MARKETPLACE` | the one of Soaig | Where administrators install plugins from: address of a catalog, or folder that holds it with the packages, for a network without access to the Internet. `off` installs nothing. `soaigctl plugin download` fills such a folder |
| `SOAIG_SESSION_HOURS` | `12` | Hours after which a session of the portal ends, 168 at most. The tokens of the scripts have their own end |
| `SOAIG_SESSION_IDLE_MINUTES` | `30` * | Minutes without activity after which a session of the portal ends, 5 or more. With `off`, only its duration counts |
| `SOAIG_ADMIN_HTTPS_ONLY` | `on` * | Refuses the portal to the browsers of other machines that come in HTTP, where anybody on the way reads the passwords. `localhost` still works, and so do the scripts. Put HTTPS in front of the control plane, or set `SOAIG_ADMIN_TLS_LISTEN` |
| `SOAIG_ADMIN_HSTS` | `on` * | Tells the browsers that reach the Admin API and the portal in HTTPS to refuse HTTP for this host during a year (`Strict-Transport-Security`). It applies to every port of the host: turn it `off` when the gateway serves HTTP to browsers under the same name. Browsers that already received it keep it until the year ends. `https://localhost` never sends it. Behind a proxy, it needs `SOAIG_ADMIN_TRUSTED_PROXIES` |
| `SOAIG_PORTAL` | `on` | Admin portal under `/portal/`. `off` disables it |
| `SOAIG_ACME_DIRECTORY` | the one of Let's Encrypt | Address, in HTTPS, of the authority that signs the automatic certificates of the workspaces, with ACME. Never called when no workspace asks for them |
| `SOAIG_UPDATE_CHECK` | `on` | Asks GitHub once a day for the last release of Soaig, and the portal announces a newer one. The request says nothing of your installation. `off` never asks |
| `SOAIG_MONITORING` | `off` | Looks for problems every 10 seconds, for `/v1/problems` and `/metrics` |
| `SOAIG_MCP` | `off` | Opens `/mcp` to AI agents, to read only. Also turns `SOAIG_MONITORING` on |
| `SOAIG_SMTP_SERVER` | | Server that sends the problems, the sign-up links and the sign-in codes by email, such as `smtp.example.com:587`. Also turns `SOAIG_MONITORING` on |
| `SOAIG_SMTP_FROM` | | Address that sends them. Required with a server |
| `SOAIG_SMTP_USERNAME`, `SOAIG_SMTP_PASSWORD` | | Account on this server, if it asks for one |
| `SOAIG_SMTP_TLS` | `on` | `off` accepts a server without TLS, and no password |
| `SOAIG_SIEM_URL` | | Address that receives the security events: who signs in, who changes something, and the problems. Also turns `SOAIG_MONITORING` on. An address in `http://` works, and the log warns at the start: the events and the token travel in clear |
| `SOAIG_SIEM_FORMAT` | `json` | `json` for a JSON array, `splunk` or `datadog` |
| `SOAIG_SIEM_TOKEN` | | Token of the receiver |
| `SOAIG_SIEM_HEADER_NAME`, `SOAIG_SIEM_SCHEME` | | Header of the token and word before it, when the ones of the format do not fit. The scheme `none` is for the token alone |
| `SOAIG_AUDIT_RETENTION_DAYS` | `365` * | Days that the audit log is kept, 7 or more. The older entries are deleted for good, once a day. `off` keeps them forever |
| `SOAIG_KUBERNETES_SERVICE_ACCOUNTS` | | Accounts whose pods may connect without a certificate, such as `soaig:soaig-gateway`. Without it, the `service_accounts` of the clusters have no effect |
| `SOAIG_KUBERNETES_WORKSPACES` | | Workspace that the controller of the Ingress objects and of the Gateway API manages, by account, such as `soaig:soaig-ingress=kubernetes`. It is created if it does not exist |

\* For an installation created by the version 0.13.0 or a later one. An older one that is updated keeps its behavior: these settings are `off` until you choose a value, and the log names them at each start. See [0098](adr/0098-safe-defaults.md).

A new installation also asks the people who have a password for a code of an authenticator application. An administrator changes that in the settings of the portal, or with `PUT /v1/second-factor`.

## Both

Both read `SOAIG_MARKETPLACE_KEYS`: files with the public keys of other marketplaces than the one of Soaig, separated by commas. Give them to every gateway before you install a plugin of another marketplace: a gateway that does not have the key refuses every new configuration. Whoever holds one of these keys can run code in your gateways.

An administrator reads the active settings of the control plane and of every gateway with `GET /v1/settings`. The secrets are never there, only whether they are set.

Both read their certificates in `SOAIG_TLS_DIR` (`/etc/soaig/tls`). A new control plane creates its own there, and a gateway with a token does not need this folder. Otherwise, `soaigctl certs` creates them, or `soaigctl kubernetes-certs` in a cluster. They last 365 days, or the number given with `--days`, from 1 to 3650, and never longer than their authority, which lasts ten years. At half of their life, the control plane renews its own certificate and the ones of the gateways, which keep them in `/var/lib/soaig`: there is nothing to do. It needs `ca.key` in its folder, which `soaigctl certs` writes there: run it once more, with the same options, for an older installation that has no such file. Protect this folder, whoever reads it can create gateways. The certificate that you gave to a gateway still ends. With `SOAIG_MONITORING=on`, a problem of severity `info` says so: the gateway works, but needs a new certificate if it loses `/var/lib/soaig`. Without `ca.key`, run the command again before the end, and copy the new `tls.crt` and `tls.key`. The same goes for a gateway without token that was stopped until its certificate ended. The port 8001 of the Admin API and of the portal speaks plain HTTP: keep it on a private network or behind a TLS proxy. When no setting speaks of HTTPS, the log warns at the start.
