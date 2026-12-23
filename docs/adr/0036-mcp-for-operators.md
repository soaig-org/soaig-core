# 0036. Let agents watch the gateways with MCP, without writing

## Context

An operator wants an AI agent to say when something goes wrong, and to look for the cause: a gateway, a service, an attack, a change. Agents speak the Model Context Protocol. The plugin `mcp` ([0013](0013-mcp.md)) offers the APIs behind the gateway, not the gateway itself.

An agent that reads what an attacker wrote may obey it. An agent that holds the rights of an administrator may do harm by mistake.

## Decision

- With `SOAIG_MCP=on`, the Admin API answers on `/mcp`, with the same tokens and the same allowed addresses. It is off by default, and turns the monitoring on ([0035](0035-monitoring.md)).
- There are six tools, and all of them only read: problems, gateways, services, attacks, changes and token budgets. Each one reads with the rights of the user of the token.
- The token of the environment, `SOAIG_ADMIN_TOKEN`, is refused there: an agent gets a token of a user, best with the scope `monitoring`.
- No tool repeats a text that a client of the gateways can choose: no path, no field, no message of a rule, no error of a gateway. Names, addresses, versions and identifiers go out only when they have the form of one. A person reads the rest in the portal.
- Changes name the fields and never their values, which may be secret.
- The events `problem.opened` and `problem.closed` follow the extension Events of the protocol. The client asks for them again and again: the control plane calls nobody, and needs no address of the agent.
- The protocol is written here, in about 450 lines. The official Go SDK does not have Events, and adds six modules for the part that we use.
- A request from a page of a browser, which has the header `Origin`, is refused.

## Consequences

- Events are an extension in beta. An agent that does not know it calls `list_problems` on a schedule and gets the same answer.
- An agent that only accepts webhooks receives no event. It would need a control plane that calls other services, which is another decision.
- The author of a change or its name may hold a text that a colleague chose. It goes out only without spaces, which stops sentences, not every trick. An agent that also has tools that write must keep asking a person.
