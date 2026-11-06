# Agent backup and restore

[中文](backup.md) | English | [Agent guide](README.en.md)

`scripts/agent/backup.py` is an implemented local backup tool using the Python 3.11+ standard library on POSIX systems. It pins a read snapshot with SQLite's online backup API while the running Agent continues writing, then checks database integrity and artifact hashes. The tool does not stop or restart services or change service configuration.

## Included data

| Content | Handling |
| --- | --- |
| SQLite tasks, runs, Inbox/Outbox, events, policies and delivery queue | Complete database snapshot, preserving every table, index and trigger; Agent database schemas 1, 2 and 3 are supported |
| `artifacts/` and `plans/` | Regular files in flat directories; symlinks and nested directories are rejected; unpublished `.pending-*` staging files are ignored |
| Configuration | Generates `config.template.json`, retaining only validated worker count, polling interval, timeout and hourly execution budget; other settings use restricted defaults |
| Dashboard token, model environment files, login credentials, logs and other state-directory files | Excluded |
| Source documents, Core database, Git repositories, executables and Node dependencies | Excluded; deploy these separately on the destination machine |

Every artifact referenced by a task or run in the snapshot must exist and match its recorded size and SHA-256. Resources are scanned after the database snapshot, so the package can include newly published immutable artifacts that the snapshot does not reference. The database remains consistent at one point in time. Files that change during copying cause backup failure rather than a successful package.

**Backups still contain private tasks, inputs, results, plans and approvals.** Excluding credential files does not sanitize private database content; credentials embedded in task content would remain in the backup. Keep backups in protected storage and out of Git. SHA-256 detects corruption; it is not a package signature. Restore only backups from trusted storage.

## Online backup

Run from the repository root. All paths below are placeholders. The source state and backup parent directories must exist; the final backup directory must not exist and must be outside the source state directory.

```sh
python3 scripts/agent/backup.py backup \
  --state /absolute/private/agent-state \
  --output /absolute/private/backups/agent-2026-11-06
```

Success output contains only the operation, file count and database schema/task/run counts, without content or credentials. The package contains `agent.db`, `artifacts/`, `plans/`, `config.template.json` and a `manifest.json` written last; empty resource directories may be absent. The manifest records UTC time, paths, byte counts, SHA-256 and database counts. Do not copy a live `agent.db` directly: recent transactions may still be in its WAL.

Directories must have mode `0700`, and participating regular files must have mode `0600`. Newly created directories and files use those modes. Limits are 16 MiB per resource, 512 MiB for the database, 1 GiB total file bytes, 10,000 manifest entries and a 4 MiB manifest. Each SQLite backup or integrity validation has a 60-second deadline. Exceeding a limit fails; adjust storage and retention before retrying.

If configuration lives outside the state directory, the tool does not read it and generates default settings. Even when `config.json` exists inside the state directory, credential paths, source paths, model destinations and research hosts are excluded. The template resets model data policy to `approval`, disables automatic model plans, Atrium perception and desktop notifications, and clears external sources.

## Verify and restore into a new directory

```sh
python3 scripts/agent/backup.py restore \
  --backup /absolute/private/backups/agent-2026-11-06 \
  --state /absolute/private/agent-restored
```

The destination must not exist and must be outside the backup. Before creating it, restore validates manifest structure, duplicate paths, traversal, symlinks, permissions, every hash, SQLite integrity, database counts and artifact references. Failed verification leaves the destination absent. Copying verifies hashes again; failure removes only the newly created directory. Existing state is never overwritten.

Restore writes `config.template.json` with `data_dir` set to the new directory and creates `restore-report.json`. It does not restore tokens, create a ready replacement `config.json`, or start a service.

Before starting:

1. Deploy a compatible Agent binary and locked adapter dependencies on the destination machine, following the [Agent guide](README.en.md).
2. Use the restored template as the starting point for a new configuration. Configure local absolute paths, source IDs, model/MCP credential references and research allowlists. Keep private configuration at `0600` and reconfirm the scope of model data authorization. Do not copy another machine's login files to bypass authorization.
3. Stop the original service before switching, or explicitly isolate both instances' sources and external operations. Restoring rewinds the ledger; it cannot undo external actions performed after the snapshot. Reconcile these actions before resuming to prevent duplicate execution.
4. Review queued tasks, pending Outbox approvals, failures and the delivery queue, then start with `atrium-agent serve --config /absolute/private/agent-restored/config.json`. When no token exists, the service generates a new private dashboard token; the old browser credential no longer applies.

The restored database retains existing leases and execution state for the normal runtime recovery mechanism. The tool does not mark tasks successful, bulk-retry tasks or approve pending actions. Approvals remain subject to current capability policy, expiry and dependency-result checks. Do not run multiple services against the same restored directory.

## Validation and maintenance

Synthetic validation on 2026-11-06 through 2026-11-07 covered 12 tests: concurrent WAL writes, complete restoration, schema 2 delivery-queue preservation, complete schema 3 context source/item restoration, credential/log exclusions, corrupt files/databases, traversal, duplicate manifest entries, symlinks, size bounds, missing artifacts and refusal to overwrite. A real temporary Agent process executed a task, took an online backup, stopped, restored into a new directory and restarted. Task/run/artifact state survived, actual context-table rows matched exactly before restart, and the dashboard token changed. This test uses no external model or real household data; it is not a substitute for sustained disaster-recovery exercises.

```sh
go build -o /absolute/test-bin/atrium-agent ./cmd/atrium-agent
ATRIUM_AGENT_TEST_BINARY=/absolute/test-bin/atrium-agent \
  PYTHONDONTWRITEBYTECODE=1 \
  python3 -m unittest discover -s scripts/agent -p 'test_backup.py'
```

Without `ATRIUM_AGENT_TEST_BINARY`, the real-process recovery test explicitly skips while the other tests run. Failures return a stable error code and nonzero status. Retain the original state and trusted backup, diagnose the error, and retry into a new destination. Future database schemas require validator changes and recovery tests; do not bypass the version check.
