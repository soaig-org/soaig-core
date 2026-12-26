# 0058. Let people create their own account and workspace

## Context

An administrator creates each account and each workspace ([0008](0008-users-and-roles.md)). In a company where many teams publish APIs, everyone waits for them.

An `editor` chooses the addresses that the gateways call, those of the private network included. A sign-up open to everyone would open this network to everyone.

## Decision

- An administrator may open the sign-up, in the portal or with `/v1/sign-up`. It is closed by default, and it is the only way for anyone else to create a workspace.
- It is open to the email addresses of the domains that the administrator lists. There is no value for "everyone".
- A person proves that they own an address: they receive a link, that works once, for an hour. Nothing is created before. This needs a server for the emails ([0041](0041-alerts-by-email.md)) and `SOAIG_PUBLIC_URL`: the link never comes from the headers of a request.
- With an identity provider ([0010](0010-openid-connect.md)), people can also sign up there, without email nor password. Who comes back without any right, with an address of these domains, chooses the name of their workspace. Nobody signs up with an address that the provider says it did not check (`email_verified`).
- The groups of the provider give their rights at each sign in. The workspace that a person created is remembered next to them, and added each time.
- The person chooses one name, for the account and for the workspace. The provider already gives the one of the account: they then choose the one of the workspace. They are the `editor` of this workspace and its manager ([0048](0048-managers-of-workspaces.md)), and have no other right.
- The workspace only serves `<name>.<domain>`, under a domain that the administrator gives. Its list of hosts closes the hosts of the others to it ([0021](0021-hosts-by-workspace.md)), so the name must be able to begin a host.
- The administrator also chooses the plugins of the new workspaces ([0031](0031-plugins-by-workspace.md)) and the cluster that serves them ([0009](0009-clusters.md)).
- The account, the workspace and their trace are created in one transaction. The author is the new user.
- The answer to an address never says whether it has an account. Only its owner learns it, by email.

## Consequences

- The people of these domains must be trusted with the network of the gateways, as every `editor`. Opening the sign-up to the public would first need a gateway that refuses private addresses, and limits on what a workspace holds.
- The name may be the one of a workspace that was deleted. Only those who read all the workspaces see the changes and the problems of the earlier one.
- An address receives one email in five minutes, and 500 links wait at most. A stranger who asks for many can close the sign-up for an hour, not fill a mailbox.
- The code of a link is in the database in clear while its email waits for the server, then only its hash.
- A new setting only applies to the next workspaces. An administrator changes or deletes the others one by one.
- Someone who leaves the company keeps an account that has a password until an administrator deletes it. An account of the identity provider closes with the one of the directory. To only have those, do not set `SOAIG_SMTP_SERVER`, which the alerts need too.
- A provider that says nothing about its addresses is trusted, since many do. Do not open the sign-up with one where people type any address.
- Who already has a right from a group does not sign up: they ask an administrator for a workspace.
- The host of a new workspace needs a DNS record and a certificate: a wildcard, `*.<domain>`, serves them all.
