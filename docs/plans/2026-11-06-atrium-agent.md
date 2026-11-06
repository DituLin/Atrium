# Atrium Agent Implementation Plan

> Execution: subagent-driven development, independent components in parallel; integration and review owned by the primary agent.

**Goal:** Deliver a persistent, proactive local Agent service that discovers work from authorized Atrium context, plans bounded task graphs, executes available tools, validates artifacts, and routes consequential decisions through a human Outbox.

**Architecture:** A separate Go control plane and private SQLite database own Inbox, task DAGs, leases, policy, Outbox and audit records. Existing Core remains the authority for household data and scopes; access is through its integration API/MCP. Pi and Codex are replaceable bounded executors, never permission authorities.

**Tech Stack:** Existing Go module, modernc SQLite, official MCP Go SDK; pinned Pi Node SDK/CLI; authenticated loopback dashboard; launchd/systemd packaging.

## Decisions and alternatives

- Selected: small sidecar sharing the repository and Go dependencies. Keeps Core availability independent and allows incremental rollout.
- Rejected for initial implementation: replacing Core with a large external orchestration framework (migration and duplicated authorization); embedding arbitrary CLI workers in Core (larger failure and permission surface).
- Super-Agent names are ambiguous. Verify canonical upstream roles and licenses before selecting adapters. No unsupported claim of orchestrator integration.
- L1–L5 measures independence, not authority. Runtime policy uses trusted capabilities, effect/risk, available credentials, verification and budgets. Models cannot grant permissions.
- Private dashboard is distinct from the public paired TV client. Default bind is loopback with an independently generated bearer credential. Mutation requests reject cross-origin browser requests.
- Existing uncommitted HA documentation remains in the original checkout; this branch starts at its HEAD.

## Tasks and validation gates

1. **Research and inventory** — `docs/research/2026-11-06-agent-ecosystem*.md`, `docs/agent/capabilities*.md`, `scripts/agent/doctor.py`. Verify primary upstream sources, immutable refs, installed versions, actual CLI usability, and session-only versus service-available tools. Never export secrets.
2. **Durable control plane** — `internal/agentcore/`. First write tests for dedup, task policy, DAG dependencies, concurrent claims, stale lease fencing, expiry/retry, crash reopen, exact approval binding and cancellation. Implement private SQLite schema and atomic transitions. Run race tests.
3. **Execution and perception** — `internal/agentruntime/`. Bounded worker pool, heartbeat, shutdown, deterministic allowlisted artifact tools, source-file ingestion and authorized Core/MCP snapshots, context-derived priorities. Persist source identity and artifacts, independently verify result hashes. Test timeout, malformed input, traversal/symlinks, invalid provider output and restart.
4. **Ecosystem adapters** — `adapters/agent/`. Pin Pi and Superagent where their roles are verified; structured protocol, no inherited broad tools, bounded output/environment/deadline, explicit provider credentials. Exercise actual installed tools with synthetic data, record precise outcomes and remaining requirements.
5. **Control API and monitor** — `internal/agentserver/`, `cmd/atrium-agent/`. Authenticated Inbox/Outbox/task timeline/artifact view; approve/reject/retry/cancel. Test unauthorized requests, origin enforcement, stale decisions and real HTTP end-to-end flow. Inspect browser UI.
6. **Deployment and portability** — `deploy/agent/`, `docs/agent/README*.md`, root bilingual README links. Versioned example configuration with placeholder paths; doctor, launchd/systemd, backup/restore and rollback instructions. Start separate local service without replacing Core.
7. **Integration and audit** — real pipeline information discovery → classification → DAG → execution → verification → approval → delivery; duplicate observations, restart and failure retry. Run affected race tests, existing baseline tests, static checks and build. Record evidence without private data. Review against every user requirement before declaring completion.

## Delivery truthfulness

Implemented, tested with synthetic inputs, tested against real installed tools, deployed, and long-duration reliability are separate statuses. Do not claim the overall goal completed while provider access, core context integration, supervised effects or unattended background execution remain unverified. No real external messages or publication are authorized by a synthetic HITL test.

## Progress

- 2026-11-06: created isolated managed worktree and `codex/atrium-agent` branch. Inventory/research/architecture audit delegated.
- Baseline sandbox test attempt could not bind localhost test ports; rerunning with the necessary test permission. This is an environment restriction, not evidence of a product regression.
