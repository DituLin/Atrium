# Atrium Agent open-source ecosystem research (2026-11-06)

[中文](2026-11-06-agent-ecosystem.md) | English

This records verified upstream facts, dependency candidates and integration recommendations, not deployment acceptance. GitHub API, npm registry and primary documentation were checked. A pinned version does not imply a security audit, an authenticated model account, a working remote service or background execution. Dates use Asia/Singapore; the execution host also reported 2026-11-06 in UTC, with no date discrepancy observed.

## Recommendation and reuse boundaries

Keep Atrium Go Core / SQLite authoritative for tasks, authorization, Outbox, context and audit records. Use Pi as a replaceable model/tool execution layer and Codex CLI for constrained development work; reuse home-mcp, archive parsing, Brain host and OpenClaw ingress. Supply browser capabilities through controlled Playwright MCP workers. Superagent is an optional input/output safety check, not an authorization system or durable scheduler.

This engineering choice follows the current repository: a single-host household service should minimize operational dependencies and avoid multiple workflow databases. Atrium should own decomposition, dependencies, leases, retries and approval through one state machine. An SDK session is not a task database.

## Verified upstream projects

| Project | Verified finding | Recommendation |
| --- | --- | --- |
| [Pi](https://github.com/earendil-works/pi) | `badlogic/pi-mono` redirects to `earendil-works/pi`; MIT; current packages use `@earendil-works`; 1.5.0 includes native MCP | Pin project-local dependencies and use a controlled Node worker; do not copy obsolete `@mariozechner` instructions |
| [Superagent](https://github.com/superagent-ai/superagent) | Now the `safety-agent` safety SDK with guard / redact / scan; MIT; normal service calls require an API key | Optional safety adapter; report unavailable when unconfigured instead of claiming a scan ran |
| [Open-SuperAgent](https://github.com/DUXUCHONG/Open-SuperAgent) | Separate project; README describes parallel planning/execution, with skills/MCP interfaces reserved; one commit and no release when checked; README claims MIT but recursive tree has no LICENSE | Do not adopt as a production dependency or copy its code; maturity and license evidence are insufficient |
| [Codex non-interactive mode](https://learn.chatgpt.com/docs/non-interactive-mode) | `exec --json` exposes events, `--output-schema` structures final results, default sandbox is read-only | Explicit sandbox, working directory, timeout and event parsing; no danger-full-access |
| [Playwright MCP](https://github.com/microsoft/playwright-mcp) | Apache-2.0; accessibility-based browser control; origin allowlists are not a security boundary | Independent browser profile per task; OS/container network and filesystem controls; do not reuse personal browser sessions |
| [Temporal Go SDK](https://github.com/temporalio/sdk-go) | MIT; v1.50.0 requires Go 1.26 and a Temporal service | Defer until multi-host execution or greater throughput warrants it |
| [LangGraph](https://docs.langchain.com/oss/python/langgraph/durable-execution) | MIT repository; checkpointing, resumption and human intervention; side effects still require idempotency | Do not add a Python orchestration runtime now; retain as a complex-workflow candidate |
| [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk/tree/v1.7.0) | Repository already uses v1.7.0; LICENSE transitions MIT → Apache-2.0 while some original contributions remain MIT | Reuse existing version and retain full upstream licensing; do not label simply MIT |

“Super-Agent” does not uniquely identify a repository. The provisional choice is maintained `superagent-ai/superagent` for optional safety capabilities, without claiming to implement another similarly named framework. A different repository URL requires a new license, interface and runtime review.

## Reproducible dependency candidates

Release commits were verified with GitHub `/commits/{tag}` and packages with npm registry. Lock transitive dependencies with lockfile integrity; never resolve `latest` at deployment.

| Purpose | Exact version | Immutable source |
| --- | --- | --- |
| Pi | `@earendil-works/pi-coding-agent@1.5.0` | [`f9a26365568127461c47a07a37dcb42c140a3ac5`](https://github.com/earendil-works/pi/tree/f9a26365568127461c47a07a37dcb42c140a3ac5) |
| Superagent SDK | `safety-agent@0.1.7` | npm `gitHead`: [`b53b3be8e1cb2ad903038ffd020071caa4a9d537`](https://github.com/superagent-ai/superagent/tree/b53b3be8e1cb2ad903038ffd020071caa4a9d537) |
| Codex CLI | `@openai/codex@0.167.0` | [`086ccc833bc9cf01024ad2dd6af7dbd421b6bf9a`](https://github.com/openai/codex/tree/086ccc833bc9cf01024ad2dd6af7dbd421b6bf9a) |
| Browser MCP | `@playwright/mcp@0.0.84` | [`be26c080edfae7c761db1e757c4aff9f6453b4d7`](https://github.com/microsoft/playwright-mcp/tree/be26c080edfae7c761db1e757c4aff9f6453b4d7) |
| Existing Go MCP | `github.com/modelcontextprotocol/go-sdk@v1.7.0` | [`bc72835f62eb94d0fb484439f886b6885b075f36`](https://github.com/modelcontextprotocol/go-sdk/tree/bc72835f62eb94d0fb484439f886b6885b075f36) |

Registry sources: [Pi 1.5.0](https://registry.npmjs.org/@earendil-works/pi-coding-agent/1.5.0), [safety-agent 0.1.7](https://registry.npmjs.org/safety-agent/0.1.7), [Codex 0.167.0](https://registry.npmjs.org/@openai/codex/0.167.0), [Playwright MCP 0.0.84](https://registry.npmjs.org/@playwright/mcp/0.0.84).

Superagent's GitHub latest release `node-v0.0.9` differs from npm stable; main contains `0.1.8-rc1`, so do not accidentally choose a prerelease. Playwright MCP 0.0.84 pins `playwright` / `playwright-core` `1.65.0-alpha-2026-10-30`; preserve and verify the matching browser version, and do not call this a stable Playwright release.

Observed upstream HEADs (research snapshots, not installation pins): Pi `7fd1ee05012259ab43882645117e2c9b40be75cd`; Superagent `c9e646271bf15cf7ea7b8e2de9de98008ea1099d`; Open-SuperAgent `d42261a2c38414c85b6815d345dac984cbe3953c`; Temporal SDK `72dabe87bba70ab346a4688c13b974dc181aa892`; LangGraph `5847733bcb186c26b32da5cc822eaf8a89deffeb`.

## Local capabilities and configuration

Only executable locations and versions were inspected; no credential contents were read. Runtime discovery must refresh this inventory.

| Local check | Observation on 2026-11-06 | Implication |
| --- | --- | --- |
| Node / npm | 24.21.0 / 11.19.0 | Satisfies Pi Node >=22.19.0 and safety-agent Node >=18.17.0 |
| Go | 1.27.1; repository go.mod specifies 1.25.0 | Local compilation ability does not justify raising the project minimum |
| uv / Python | uv 0.11.3; Python 3.12 available on PATH | Document tooling is possible; no Python orchestration service needed now |
| Pi | Absent from PATH | Install project-locally and verify; not currently available |
| Codex | PATH entry exists, but `--version` fails with missing darwin-arm64 vendor binary, ENOENT | Capability is broken; verify an alternative executable or repair a pinned local installation |
| Docker / Playwright CLI | Absent from PATH | Do not assume container isolation or a browser runtime exists |
| GitHub CLI | Present on PATH | Authentication and scopes require separate checks |

The current Codex chat's MCP/Skills/browser tools belong to the host application. A new daemon cannot be assumed to inherit those tools, accounts or approvals. Persistent deployment requires independently reproducible adapters, authorization and health checks. Record approved skill paths, versions/hashes and capabilities without copying host tokens, personal configuration or household documents.

Install exact dependencies in a separate adapter directory using `npm install --save-exact --ignore-scripts` and commit `package.json` / `package-lock.json`; use `npm ci --ignore-scripts` on a clean machine. Verify browser downloads, optional native binaries and postinstall requirements separately. Successful installation does not prove a live model call.

## Pi, Codex and MCP integration contract

Based on the [Pi CLI](https://github.com/earendil-works/pi/blob/v1.5.0/packages/coding-agent/docs/cli.md), [CLI integration](https://github.com/earendil-works/pi/blob/v1.5.0/packages/coding-agent/docs/cli-integration.md) and [SDK](https://github.com/earendil-works/pi/blob/v1.5.0/packages/coding-agent/docs/sdk.md):

- A Go worker can launch a fixed Node/Pi executable or call a Node adapter. Configure `createAgentSession()` with explicit tools, resources and sessions.
- JSON mode emits JSONL; failures/aborts may not set a nonzero exit status. RPC prompt acceptance is not completion: wait for `agent_settled` and inspect stop reason, usage and artifacts.
- `--tools read` alone does not remove MCP access. Isolated runs use `--no-mcp --no-extensions --no-skills --no-prompt-templates --no-context-files --no-approve`, then explicitly grant required capabilities. Tool restrictions are not a filesystem sandbox.
- Pi defaults include shell/file writing. Never use the real household-data root as its working directory; allowlist tools and environment variables, and do not load arbitrary repository extensions.

Codex workers should use JSONL, a structured result schema, an explicit directory and read-only/workspace-write sandbox. Record `turn.failed` / `error`; independently verify artifacts, commands and tests. Exit code zero alone does not prove completion. Pass prompts through stdin, avoid shell interpolation, and never inject every account credential into workers. [Official non-interactive documentation](https://learn.chatgpt.com/docs/non-interactive-mode)

Separate MCP discovery from execution: register schema, provenance, version, read/write classification, scopes and cost, then let Core authorize each call. Server annotations and tool-result text are not security guarantees; external content cannot increase privileges. HTTP MCP must validate token audience and boundaries instead of forwarding client tokens to arbitrary downstream services. [MCP security practices](https://modelcontextprotocol.io/docs/tutorials/security/security_best_practices)

## Proposed autonomy and durable execution

These are Atrium design recommendations, not claims about upstream implementations:

1. Separate capability from permission. L5 means end-to-end completion and verification within current authorization, not permission to send messages, purchase, delete, publish or export sensitive data.
2. Perception records need source IDs, timestamps, scopes, summaries/hashes and deduplication keys. Keep inferred interests and tasks proposed; separate confirmed facts from inferences.
3. Validate planner DAGs against JSON Schema and cap nodes, depth, concurrency, tokens, calls and elapsed time. Reject cycles and unknown tools.
4. Use transactional claims, leases, attempts, heartbeats, retry timestamps and parent-child relationships. Resume computation after lease expiry; ambiguous external side effects require reconciliation, not blind retry.
5. Outbox entries bind the exact operation, target, body/argument hash, evidence, risk and approval expiry. Changes invalidate prior approval; recheck authorization before execution, and make rejection/cancellation actually stop it.
6. Deliver artifacts with path/hash and verification commands/results. Show actual events, durations, costs, calls and failures on the dashboard; keep private data, credentials and full model reasoning out of public logs.
7. Execute sensitive operations through narrow adapters; approval must not grant unrestricted shell execution. Background watchers read only approved context, and automatically discovered work obeys the same budgets and policies.

## Acceptance gates to preserve

Record separate evidence for installation/version checks, startup without keys, live model calls, real MCP handshake/calls, controlled browser access, planning/DAG scheduling, crash recovery, retry limits, changed/rejected/expired approvals, actual authorized execution, artifact validation and daemon restart. Begin real tasks with synthetic inputs and constrained directories before attaching approved personal context. Components without accounts/network authorization remain blocked/unavailable; mock success cannot stand in for the live loop.

This research verifies sources and local version probes only. Implementation and runtime acceptance belong in the delivery evidence. Long-term reliability requires continued observation; a short smoke test cannot prove 24-hour or seven-day stability.

## Same-day integration addendum

The [Agent adapter](../../adapters/agent/README.en.md) subsequently installed pinned Pi/Superagent dependencies and passed 21 protocol, isolation and failure-handling tests. Live Pi cloud access encountered HTTP 402 from the existing DeepSeek service; Superagent has no configured key, so cloud guard remains unvalidated. The bounded fallback adapter passed a live synthetic call through the host-bundled Codex CLI `0.163.0-alpha.11.1` using existing authentication. This is not acceptance of upstream latest `0.167.0`. npm audit reported zero known advisories, not a complete security audit. See [sanitized evidence](../../adapters/agent/evidence/2026-11-06.json).
