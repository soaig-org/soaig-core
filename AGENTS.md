# Soaig, instructions for coding agents

Soaig is the minimalist, open source API Gateway + APP Gateway + AI Gateway + WAF: an API gateway first, then the same rules for AI agents. This repository holds the gateway (Lua on OpenResty), its control plane (Go, PostgreSQL), the agent that links them and the `soaigctl` command.

Read [`docs/development.md`](docs/development.md) before a change: it has the tour of the code and the common changes. The decisions in [`docs/adr`](docs/adr/README.md) are binding. A change that contradicts one comes with a new record.

## Structure

| Folder | Content |
| --- | --- |
| `dataplane/soaig/` | Gateway: phases (`runtime.lua`), router, balancer, plugin engine, SDK (`init.lua`) |
| `dataplane/nginx/` | nginx configuration |
| `plugins/<name>/` | Official plugins: `README.md`, `plugin.yaml`, `schema.json`, `handler.lua`, `spec/` |
| `marketplace/plugins/<name>/` | Official plugins that are not in the image, only in the marketplace |
| `controlplane/` | `adminapi` (REST), `store` (PostgreSQL), `syncserver` (gRPC), `portal` (files of the portal), `app` (startup) |
| `waf/` | `soaig-waf`, engine of the plugin `waf`, in Rust: zentinel-modsec and the OWASP rules. `reference/` compares it with Coraza |
| `mapper/` | `soaig-mapper`, engine of the plugin `data-mapper`, in Rust: filters of jq, on jaq |
| `ingress/` | Controller of the Ingress objects of Kubernetes, `soaigctl ingress` |
| `agent/`, `cli/`, `cmd/` | `soaig-agent`, `soaigctl`, entry points |
| `internal/` | Shared Go code: `config` (model and compiler), `pki`, `syncpb` (generated) |
| `api/` | Contracts: OpenAPI, JSON Schemas, protobuf |
| `tests/` | Integration, resilience, endurance and chaos tests. The benchmark is in [soaig-bench](https://github.com/soaig-org/soaig-bench) |
| `licenses/` | `list.sh` writes `THIRD_PARTY.md`, `collect.sh` puts the texts in the images |
| `docker/`, `deploy/` | Images, development stack, public demonstration (`deploy/demo/`) |

## Commands

```bash
./start.sh                # run everything in Docker
./start.sh test           # every test
./start.sh test lua       # or go, waf, mapper, stack
./start.sh test chaos     # everything breaks at random, before a release
go test ./...             # Go without Docker, database tests are skipped
golangci-lint run --build-tags=integration,installed
```

## Rules of this repository

- Coverage stays above 97% for Go and Rust, and 99% for Lua. Never lower a threshold, disable a linter or skip a test to pass.
- The core stays minimal. A feature that only some users need is a plugin of the marketplace, not of the image, see [`0081`](docs/adr/0081-minimal-core.md).
- A plugin only uses the SDK, `require "soaig"`, never the internal modules of the gateway.
- On the path of a request, nothing blocks, and what can be prepared when the configuration is loaded is not computed again.
- The gateway keeps serving when the control plane or the database is down.
- The contract in `api/` changes in the same commit as the code.
- A published database migration never changes: add a new one.
- `docs/protocol.md` changes with the agent and with `controlplane/syncserver`.
- After a change of the dependencies, run `licenses/list.sh`. A license that is not in `licenses/allowed.txt` needs a decision first.
- Do not edit `internal/syncpb`, it is generated.

## Rules of every Soaig repository

- **Commits** follow [Conventional Commits](https://www.conventionalcommits.org/): `type: subject` or `type(scope): subject`, 72 characters at most. Types: feat, fix, docs, test, refactor, perf, build, ci, chore. One subject for each commit.
- **Branches**: `main` only changes through a pull request whose checks pass. Never force push to it.
- **One issue for each branch**: open an issue in the repository first, or take an open one, then name the branch `type/issue-description`, with the types of the commits, in lowercase: `feat/123-short-description`. A name given by a tool, such as `claude/…`, is not one: create the right branch before the first push. The pull request says `Closes #123`. A change in several repositories has an issue and a branch in each.
- **Hooks**: run `lefthook install` once. Do not bypass them with `--no-verify`.
- **Clean code**: small functions with one purpose, names that explain, no dead code. A comment says why, not what.
- **Tests** come with the code, and a bug fix comes with a test that fails without it.
- **Original work**: never start from the code, the schemas or the documentation of a competing product. Start from the need, from a standard or from the documentation of the tools that we use. A table or an algorithm that comes from a standard names it in a comment.
- **Minimalism**: prefer less code, and add a dependency only when there is no reasonable way without it.
- **Security**: never commit a secret, not even for tests. Certificates and development tokens are generated on the machine, and [gitleaks](https://github.com/gitleaks/gitleaks) checks every commit. GitHub Actions are pinned by commit SHA, with the smallest permissions.
- **Documentation** is in simple English, changes with the code, and never announces what does not exist or a number that was not measured.
- **License**: Apache 2.0. Do not add code under an incompatible one.
