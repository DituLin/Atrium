# Atrium Agent

[中文](README.md) | English

Atrium Agent is a local task control service separate from Core. It observes explicitly configured context files and authorized Atrium MCP data, persists work, execution, approvals and artifacts in private SQLite, and provides an authenticated local operations console.

## Current boundary

This branch is under implementation and acceptance. It is not a completed autonomous steward. Implemented components include the ledger, dependency graph, bounded concurrency, leases/retries, human approval, private console, file perception, scoped MCP and draft/planning adapter protocols. Allowlisted HTTPS research, isolated browser reading and Atrium document parsers are integrated; the acceptance records in this directory define their scope. Live model, notification and deployment states are recorded separately.

[Selected project-file access](project-access.en.md) is implemented in current source but is not deployed to production `c15ff64`. That release retains 18 task profiles; source now has 19 with `project.snapshot`. A native read-only directory bookmark, selection digest, durable grant generation, dedicated certificate-pinned TLS 1.3 channel and final completion transaction jointly constrain observation. Real-project access, login recovery and stable cross-release signing do not yet have complete acceptance; synthetic tests and source capability do not mean production permission is enabled.

Model plans cannot grant permissions. Current model executors have no arbitrary shell, implicit MCP, user extensions or signed-in browser sessions. `delivery.review` approves local artifact delivery; it does not send email, publish a website or modify Core. Real external effects require separately controlled adapters and acceptance tests.

## Build and start

Use the Go version required by this repository and Node 22.19+ (Node 24+ remains recommended for the overall repository).

```sh
make build-agent
cd adapters/agent
npm ci
npm test
cd ../..
python3 scripts/agent/doctor.py
./bin/atrium-agent init --data-dir /path/to/private/agent --config /path/to/private/agent/config.json
./bin/atrium-agent serve --config /path/to/private/agent/config.json
```

Initialization refuses to overwrite configuration. The state directory must be 0700; the database and `dashboard.token` must be 0600. The console defaults to `http://127.0.0.1:8790`. Enter the local token after opening it. The browser keeps it in memory, never in URLs, localStorage or sessionStorage. Locking removes private content. API requests without the credential receive 401.

Use [`deploy/agent/config.example.json`](../../deploy/agent/config.example.json) as a reference. Paths must be absolute; example placeholders are not runnable. Never commit real configuration, tokens, model credentials or household artifacts.

## Perception, planning and execution

`sources` lists operator-selected text files; it does not recursively scan home directories. Reads are capped at 64 KiB and reject source-file symlinks. A content digest supplies the idempotency identity, so repeated observations do not create duplicate tasks. Priority comes from source configuration. `context.digest` extracts open Markdown items and saves a result with the source digest.

`mcp_config` references an existing private `home-mcp` configuration. The service reuses the MCP SDK and Core integration principal to read home status, authorized family members and up to 10 archive search results. Missing permission remains unavailable; permissions are never elevated. Observation clocks and temporary query references are excluded from change identity. Household data stays in private local state, outside public logs.

With `model_plans` enabled, file context can produce up to eight topologically ordered subtasks. Models can select only host-allowed tools. Subtasks start after their parent plan succeeds. Proposals are persisted before child creation and reused on retry. Independent subtasks run in the bounded worker pool.

A separate personal-context ledger records explicitly stated goals, preferences, facts and actions, with source lines, first/last observation timestamps and explained priorities. Removal, unreadability and explicit completion remain distinct. Database transactions prevent outdated plans and their unstarted children from running after source changes. Startup revalidates sources before starting workers. See [explicit personal context](context.en.md) for syntax and limits. By default only extracted open actions or explicit goals trigger plans. Set `plan_unstructured: true` on a selected source to request interpretation of ordinary text; model sharing still requires Outbox consent.

