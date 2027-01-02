# Architecture decisions

One file per decision that would be costly to reverse. To propose one, open a pull request that adds a file with the next number: context, decision, consequences. A decision is never edited afterwards. A new one replaces it.

| Number | Decision |
| --- | --- |
| [0001](0001-separate-planes.md) | Separate the gateway from the control plane |
| [0002](0002-agent-and-snapshots.md) | Configure gateways with signed snapshots, through a local agent |
| [0003](0003-compile-before-commit.md) | Compile the whole configuration before each commit |
| [0004](0004-compiled-router.md) | Write a router with segment prefixes and no regular expression |
| [0005](0005-plugin-contract.md) | Give plugins a small, versioned SDK |
| [0006](0006-certificates-in-files.md) | Read public certificates from files, not from the control plane |
| [0007](0007-pods-identified-by-kubernetes.md) | Let Kubernetes identify the gateways that run in it |
| [0008](0008-users-and-roles.md) | Give people an account, a role by workspace, and keep a trace |
| [0009](0009-clusters.md) | Group gateways in clusters that serve some workspaces |
| [0010](0010-openid-connect.md) | Sign people in with an OpenID Connect provider |
| [0011](0011-activity.md) | Learn the state of the services from the traffic |
| [0012](0012-secrets-in-files.md) | Read the keys of other services from files, not from the configuration |
| [0013](0013-mcp.md) | Offer an API to agents as tools, on the route that it already has |
| [0014](0014-mcp-apps.md) | Show the answers of the tools with one interface that Soaig provides |
| [0015](0015-oauth-protected-resource.md) | Lead the applications to the provider that signs people in |
| [0016](0016-waf.md) | Inspect requests in a process of its own, with the rules of OWASP |
| [0017](0017-metrics-of-the-control-plane.md) | Give the metrics of the control plane to those who sign in |
| [0018](0018-grpc.md) | Relay gRPC calls as streams, with the errors of gRPC |
| [0019](0019-saturation.md) | Let each worker measure how full it is |
| [0020](0020-findings.md) | Show what the plugins found suspicious, over one day |
| [0021](0021-hosts-by-workspace.md) | Reserve hosts for the workspaces that list them |
| [0022](0022-token-budgets.md) | Report the token budgets from the counters of the gateways |
| [0023](0023-revoked-certificates.md) | Refuse revoked certificates with a standard list, in a file |
| [0024](0024-waf-engine-in-rust.md) | Run the rules of OWASP with an engine in Rust |
| [0025](0025-disabled-routes.md) | Refuse the requests of a disabled route, instead of forgetting it |
| [0026](0026-fallback-between-services.md) | Send a request to another service when the first one fails |
| [0027](0027-countries.md) | Find the country of a client in a file of the gateway |
| [0028](0028-newer-release.md) | Ask GitHub once a day whether a newer release exists |
| [0029](0029-hosts-from-the-workspace.md) | Give the hosts of the workspace to the routes that name none |
| [0030](0030-bans.md) | Ban the addresses that attack, in the gateways, and lift the bans with the snapshot |
| [0031](0031-plugins-by-workspace.md) | Let an administrator choose the plugins of each workspace |
| [0032](0032-response-cache.md) | Keep the answers of the services in the memory of the gateway |
| [0033](0033-llm-cache.md) | Only give again the answer to the same request to a model |
| [0034](0034-plugins-with-their-own-paths.md) | Let a plugin have paths of its own, and bring its services |
| [0035](0035-order-of-the-plugins.md) | Let a configured plugin change when it runs, with a number |
| [0036](0036-traffic-by-country.md) | Count the requests by country in the plugin geoip |
| [0037](0037-costs.md) | Keep the cost of the calls by month in the database |
| [0038](0038-packages-of-plugins.md) | Install plugins from signed packages, on GitHub |
| [0039](0039-monitoring.md) | Find the problems with fixed rules, in the control plane |
| [0040](0040-mcp-for-operators.md) | Let agents watch the gateways with MCP, without writing |
| [0041](0041-alerts-by-email.md) | Send the problems by email, from the control plane |
| [0042](0042-data-mapper.md) | Change JSON with filters of jq, in processes that can be lost |
| [0043](0043-floods.md) | Limit the requests in progress by address, and ban the ones that insist |
| [0044](0044-status-pages.md) | Publish a status page by workspace, on the port of the Admin API |
| [0045](0045-under-attack.md) | Slow down the clients without a key during an attack, with a plugin that stops by itself |
| [0046](0046-installed-plugins.md) | Install plugins with the control plane, and load them without a restart |
| [0047](0047-closed-workspaces.md) | Close one workspace to a user who reads all the others |
| [0048](0048-managers-of-workspaces.md) | Show who manages a workspace to everyone who reads it |
| [0049](0049-one-list-of-providers.md) | Keep one list of providers in `llm-proxy`, and give up `fallbacks` in version 1.0 |
| [0050](0050-cost-budgets.md) | Stop the calls over a budget with the totals of the control plane |
| [0051](0051-programs-of-plugins.md) | Let a plugin bring the program that it runs |
| [0052](0052-certificates-of-workspaces.md) | Keep the certificates of the workspaces encrypted in the control plane |
| [0053](0053-automatic-certificates.md) | Let the control plane obtain the certificates of the workspaces |
| [0054](0054-geoip-outside-the-core.md) | Keep what only one plugin needs in that plugin |
| [0055](0055-conditions-of-waf-rules.md) | Write the rules of the plugin waf as conditions, not in a language |
| [0056](0056-formats-of-receivers.md) | Send to Splunk and Datadog with formats, not with a plugin for each |
| [0057](0057-active-settings.md) | Show the active settings to the administrators, never the secrets |
| [0058](0058-self-service-sign-up.md) | Let people create their own account and workspace |
| [0059](0059-semantic-cache.md) | Keep the final answer of an agent, and have a model check each close question |
| [0060](0060-openid-connect-for-apis.md) | Protect APIs and web applications with a plugin `oidc`, and sessions in an encrypted cookie |
| [0061](0061-first-administrator.md) | Create the first administrator from a link |
| [0062](0062-certificate-renewal.md) | Let the control plane renew the certificates of the gateways |
| [0063](0063-events-for-a-siem.md) | Send the security events to a SIEM from the gateways and from the control plane |
| [0064](0064-prices-of-tokens.md) | Price the tokens of the models in the plugin pricing, and give each consumer a budget |
| [0065](0065-second-factor.md) | Let an administrator require a second factor |
| [0066](0066-forced-cache-duration.md) | Let the administrator force the duration of a cached answer |
| [0067](0067-uploaded-plugins.md) | Accept unsigned plugins only where the operator of the gateway agrees |
| [0068](0068-kubernetes-ingress.md) | Serve the Ingress objects of Kubernetes with a controller apart |
| [0069](0069-gateways-join-with-a-token.md) | Let a gateway join with a token |
| [0070](0070-kubernetes-gateway-api.md) | Serve the Gateway API of Kubernetes with the controller of the Ingress objects |
| [0071](0071-signing-key-rotation.md) | Announce the signing keys to the gateways |
| [0072](0072-mutual-tls.md) | Check who calls in the TLS handshake, on both sides |
| [0073](0073-tools-by-consumer.md) | Give each consumer its own MCP tools |
| [0074](0074-requests-against-openapi.md) | Compare the requests with the OpenAPI document of the API |
| [0075](0075-revoked-clients.md) | Refuse a revoked client with the lists of its authority |
| [0076](0076-memory-allocator.md) | Give jemalloc to nginx, in place of the allocator of musl |
| [0077](0077-report-period.md) | Let each gateway choose how often it reports, and tell it |
| [0078](0078-cache-rules.md) | Choose what the cache keeps with the conditions of the plugin waf, without regular expressions |
| [0079](0079-compressed-answers.md) | Compress the answers in a plugin of the marketplace, which brings its libraries |
| [0080](0080-limits-of-the-designs.md) | Keep the limits that the earlier designs chose |
| [0081](0081-minimal-core.md) | Keep the core minimal, and put the rest in plugins of the marketplace |
| [0082](0082-demonstration-apart.md) | Keep the public demonstration in a repository of its own |
| [0083](0083-missing-plugins.md) | Let an administrator install the plugins that an update takes away |
| [0084](0084-filters-of-a-package.md) | Check the filters of data-mapper with the program of its package |
| [0085](0085-types-of-workspaces.md) | Say which workspaces serve production |
| [0086](0086-benchmark-apart.md) | Keep the benchmark in a repository of its own |
| [0087](0087-light-image.md) | Move the other plugins to the marketplace, with their code |
| [0088](0088-presentation-of-plugins.md) | Let a plugin carry its description, its logo and its issues page |
| [0089](0089-registry-of-github.md) | Publish the images on the registry of GitHub, under the organization |
| [0090](0090-certificates-of-clients.md) | Sign the certificates of the clients of a workspace |
| [0091](0091-certificates-of-services.md) | Sign the certificates of the services of a workspace |
| [0092](0092-renewal-by-the-servers.md) | Let the servers of the services renew their certificates with ACME |
| [0093](0093-passwords.md) | Ask administrators for longer passwords, refuse the easy ones, and hash with Argon2id |
| [0094](0094-traces-of-access.md) | Log the sign-ins, and let the installation choose how long the audit log is kept |
| [0095](0095-keys-on-p384.md) | Create the keys on the curve P-384 |
| [0096](0096-sessions-of-browsers.md) | Keep the session of a browser in two halves, and let it end when nobody uses it |
| [0097](0097-tls-choices-of-the-gateway.md) | The gateway chooses the cipher of TLS, and the groups of the key exchange are a setting |
| [0098](0098-safe-defaults.md) | Start a new installation with the safe defaults, and leave the others as they are |
| [0099](0099-sticky-sessions.md) | Let an upstream keep the sessions of the browsers, and prefer the least busy target |
| [0100](0100-live-requests.md) | Show the requests live, and capture them only while somebody watches |
