<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/soaig-org/.github/main/assets/soaig-logo-dark.svg">
    <img src="https://raw.githubusercontent.com/soaig-org/.github/main/assets/soaig-logo.svg" width="120" alt="Soaig">
  </picture>
</p>

# Soaig, the 3A gateway: API / AI / APP

[![Version](https://img.shields.io/github/v/release/soaig-org/soaig-core?label=version&color=1B1F3B)](https://github.com/soaig-org/soaig-core/releases/latest)
[![CI](https://github.com/soaig-org/soaig-core/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/soaig-org/soaig-core/actions/workflows/ci.yml?query=branch%3Amain)
[![Go coverage](https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2Fsoaig-org%2Fsoaig-core%2Fbadges%2FGo.json)](https://github.com/soaig-org/soaig-core/actions/workflows/badges.yml)
[![Lua coverage](https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2Fsoaig-org%2Fsoaig-core%2Fbadges%2FLua.json)](https://github.com/soaig-org/soaig-core/actions/workflows/badges.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/soaig-org/soaig-core/badge)](https://scorecard.dev/viewer/?uri=github.com/soaig-org/soaig-core)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/18928/badge)](https://www.bestpractices.dev/projects/18928)

Soaig is the minimalist API Gateway + APP Gateway + AI Gateway + WAF. First an API gateway that keeps its promises, with a web application firewall inside, then the same rules for your AI agents.

**[Live demo](https://demo.soaig.org/)** · [Documentation](https://soaig.org/docs/) · [Roadmap](https://soaig.org/roadmap/) · [Discord](https://discord.gg/WNWESv4jex)

<a href="https://demo.soaig.org/">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://soaig.org/assets/portal/en/fleet-dark.webp">
    <img src="https://soaig.org/assets/portal/en/fleet-light.webp" alt="The portal of Soaig: the gateways and their traffic">
  </picture>
</a>

> [!WARNING]
> Soaig is not ready for production before version 1.0. The versions until then are there to try it.

## What it does

- **API**: checks the keys, limits the traffic, and shows what happens. [Services and routes](https://soaig.org/configuration/)
- **WAF**: finds the attacks in the requests, then blocks them. [Web application firewall](https://soaig.org/waf/)
- **AI**: turns your APIs into tools for AI agents, and gives each consumer a budget of tokens. [AI gateway](https://soaig.org/ai-gateway/)
- **APP**: shows the answers of your APIs as tables inside chat applications. [MCP Apps](https://soaig.org/ai-gateway/#mcp-apps)

Most features are [plugins](https://soaig.org/plugins/) that you turn on where you need it. The [features](https://soaig.org/features/) page has the whole list.

## Try it

The [live demo](https://demo.soaig.org/) needs no installation. On your machine, you only need Docker:

```bash
git clone https://github.com/soaig-org/soaig-core
cd soaig-core
./start.sh
```

Call the sample API through the gateway:

```bash
curl -H 'X-API-Key: demo-key-do-not-use-in-production' http://localhost:8000/orders/42
```

Its rules are in [`examples/orders.yaml`](examples/orders.yaml). The portal is on <http://localhost:8001/portal/>: sign in with the token of `deploy/dev/.env`.

To install a released version, without the sources, follow the [quick start](https://soaig.org/getting-started/).

## How it works

The **gateway** (OpenResty and Lua) receives the requests. The **control plane** (Go and PostgreSQL) keeps the configuration and sends it to the gateways. When the control plane is down, the gateways keep serving.

The [architecture](https://soaig.org/architecture/) page has the diagrams, and the [decision records](docs/adr/README.md) explain the choices.

## Go further

| To | Read |
| --- | --- |
| Run it on servers or on Kubernetes | [Deployment](https://soaig.org/deployment/) |
| Update it, set up HTTPS, watch the load | [Operating Soaig](https://soaig.org/operations/) |
| Receive an alert when something fails | [Monitoring](https://soaig.org/monitoring/) |
| Script the configuration | [Admin API](https://soaig.org/admin-api/) |
| Find an environment variable | [Settings](docs/settings.md) |
| Write a plugin | [Plugin template](https://github.com/soaig-org/soaig-plugin-template) |
| Change the code | [Development guide](docs/development.md) |

To contribute, read the [guide](https://github.com/soaig-org/.github/blob/main/CONTRIBUTING.md). To report a vulnerability, follow the [security policy](https://github.com/soaig-org/.github/blob/main/SECURITY.md).

## License

[Apache 2.0](LICENSE). [`THIRD_PARTY.md`](THIRD_PARTY.md) lists the dependencies and their licenses.