[Public-source monitoring](public-monitoring.en.md) continuously checks explicitly configured HTTPS sources: parallel collection, artifact verification, local change reports, accepted baselines and persistent next-check times. The dashboard shows cycles and pause/resume controls; three failed cycles request intervention through existing local notifications. This flow uses no model, private material, automatic installation or publication.

[Public evidence research goals](public-research.en.md) are deployed in fixed release `c15ff64`: accepted monitor evidence feeds persistent model planning, parallel analyses, field verification, bounded revisions and human-reviewed local delivery. The scope is selected package metadata, with recommendations remaining unverified. The production plan awaits Outbox consent for model disclosure; live-model end-to-end acceptance comes from an isolated temporary service.

Task levels describe the host tool’s delivery scope. A separate advancement assessment explains whether work can run automatically, must wait or needs human involvement: built-in collection defaults to L1, planning to L2, drafts and patch candidates to L3, and local human-reviewed delivery to L4. No built-in tool currently defaults to L5. Levels are neither completed acceptance nor permission for sensitive effects. See [task assessment](task-assessment.en.md) for categories, current wait reasons, historical compatibility and verification gaps. External or sensitive capabilities enter Outbox, with approval bound to exact parameters, policy and expiry. Sources, model text and web pages cannot approve themselves.

## Tools and models

- `context.digest`: extract open items from supplied text and write a verified artifact.
- `repo.inspect`: execute a fixed read-only Git status command in the configured workspace.
- `project.snapshot`: observe explicitly selected ordinary UTF-8 files through a separately authorized native companion and persist a complete, verified private artifact. Implemented in source, not deployed, and unavailable to the model planner.
- `atrium.snapshot`: read context through the existing permission-filtered MCP.
- `document.draft`: generate a draft through the configured Pi or Codex adapter.
- `task.plan`: generate and persist a bounded task graph.
- `research.fetch`: fetch bounded HTTPS content from exact allowed hosts, rejecting private and reserved addresses.
- `browser.inspect`: fetch under the same restrictions, then extract text in isolated Chromium with scripts and network disabled.
- `document.extract`: read operator-configured source IDs for TXT/Markdown/CSV/DOCX/XLSX; PDF requires a separately installed Atrium native parser helper.
- `development.snapshot`: read explicitly scoped files at a registered fixed repository commit without executing repository code.
- `development.propose`: after source-disclosure consent, generate structured changes for host static validation and delivery as a diff, manifest and candidate ZIP. This is an L3 intermediate artifact, without automatic tests or original-repository edits. See [development patch candidates](development.en.md).
- `development.test`: for sources explicitly configured with `go-stdlib-v1`, automatically test baseline and candidate in the dedicated VM and deliver a separate L3 report without modifying the original repository. See [isolated development tests](development-testing.en.md).
- `delivery.review`: verify all selected approved artifact hashes and create a local delivery receipt.

On the current branch, `document.draft` records a coverage manifest for direct dependencies: task identity, result digest, artifact SHA-256, limited provenance, and whether each body was included, truncated, omitted or nontext. All artifacts are integrity-checked first; text shares the 32 KiB prompt budget fairly, and binary bodies are excluded from model input. The task result stores `evidence_manifest`; coverage does not establish factual correctness or goal completion. This change is included in production release `c15ff64`. The updated model policy fingerprint superseded old consent and created a new pending review.

Model settings are injected into a separate process from a 0600 JSON environment file. Variables and Pi/Codex/Superagent setup are documented in the [adapter guide](../../adapters/agent/README.en.md). Processes have timeout and output caps; cancellation terminates the process group. Chat-session connector permissions are not automatically available to the daemon.

`model_data_policy` defaults to `approval`: `task.plan`, `document.draft` and `development.propose` enter Outbox before calling an external model. Consent shows the primary model and optional Superagent recipient, exact input, dependency results and hashes; unfinished dependencies defer consent. Changed parameters, dependency results or policy invalidate prior authorization. `operator-approved` applies only to explicitly authorized model/data scopes; it does not disable every human gate. Restart after changing model configuration or adapter code. Model-generated `research.fetch` and `browser.inspect` children additionally require consent for their exact URL, displaying all possible recipient hosts including allowed redirects. Approving a plan does not approve transmission of query parameters to a new URL; model output cannot remove this host-enforced gate.

