# Read selected project files through a native companion

[中文](project-access.md) | English

This branch implements L1 `project.snapshot`: a native local companion holds read-only directory authorization and exports an operator-selected file list. The Agent checks bytes, SHA-256, task leases and grant generations before storing private artifacts. This is a time-bounded working-tree observation, not a fixed Git commit or atomic multi-file snapshot. It executes no project code, changes no project files and calls no external model. Production `c15ff64` does not yet include it; see the [acceptance record](acceptance.en.md) for actual native integration and deployment results.

## Scope and authorization

The first version registers one project with 1–8 explicitly selected regular text files, at most 8 KiB each and 32 KiB total. See the [native exporter guide](../../adapters/project-companion/README.en.md) for path, sensitive-name, symlink, hard-link, FIFO, UTF-8 and consistency checks. There is no default selection. Directory selection, file-list consent, local observation and external-model disclosure remain separate.

The native companion stores the directory bookmark. The daemon stores only the project ID, selection digest, paired identity and grant state, without the root directory or bookmark. The model planner cannot select this task kind. A dedicated 256-bit token can call only the configured project's companion channel; it cannot access the dashboard, create general tasks or approve Outbox entries. The dashboard token cannot substitute for the companion token. The companion uses a separate `https://127.0.0.1:<port>` channel with TLS 1.3. Pairing pins the SHA-256 of the server leaf certificate DER; the native client checks the certificate, validity period and IP during the handshake, before sending credentials or content. Proxies and redirects are disabled; the ordinary HTTP dashboard exposes no companion channel.

## Configuration and pairing

Merge this synthetic fragment into the existing private Agent configuration, replacing paths with local absolute paths:

```json
{
  "project_listen": "127.0.0.1:8791",
  "project_sources": [{"id": "example-project", "paths": ["Makefile", "go.mod"]}],
  "project_companion_file": "/path/to/private/agent/project-peer.json"
}
```

`project-peer.json` is a separate 0600 file in a 0700 directory, shaped as `{ "companion_id": "local-project-reader", "project_id": "example-project", "token": "<64 lowercase hex characters from 32 random bytes>" }`. The placeholder is not usable: generate a random token distinct from `dashboard.token`. Never commit credentials, pairing files or bookmarks, or put them in model input, command-line arguments or logs. Project IDs follow `[a-z][a-z0-9_-]{0,47}`.

`project_listen` must differ from the dashboard `listen`. Initial startup creates dedicated `server-cert.pem` and `server-key.pem` files (0600) in the private state directory’s `project-tls` subdirectory, valid for 90 days. Restart reuses the identity; expired, corrupt or incomplete material stops startup rather than silently rotating it. Certificate repair or rotation requires reviewing and importing a fresh pairing.

Restart the configured daemon before exporting its existing pairing. The exporter queries the private SQLite ledger read-only for an existing binding; it makes no network request, reads no dashboard token, creates no identity, changes no grant and restarts no service. The query includes live WAL data; a WAL-mode database without existing WAL/SHM files is rejected. SQLite coordinates reader locks in existing SHM, and concurrent sidecar changes cause rejection. This guarantees read-only business database access, not unchanged filesystem metadata. Export does not prove connectivity: the live connection still checks the pinned certificate and grant generation. Input files and the output parent must be private, paths must not traverse symlinks, and output must not exist:

```sh
python3 -I -B scripts/agent/project-pairing.py export \
  --config /path/to/private/agent/config.json \
  --output /path/to/private/new-project-pairing.json

deploy/agent/build-project-companion.sh --mode client \
  --output /path/to/new-project-companion-build
```

Open the built `Atrium Project Companion.app`, import the pairing through its native file picker, review the displayed project and file list, then select the project directory. The app retains the read-only OS grant; do not replace it with Full Disk Access. After configuration changes, restart the daemon, export/import the current pairing and review the new selection.

Building uses local Command Line Tools, Objective-C/Foundation/AppKit and ad-hoc signing. It downloads no third-party runtime and reads no signing private key. Stable upgrade signing is not established; new builds, permission restoration and login startup need separate acceptance. The app currently registers no login item; its connection expires within 30 seconds after exit.

## Operation and revocation

The dashboard's Tools view shows grant state, connection expiry and generation. “Read selected files” prefills a task form with the current generation; work is queued only after creating the task. Artifacts remain in the Agent's private directory and can be downloaded through the authenticated dashboard. They contain selected source text and are not public reports.

Every request binds a process instance, random request ID, task, run, project, generation, selection digest and deadline. One project observation may be in flight; the broker waits at most 15 seconds. Native file operations have cooperative deadlines and cannot forcibly interrupt a blocked kernel read. Expired or late responses cannot complete work. Waiting for an offline companion consumes no attempts and does not block other task kinds.

Pause and revoke through the native app. It distinguishes local stopping from daemon acknowledgment; an offline daemon is not shown as having confirmed a change. Grant generations increase durably, with current authority checked when claiming, renewing leases and completing transactions. Cancellation, revocation, scope changes or lease expiry prevent late responses from making old work succeed. Daemon restart clears connection validity and requires native reconnection. Revocation does not automatically erase historical local artifacts.

Backups retain task and grant history but exclude dedicated credentials, TLS identity and app bookmarks; restored configuration has no project scope by default. A historical `active` row cannot replace directory authorization and connection verification on a new machine. The complete personal steward, project understanding, patch application and external publication remain separate capabilities; file-observation acceptance does not establish them.
