# Isolated development test reports

[中文](development-testing.md)

This increment adds `development.test`, an L3 intermediate test report. It runs a fixed offline Go command against a registered baseline and a validated candidate in the dedicated VM. It does not apply changes to the original repository, publish a PR, establish complete coverage, or automatically mark a goal L5. Live acceptance is recorded separately from implementation and unit tests.

## Operator configuration

Install the [isolated runner](isolated-runner.en.md) and start its VM first. Configure fixed, absolute paths and a selected source:

```json
{
  "runner_root": "/absolute/private/agent-runner",
  "runner_python_path": "/absolute/path/to/python3",
  "runner_adapter_path": "/absolute/release/deploy/agent/runner-job.py",
  "task_timeout_seconds": 360,
  "development_sources": {
    "synthetic-math": {
      "path": "/absolute/private/synthetic-repository",
      "commit": "<full-fixed-Git-commit>",
      "files": ["add.go", "add_test.go"],
      "allowed_creates": [],
      "test_profile": "go-stdlib-v1"
    }
  }
}
```

The profile accepts at most eight scoped Go files, 8 KiB per file and 32 KiB total. At least one baseline `_test.go` file is required; every existing test file must remain byte-identical and new test files are rejected. Imports with external domain paths, relative paths and cgo are rejected; this is not full dependency resolution. The runner supplies a fixed module file and disables downloads. Missing dependencies and compile errors remain failed command outcomes. Build tags, platform selection and a test file's presence do not prove that useful tests ran.

The runner command is fixed: `go test -json -count=1 -timeout=180s -mod=readonly ./...`, with a host-enforced phase deadline, one CPU, 512 MiB memory, 128 PIDs, no task networking, no host mounts and a read-only root. Source enters through a bounded host-generated tar stream. Only validated in-memory files are streamed; the candidate ZIP is never extracted or executed on the host. Output is limited to 64 KiB per phase. See the runner guide for the pinned image and remaining isolation limits.

## Task and human-review flow

A successful proposal for an opted-in source automatically creates a dependent `development.test`. A direct task may also select `{"repository_id":"synthetic-math","profile_id":"go-stdlib-v1"}` and depend on exactly one successful proposal, optionally alongside its plan. The host finds and verifies that proposal's original snapshot, checks all four artifact hashes, rebuilds the candidate, and binds the request to exact baseline/candidate bytes. Task input cannot choose commands, executables, image, container flags, paths or credentials.

The original proposal manifest remains `static_validated` / `unverified`. A separate report includes the request/image/profile digests, job identity, original manifest, bounded baseline/candidate output and output hashes, exit status, termination reason and confirmed cleanup. `command_passed` means the candidate's fixed command exited zero, without OOM/termination and with cleanup confirmed. It does not prove all desired behavior or trustworthy stdout. Assertion failures, compilation errors and missing dependencies may all produce `command_failed`; inspect the bounded log. Timeouts, OOM and infrastructure failures are not a passing result.

The automatic delivery review waits for this report and binds it together with the original four proposal artifacts. A completed report can describe failure or uncertainty; the reviewer must inspect its outcome. Approval produces a local receipt only. Production model-source disclosure still has its own earlier Outbox gate. Stale source generations cannot start new tests and do not stop unrelated delivery candidates from being processed.

## Durable ownership and recovery

The ledger reserves a unique job against the current task run and lease before invoking the controller. Job metadata contains no source, credential or log body. A persistent random installation identity, request digest and profile/image identity bind container names and labels. While a job is active, new task claims are conservatively paused; existing tasks and heartbeats can finish. The dashboard shows active jobs, task advancement reasons, run linkage and downloadable reports.

The controller uses a private global lock and a separate session supervisor. If the Agent process dies, the supervisor keeps enforcing its deadline and cleaning owned containers. Before Docker creation, the controller durably records the creation intent. Cleanup requires a successful Docker query and exact identity matching; an unreachable Docker daemon is not evidence of absence. An unresolved creation request cannot be called cleaned merely because a container is not yet visible.

Startup attempts cleanup before workers start. Periodic perception retries jobs past their deadline. Before that deadline, it can also attempt cleanup when the exact owning task and run have succeeded, failed or been cancelled, or their running lease has expired. A matching run with a live lease is not cleaned early. Neither the deadline nor lease expiry clears a reservation by itself: the controller must confirm cleanup of owned containers. Unconfirmed cleanup keeps the job active and blocks new claims. Cleanup does not rerun the old job, increment task attempts or invent success. After the reservation is cleared, an expired local task may start a new attempt under existing lease-recovery rules, attempt limits and budgets; cancelled tasks are not revived. Core metadata retains at most 512 records, pruning expired closed history toward 256; run history retains the job identifier. The controller separately caps its sidecar records at 512, retaining at most 256 expired confirmed terminal reports, with a 4,096-entry scan limit and 256 KiB per file. Unknown/unexpired records are not pruned. Interrupted atomic state-file temporaries are narrowly recognized; concurrent cancellation temporaries are retained within the scan budget. This separate runner scope and VM health are not included in the Agent state-directory disk admission guard.

Runtime binds cleanup to the same runner configuration and code fingerprint. If a job is unresolved, do not replace its runner root, controller or image and treat an empty replacement VM as cleanup evidence. Restore the prior trusted configuration to resolve that job first. Before migration or release replacement, confirm there are no active jobs; avoid running two restored copies of one ledger against the same runner. A changed root requires fresh configuration and acceptance. Starting the Agent does not itself install or start the VM.

## Synthetic live acceptance

```sh
python3 scripts/agent/development-runner-e2e.py \
  --binary /absolute/release/bin/atrium-agent \
  --model-adapter /absolute/release/adapters/agent/run-codex.mjs \
  --model-env /absolute/private/model-env.json \
  --runner-root /absolute/private/agent-runner \
  --runner-adapter /absolute/release/deploy/agent/runner-job.py
```

This uses fictional arithmetic source and unchanged tests, a temporary service, live model generation, actual VM execution and script-simulated approvals. It checks failed baseline, passing candidate, unchanged source, output/artifact hashes and exact report binding to the local delivery. It never approves production Outbox entries. It does not establish arbitrary-project, household-data or long-term unattended acceptance.

The 2026-11-07 live run passed with four tasks in the delivery flow, plus one recovery probe (five tasks/five runs total). The probe killed the temporary Agent while Docker reported the baseline container running, restarted it, cancelled the probe and verified both owned containers absent, cleanup recorded and exactly one attempt. See [sanitized evidence](evidence/development-runner-2026-11-07.json).