Hourly execution limits are enforced transactionally and survive restart. Defaults are 24 attempts/hour, two workers and 120 seconds/task. Pi has an output-token cap. A hard Codex CLI token cap has not been verified; only time, output-byte and attempt limits are promised. Unknown cost is not reported as zero. `max_storage_mb` defaults to 1024 MiB across the database, WAL, artifacts, plans and logs. Exceeding it stops new perception and tool execution. It is an admission guard, not a hard disk quota: concurrent writes and ledger metadata can overshoot. Active tasks are capped at 2000; terminal history remains available through pagination. Service logs rotate at 10 MiB, with up to three old files retained for seven days.

## Human approval and console

The console includes Inbox, Outbox, tasks, runs, events, capabilities, artifacts and [background observations](observability.en.md). Configuration availability is separate from actual task-attempt evidence. The daemon records bounded metadata samples every minute; sampled coverage is not continuous health. The independent VM login service status is shown with freshness; page reads never start the VM. It supports task creation, cancellation, retry, approval/rejection, paginated history and artifact downloads. Task lease tokens are never sent to the browser. Downloads verify manifest size and SHA-256 and cannot read arbitrary file paths.

After `document.draft` or `development.propose` succeeds, periodic reconciliation creates a local delivery review, binding all four artifacts for development delivery. Sources with the fixed test profile first produce an isolated test report, which is bound to the same review. On macOS, `desktop_notifications: true` enables system notifications containing only a pending-decision count. Whether a banner appears depends on macOS notification settings. Outbox remains the authoritative decision record.

## Background service and migration

macOS uses a separate LaunchAgent without replacing Core:

```sh
python3 deploy/agent/install-launchd.py \
  --binary /path/to/release/atrium-agent \
  --config /path/to/private/agent/config.json \
  --log-dir /path/to/private/agent/logs
```

The installer refuses to replace an existing service with the same label. The Linux user-service template is [`deploy/agent/atrium-agent.service`](../../deploy/agent/atrium-agent.service); adjust installation paths. Pin runtime paths to a release directory. On migration, reinstall locked Node dependencies, update paths and local credential references; do not copy a source machine's login authentication as authorization for another host.

Use the [backup and restore tool](backup.en.md) for an online consistent SQLite snapshot, artifacts/plans and hash verification. Credentials and logs are excluded by default; configuration is saved separately as a sanitized template. Restore only targets a new directory. Never copy a live `.db` alone, as WAL transactions may be missing. Reconfigure local credentials and authorization after restore; never overwrite the Core database.

## Verification

```sh
make test-agent
python3 scripts/agent/e2e.py --binary /absolute/path/to/bin/atrium-agent
```

The end-to-end script uses synthetic data, real processes and HTTP to check discovery, deduplication, artifact hashes, authentication, approval gating, restart recovery, tamper rejection and local delivery. It does not validate real external publishing or replace 24-hour or longer observation.

See the [browser guide](browser.en.md) for configuration and network limits. If a proxy supplies synthetic DNS answers, `research_ips` may contain operator-verified public addresses only; HTTPS hostname verification remains enabled. Update configuration and restart when a pin expires instead of allowing private networks.

Related: [selected project-file access](project-access.en.md), [task assessment](task-assessment.en.md), [structured Atrium context](atrium-context.en.md), [isolated development environment](isolated-runner.en.md), [acceptance record](acceptance.en.md), [fixed-commit releases](../../deploy/agent/release.en.md), [ecosystem research](../research/2026-11-06-agent-ecosystem.en.md), [local capabilities](capabilities.en.md), [implementation plan](../plans/2026-11-06-atrium-agent.md).
