# Development patch candidates

[中文](development.md)

Optional `development.test` now implements a separate [isolated test report](development-testing.en.md), requiring an explicit fixed test scope. The proposal’s static manifest described here remains unverified and is not rewritten by later tests. | English

This phase implements `development.snapshot` and `development.propose`: read explicitly scoped files from a registered repository at a fixed commit, obtain source-disclosure approval, ask the configured tool-free model for structured changes, then have the host generate a patch, manifest and candidate archive. This is an **L3 intermediate deliverable**, not a coding worker that runs tests, changes the original repository or opens PRs automatically. This document describes the current branch implementation; it does not claim deployment or authorization for private repositories.

## Configuration and use

An operator registers sources in private Agent configuration. The path requires existing OS and user authorization. The commit must be a full lowercase hexadecimal SHA (40 or 64 characters), never a branch name. This synthetic example requires a reviewed fixed commit and file scope:

```json
{
  "development_sources": {
    "synthetic-repo": {
      "path": "/absolute/authorized/synthetic-repo",
      "commit": "<full-reviewed-commit-sha>",
      "files": ["src/greeting.go"],
      "allowed_creates": ["src/greeting_test.go"]
    }
  }
}
```

This version supports conventional repositories with a real `.git` directory. Linked worktrees, bare repositories, symbolic repository/object paths, object alternates and executable/symlink/submodule source entries are rejected. The host uses a private Git configuration, verifies commit/tree/blob object hashes and checks case aliases along selected paths; it does not load repository hooks or read uncommitted files.

Repository IDs match `[A-Za-z0-9][A-Za-z0-9_-]{0,63}`. Check capability availability in the dashboard; proposals also require a configured model. Model context also includes metadata such as registered source IDs, available capabilities and allowed web hosts, without local paths or credentials. The planner cannot select commits, files or commands.

1. Create `development.snapshot` with advanced JSON `{"repository_id":"synthetic-repo"}`. The host reads files from the fixed commit and saves a downloadable snapshot without executing repository code.
2. Use the completed snapshot's “基于此快照生成补丁候选” action, or create `development.propose` and select a completed snapshot for the same repository. Supply `{"repository_id":"synthetic-repo","goal":"Fix the synthetic greeting"}`. Goals are limited to 4096 UTF-8 bytes.
3. In Outbox, inspect the exact goal, recipients and dependency evidence. Download the snapshot to review **the actual source to be shared**. Approval permits sending that snapshot, file-hash manifest and goal to the configured model, and to the safety service if enabled. Approval to plan does not authorize source disclosure.
4. Download all four proposal artifacts: review notes, unified diff, JSON hash manifest and candidate ZIP. The dashboard shows actual artifact paths, which may use content-hash filenames. Delivery review includes all four artifacts and creates a local receipt after verification. It does not authorize applying changes to the original repository, executing code, sending messages or publishing.

Model plans contain at most 8 steps. Each `development.propose` must depend on exactly one earlier `development.snapshot` step for the same repository; the host additionally attaches the planning parent. UI selection checks are only assistance: the host revalidates permissions, dependencies, provenance and artifact integrity.

## Boundaries and result interpretation

The model uses the existing `draft` protocol, returning text strictly containing `{"changes":[{"path":"src/greeting.go","operation":"update","base_sha256":"<original-sha256>","content":"complete replacement text"}]}`. Updates are limited to snapshot files and must match original SHA-256 hashes. Creates require exact `allowed_creates` paths and omitted or empty `base_sha256`. The host rejects unknown fields, deletion, renaming, permission/link/binary operations and proposals with no actual change. Model-authored diff text grants no path permissions.

Limits are 8 snapshot files, 8 allowed create paths, 8 changes and 8 resulting files. Each file is limited to 8 KiB; snapshot, proposed content and result totals are each limited to 32 KiB. The complete model prompt includes the goal, hash manifest and protocol and has a separate 32 KiB cap; excess fails before model invocation without truncating source. Paths use a conservative ASCII relative-path subset, rejecting case aliases, traversal and prefix collisions. Dependency manifests, CI, credentials, Agent instructions, executable scripts and other sensitive paths are excluded in this phase.

A successful manifest reports `validation: static_validated` and `verification: unverified`. This covers static shape, scope, baseline hashes, result-tree and diff checks, not compilation or tests of generated code. Test files can be proposed but are not run. Candidates are constructed only in memory; the original repository remains unchanged. Ordinary files in the ZIP have mode 0600. There is no general shell, automatic dependency installation, TCC bypass or original-repository apply endpoint. Running tests or applying patches requires a separate isolated executor and explicit authorization in a future phase.

Path protection does not prove that source contains no secrets or malicious content. Registering file scope and reviewing actual source disclosure remain necessary. Approval binds concrete evidence and policy; source or configuration changes require revalidation.

## Validation scope

Protocol tests cover registered IDs, available capabilities, matching snapshot dependencies, unauthorized fields and UTF-8 budgets. Real Chrome against a temporary local service verified source-disclosure text, complete-evidence access, rejection of missing/mismatched snapshot selections, and lock, mobile-layout and personal-context regressions. Development UI tasks and approvals use explicit synthetic presentation fixtures, without a real model call or approval for private source. Synthetic kernel Git tests check diff interoperability. None of these imply execution of tests for model-generated code or production deployment validation.


## Live synthetic patch loop

On 2026-11-07, `scripts/agent/development-e2e.py` ran an actual temporary daemon and the existing Codex adapter against a newly created fictional arithmetic repository. It completed snapshot → source-sharing gate → proposal → four verified artifacts → local-delivery gate → receipt, with three tasks/runs and two script-simulated approvals. Restart preserved the pending disclosure, and the registered repository stayed unchanged. See the [sanitized evidence](evidence/development-2026-11-07.json).

An independent foreground verifier accepted only the exact known-safe arithmetic source modulo whitespace before executing fixed Go tests in a new copy. The original test failed, the patch applied, and the corrected test passed. This demonstrates interoperability and that specific repair; the daemon still reports `verification: unverified` and has no general isolated runner. The script never executes arbitrary model-generated code.

```sh
python3 scripts/agent/development-e2e.py \
  --binary /path/to/atrium-agent \
  --model-adapter /path/to/release/adapters/agent/run-codex.mjs \
  --model-env /path/to/private/model-env.json --node /path/to/node
```

Source snapshots and candidate files are private artifacts retained in the Agent state directory and included in artifact backups. Removing a source registration invalidates future model policy but does not delete historical artifacts or backups. These checks do not establish private-source authorization or production readiness for arbitrary repositories.
