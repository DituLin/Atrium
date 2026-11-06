# Continuous public-source monitoring

[中文](public-monitoring.md) | English

This feature turns operator-configured public HTTPS sources into a continuing objective. When due, the background service fetches every source, generates a local report, verifies its evidence, advances the comparison baseline and schedules another cycle. Acceptance completes one cycle, not the continuing objective; it does not establish general L5 autonomy. This page describes the current branch implementation. See [acceptance records](acceptance.en.md) for actual deployment and runtime evidence.

## Configuration and scope

Merge the [public monitoring configuration fragment](../../deploy/agent/public-monitor.example.json) into the existing private configuration. Preserve other needed entries in `research_hosts`; do not replace the entire configuration with this fragment. It contains public project URLs and a synthetic objective name, without authentication. Restart the Agent process after editing trusted configuration. The dashboard cannot add URLs, change configuration or expand network scope.

- A database retains at most 16 objective identities, including retired ones; each objective has 1–8 sources. IDs contain 1–48 lowercase letters, digits, underscores or hyphens and start with a lowercase letter. Repeatedly replacing IDs cannot bypass retention: reaching the identity limit produces an explicit error. Automatic identity archival is not implemented.
- Sources are exact HTTPS URLs of at most 4,096 bytes, using the default port or 443, without user information, query parameters or fragments. Hosts must be in `research_hosts`. Existing transport checks still validate DNS, public addresses and each redirect. Source content cannot grant permissions.
- `interval_seconds` is 300–604800; the example uses 21600 (6 hours). `priority` is 0–100. Perception polling, queueing, execution budgets and downtime can delay a due cycle. The installed service defaults to `poll_seconds: 300`; a deadline does not mean immediate execution or sampling on a wall-clock boundary.
- Each response must be complete, nonempty UTF-8 text of at most 64 KiB. Truncation, read errors or mismatched evidence cannot establish a successful baseline. This feature does not use browser authentication, private MCP archives or model services, and does not read personal context.

The example selects metadata in two official repositories: [Pi package.json](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/package.json) and [Superagent TypeScript package.json](https://github.com/superagent-ai/superagent/blob/main/sdk/typescript/package.json). `main` is a mutable observation target, not a pinned release. Existing [2026-11-06 research](../research/2026-11-06-agent-ecosystem.en.md) recorded Pi `1.5.0` and Superagent `main` at `0.1.8-rc1`, while this project's pinned installation is `safety-agent@0.1.7`. That historical record does not guarantee the latest version at the next observation. Prereleases, branch-content changes and stable upgrades are distinct; this feature does not rank versions or install dependency updates.

## Execution and acceptance

The host scheduler first persists a cycle, then creates L1 `public.monitor.fetch` tasks for its sources and one L3 `public.monitor.report` task depending on all source tasks. Deterministic cycle source keys allow recovery of the same tasks after interruption between creation and binding. The dashboard's ordinary task creation API cannot construct these host-only kinds.

Deterministic code generates the report without model planning or inference. Each source records requested and final URLs, retrieval time, byte count, SHA-256, task/run IDs and a raw-response artifact. The report describes `initial` (first baseline), `changed` (at least one content hash changed) or `unchanged` (all hashes match). Formatting, whitespace and temporary upstream text can change hashes. These outcomes do not prove a release, security, compatibility or project correctness. Sources are fetched separately, not as an atomic cross-project snapshot.

Acceptance requires complete successful coverage, matching task identities and dependencies, report evidence consistent with task results, and verifiable source/report artifacts. The runtime rereads artifacts to verify their actual bytes. The core rechecks task and execution records in one transaction and advances the entire baseline atomically. Failure advances no source baseline. The next normal deadline is the acceptance time plus the configured interval; missed historical cycles are not invented.

Download local reports through task details. Fetching public pages sends ordinary HTTPS requests to their hosts, without personal data or credentials; returned content is stored as untrusted reference material. Reports do not execute page instructions, modify code, install updates, send external messages or publish content. External communication, publication and later sensitive actions still need their own permission and Outbox flow. Successful monitoring grants no additional authority.

## States, failures and human intervention

| Objective state | Meaning |
| --- | --- |
| `active` | Continuing objective enabled, awaiting its deadline or current cycle |
| `paused` | Explicitly paused; reloading identical configuration does not resume it |
| `needs_review` | Three consecutive cycles failed; automatic new cycles stop |
| `retired` | Removed from trusted configuration; history is retained |

Cycles move through `pending` and `running` to `accepted`, `failed` or `superseded`. `accepted` verifies only that cycle. `superseded` means a configuration generation or control-state change invalidated the old cycle. Individual tasks may retry under existing task policy before their terminal failure counts as a failed cycle.

After the first and second consecutive failures, another cycle becomes eligible after `min(interval_seconds, 300)` and `min(interval_seconds, 600)` seconds respectively. The third failure sets `needs_review` and removes the next deadline. Successful acceptance resets the failure count. Fixed failure codes are `source_failed`, `report_failed`, `artifact_invalid`, `verification_failed` and `execution_interrupted`. Diagnose them using linked task details; not every failure means the upstream service is unavailable.

The dashboard's public monitoring view shows objective state, cycle history, source/report task links and pause/resume controls. Pausing invalidates the current cycle. A request already sent cannot be recalled, but its old result cannot advance the baseline. After inspecting the error and repairing networking or trusted configuration, explicitly resume a `paused` or `needs_review` objective. Resume clears the failure count and permits scheduling again; it changes neither URLs nor permissions and does not prove the fault is fixed. Retired objectives cannot be resumed through the dashboard: add them back to trusted configuration and restart.

`GET /api/public-monitors` supports cycle pagination with `monitor_id`, `before` and `limit` (1–128; default 64). `POST /api/public-monitors/{id}/pause` or `/resume` requires the current `{"generation": N}`. An obsolete generation returns a conflict; refresh and reconsider. All endpoints require the existing API token, and mutations require same-origin requests. Locking the dashboard clears monitoring data; late responses cannot repopulate it.

The configuration digest binds title, sources, interval, priority and the fixed evaluator. Configuration changes, removal/readdition and pause/resume advance the generation. Old cycles cannot validate new scope. Configuration changes clear the comparison baseline to prevent comparisons across scopes; pausing and resuming identical configuration can retain the last accepted baseline. Reloading identical configuration does not clear `paused` or `needs_review`.

## Persistence and verification limits

Objectives, cycles, task bindings and baselines use additive tables in the existing SQLite schema 3. Opening an older schema 3 database creates these tables. Cycle retention is at most 128 per objective and 512 globally, preserving active and last accepted cycles. Pruning cycles does not delete task history. A complete SQLite [online backup](backup.en.md) includes these tables without copying new credentials. The cycle limit is not a total disk limit; raw artifacts remain subject to existing storage budgets.

Core tests cover concurrent/restart idempotency, generation isolation, complete evidence and timestamp boundaries, rejection of mismatched hashes and duplicate/missing sources, transactional rollback, failure backoff, pause/resume, retention limits, and a consistent SQLite copy restoring task bindings after tables are added to a legacy database. Fixtures are synthetic; these tests do not demonstrate long-term availability of real sources or continuous uptime.

```sh
go test -race ./internal/agentcore -run TestPublicMonitor -count=1
```

Real HTTPS, dashboard interaction and deployment checks have separate acceptance evidence. Future source availability and sustained scheduling require actual subsequent observations. A displayed next deadline is not a promise of future success.
