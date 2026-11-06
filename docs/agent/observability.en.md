# Runtime observations and capability execution evidence

[中文](observability.md) | English

The dashboard's Observability and Tools views answer different questions: what the background process actually sampled, and which capabilities have real execution outcomes under the current policy. They are read-only monitoring: they do not create approvals, expand permissions, automatically probe tools or invoke models. This document describes the current branch implementation, not completed long-term production validation.

## Use

Connect to the local console, then open “运行观察” for process samples or “工具能力” for configuration and execution evidence. The dashboard reads `observation_report`, `capability_health` and `runner_environment` from the existing token-authenticated `GET /api/observability`, using the existing five-second page refresh cadence. Opening the page does not accelerate background sampling.

Monitoring data stays in page memory. Locking clears reports, capability evidence and details; late responses cannot repopulate them. A failed report request clears the previous report and displays a synchronization error instead of presenting stale data as fresh. Text nodes render metadata without interpreting it as HTML. The mobile layout retains all metrics and evidence access.

## What runtime observations mean

A separate loop, independent of business perception and task execution, samples every 60 seconds and takes an initial sample at startup. It stores statistical metadata, not file paths, source code, task inputs, model output or credentials. Retention is seven days and at most 10,080 rows. Cumulative pruning counts distinguish age and row-limit removal. `omitted_expired` counts out-of-window samples filtered from the report but not yet deleted; reading a report performs no cleanup. `truncated` indicates past pruning or current out-of-window filtering, not complete history.

- The latest sample contains an instance ID, process sequence, process/sample times, monotonic time, and task, approval, lease, delivery and execution-attempt counts at that instant. The rolling-hour run limit and exhaustion flag use the same boundary as the scheduler. A zero limit means no run-count cap is configured, not unlimited resources. Sampling does not consume runs. Success totals are not general health indicators; failures do not automatically make every capability unavailable.
- Latest sample age is computed against **report generation time**, avoiding browser clock differences. More than two target sampling periods triggers a delay message. Negative age explicitly indicates a clock anomaly and is not clamped to zero. Zero samples, missing fields and unmeasured metrics are shown as no samples or unknown.
- Process sampled coverage connects only adjacent samples from the same instance with consecutive sequences, wall and monotonic intervals both in `(0, 75 seconds]`, and no more than five seconds of disagreement. The report provides coverage, longest segment, uncovered intervals, largest gap, discontinuities and clock anomalies. Restarts, missing samples and clock anomalies are not backfilled as seamless operation.
- **Sampled coverage is not continuous uptime, business availability or a health SLO.** Faults can occur between samples, and a point observation cannot prove an interval was healthy. A failed storage measurement still records a process observation while explicitly marking its storage measurement incomplete.
- Storage counts are logical bytes of ordinary files in managed private state, not whole-disk usage, allocated blocks or remaining capacity. Scanning is bounded. Logical bytes are read during the scan while files can grow or rotate, so this is not an atomic total at one instant. An incomplete result represents only the measured portion. The report gives completeness and fixed error codes without private paths.
- Model cost, CPU and memory are not measured and appear as unknown, without estimates or fabricated values. This feature performs no network probes, notifications or model calls.

## Isolated VM environment status

The observations view separately shows the latest status written by the [VM login service](isolated-runner.en.md), observation age, and Docker, image and isolation checks. The API reads a bounded private status file without executing commands. Unconfigured, missing, invalid and records older than 180 seconds are distinct; timestamps over 30 seconds in the future are invalid. Previously ready checks cannot imply current readiness. The program hash is recorded version evidence, not live attestation by the page. Reads do not write the task ledger, clean status or change task permissions.

The VM's minute checks and Agent process metadata samples are independent mechanisms. VM readiness does not authorize real repositories, prove model availability or guarantee task success; a busy controller is not itself a VM failure. Logout, sleep or startup failure can leave stale records, which the dashboard never turns into continuous health evidence.

## What capability evidence means

Each capability separately reports configuration availability and its latest real terminal execution attempt under the current policy: `unknown`, `succeeded`, `failed` or `interrupted`. Configured availability does not prove installation, valid credentials or verified execution. Outcomes are historical observations, not live connectivity; failure may occur during input or prerequisite validation.

Expand evidence to inspect the current policy digest, latest attempt, last success, last failure, task/run IDs, completion time and completion sequence, and open existing task details for errors. The capability evidence API omits free-form errors to avoid disclosing sensitive content. Only records matching the current base capability policy digest count as current evidence. The latest record from another policy is explicitly labeled separately and cannot verify the current configuration. Older records without evidence identity are not backfilled as successes.

Unknown, failed and interrupted evidence does not change queue scheduling, allowed tools, autonomy levels or approval requirements; existing permission rules remain authoritative. One success cannot guarantee another, exhaustively test inputs or prove source code safe.

## Validation and limits

Browser acceptance uses a temporary private service and synthetic tasks. The actual sampling API and completed task records check the integration; explicit presentation fixtures separately exercise stale/future samples, empty reports, failed requests, partial storage, old policies and capability outcomes, together with lock clearing, late responses and mobile layout. Fixtures do not modify production state, probe real capabilities or call models. Long-term coverage, restarts, retention and recovery also require core/runtime tests and subsequent actual observation; a single browser acceptance run cannot establish long-term health.

Policy digests bind the relevant registered configuration, including document source and parser paths, repository and MCP configuration paths, browser runtime and network scope. Models and development snapshots also have their own bindings. This is not continuous detection of file contents, in-place credential rotation, executable installation or all host state. Content changes at the same path do not necessarily create a new capability evidence identity.

Run a repeatable elapsed-time check with:

```sh
python3 scripts/agent/observability-e2e.py --binary /path/to/release/bin/atrium-agent
```

The script starts a temporary synthetic service, waits for an actual minute of sampling, checks that observation continues when the attempt budget is exhausted, then restarts and verifies the new instance and discontinuity. It does not advance a fake clock, invoke a model or approve production work. It takes about one minute and cannot replace a 24-hour observation. Online backup/restore tests separately check that observations, retention counts and execution evidence survive recovery.
