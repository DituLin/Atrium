# Atrium Agent acceptance record

[中文](acceptance.md) | English

Started: 2026-11-06; deployment record updated through 2026-11-07. This record separates implemented behavior, live verification and outstanding work. Short tests are not a long-running reliability guarantee. Public fixtures are synthetic; private configuration and artifacts are outside the repository.

| Module | Verified | Limits or outstanding work |
| --- | --- | --- |
| Persistent task center | SQLite transactions, idempotent discovery, L1–L5 capability caps, dependencies, bounded concurrency, leases/recovery, retries, cancellation and history pagination | Single host; no distributed scheduling |
| Human approval | Parameters, policy, recipient and dependency-result hashes are bound to consent; dependencies defer approval; rejection, expiry and renewed approval after change | External sending/publishing adapters are not implemented; `delivery.review` creates a local receipt only |
| File perception and context | Explicit sources, evidence ledger, states/deadlines, explainable priority, plan triggers, revision binding and legacy-task migration | No whole-home scan; explicit Markdown rules do not provide arbitrary natural-language understanding or complete personal long-term memory |
| Atrium MCP | Existing MCP SDK and permission filtering reused; scoped-read and change-deduplication tests | The old credential returned 401; the user approved a new restricted 90-day identity. Real TLS/MCP perception and denial checks passed; archive coverage remains partial (below) |
| Pi | Pinned SDK installed; actual SDK against a synthetic streaming provider validates plans, drafts, timeout and truncation | Existing DeepSeek account returns HTTP 402; Pi cloud-model availability is not established |
| Codex | Live synthetic call using an already authorized CLI; plan→dependent subtasks→draft→human gate→local delivery succeeded | Approvals were simulated by the synthetic test script; no real household material was sent. Hard token quota unverified; cost unknown |
| Superagent | Pinned safety SDK, protocol, rejection and missing-key tests | Service key unavailable; cloud guard not validated or counted as active protection |
| Research/browser | Official MCP document fetched over HTTPS; Pi GitHub page read; real Chrome isolated rendering passed | Exact-host/public-address restrictions, page scripts disabled; no personal authenticated sessions or arbitrary interactions |
| Repository inspection | Fixed read-only Git command and tests passed | In the actual LaunchAgent, the Documents project blocks at getcwd/open while terminal execution succeeds. Background path disabled pending system-access confirmation; not counted as live deployment success |
| Documents | Synthetic DOCX/XLSX/CSV and actual native PDF helper passed; host project guide extraction succeeded | PDF needs native helper installation; uncertainty preserved; not every Office/PDF variant is covered |
| Console | Real desktop/mobile browser, lock race, approval, downloads and history checks passed | Loopback only; no remote multi-user authorization system |
| Background service | Separate macOS LaunchAgent started; real local tasks succeeded; history survived restart | No 24-hour or longer observation yet; Linux template not deployed in this run |
| Resources | Transactional attempt budget, worker/time/output caps, rotating logs and disk admission guard | Not hard OS disk/CPU/memory quotas; same-user processes are not container isolation |

## Reproducible validation

```sh
GOCACHE=/path/to/private/go-cache go test -p 2 ./...
make test-agent
ATRIUM_BROWSER_E2E=1 ATRIUM_BROWSER_CHANNEL=chrome npm test --prefix adapters/agent
python3 scripts/agent/e2e.py --binary /path/to/release/atrium-agent
python3 scripts/agent/dashboard-smoke.py \
  --binary /path/to/release/atrium-agent --browser-channel chrome \
  --playwright-module /path/to/release/adapters/agent/node_modules/playwright
```

For the optional live-model loop, append `--model-adapter /path/to/release/adapters/agent/run-codex.mjs --model-env /path/to/private/model-env.json --node /path/to/node` to `e2e.py`. It submits only built-in fictional material and explicitly simulates consent, without approving production Outbox entries. Run browser and full Go regression sequentially to avoid load-induced timeout noise.

Tests cannot replace user authorization. Household reads, new data recipients, external sending and publishing require applicable authorization and separate live acceptance. Next: authorize household identity, enable proactive planning within approved data scopes, observe background recovery/resource use, then add controlled external executors incrementally.

## Context increment validation (2026-11-07)

Commit `4bec9c7` adds schema-3 explicit context with original evidence, state, deadlines and priority reasons; plans and children bind the source generation. Changed, removed or unreadable sources invalidate old consent, and startup revalidates sources first. Model-generated web requests have a separate Outbox gate. This does not establish real household integration or arbitrary natural-language understanding.

Full Go regression, Agent race tests, Go vet, 20 Python tests (including actual schema-3 service backup/restore) and seven release-boundary tests passed. Actual desktop/mobile Chrome checks verified six synthetic observations, conflicting evidence, source deletion, locking races and zero JavaScript errors. The live synthetic Codex loop again completed six tasks/six runs, including four model-workflow tasks, three script-simulated approvals and verified hashes for every artifact. Test approvals did not affect the production Outbox.

## Fixed-version deployment record

A standalone package was built from clean commit `df1ec8b979ea1f95df4ef5d3a2cc11a41028e4a5` and deployed, with locked dependencies freshly installed and every manifest hash checked. It includes the native PDF helper, libraries and licenses. The actual helper extracted 24 evidence segments from the synthetic PDF with status `parsed`. That deployment upgraded LaunchAgent to schema 2. A stable restart preserved nine tasks, twelve runs and one pending approval; production model attempts remain zero. Counts include earlier Core authentication failures and the cancelled repository-access check, not universal task success.

Post-release guide extraction, official MCP document retrieval and artifact hashes passed. Actual online backup and restore into a separate new directory preserved history without credentials; a separate consistent schema-2 backup followed upgrade. Approval-gated plan discovery is enabled; Core perception and the blocked project path remain disabled. Full Go regression, Agent race tests, 37 adapter tests, 20 Python tests, seven release-boundary tests and actual browser-console checks passed. The latest live synthetic Codex loop completed six tasks/six runs, including four model-workflow tasks, three simulated approvals and verified artifacts throughout.

Operational note: bootstrap immediately after bootout once returned launchd error 5. Retrying after confirming service removal succeeded. Preserve configuration and consistent backups, wait for old process exit and check readiness; successful registration alone is not service acceptance.


## Context release deployment record

Fixed commit `4bec9c76654f5144a758bf918911348df74aebc4` subsequently completed standalone packaging, full manifest verification and LaunchAgent upgrade. The database migrated from schema 2 to 3 while retaining history. One old automatic plan without generation binding was marked as requiring replanning; its replacement remains awaiting approval. Three open observations came from the user's project-goal file, without household material.

Post-release guide extraction and official MCP document retrieval succeeded, with artifact hashes verified. A stable restart preserved 13 tasks, 15 runs, three observations and one pending approval; production model attempts remain zero. Counts include historical failures and cancellations, and do not imply universal task success. A schema-2 backup preceded upgrade and a schema-3 backup followed it; the latter contains nine manifest-protected files and no authentication credentials. Model consent, real household access and background Documents access were not approved or expanded on the user's behalf.

Manifest verification initially stopped the switch because importing Python created one `__pycache__` file. Only that verifier-created cache was removed, then verification ran again with bytecode writes disabled before upgrade. The early exit left the old running service unchanged. Subsequent packaging/verification should preserve exact release-manifest identity.

## Restricted development delivery increment (2026-11-07)

Registered repositories now support fixed-commit snapshots and `development.propose`: only explicitly listed regular source files are read, with Git object integrity and path scope checked. The model proposes structured changes; the host produces a review note, standard patch, hash manifest and candidate ZIP. Source disclosure enters Outbox by default, and delivery review binds all four artifacts. Without a registered source this capability is unavailable. It does not automatically modify the original repository, run arbitrary code or publish a PR.

A real Codex synthetic repair completed with 3 tasks, 3 runs and 2 script-simulated approvals. Restart preserved the pending consent, all four artifact hashes matched, and the original repository stayed unchanged. An independent foreground verifier accepts only predefined safe arithmetic source before applying the patch in a new copy and observing fixed Go tests fail before and pass after the change. This is neither a general sandbox nor a daemon test runner; the daemon still reports runtime verification as `unverified`. See [development boundaries and usage](development.en.md) and the [sanitized acceptance report](evidence/development-2026-11-07.json).

The full Go regression, relevant package race/vet checks, 42 adapter tests (including real Chrome), 23 Python tests and release boundary tests passed. Browser checks covered snapshot dependencies, source disclosure, four-artifact delivery and unchanged ZIP download bytes. When an upgrade changes approval policy, the service supersedes old pending consent and creates a new pending review even if the execution budget is exhausted. Rejected, cancelled and outcome-unknown tasks do not reopen. Test scripts did not approve production Outbox entries.

## Development feature release deployment

Fixed commit `c2f66b7bee43c88c66ecc482c99d4e0f29e7edcf` was built into a standalone package and deployed to the existing LaunchAgent, including pinned Node dependencies and the native PDF helper. Its complete file inventory verified successfully, and consistent private backups were saved before and after the upgrade. The changed model policy superseded the old pending consent with a new pending review without executing the model.

Post-release local guide extraction, official MCP document retrieval and artifact hash checks passed. Restart preserved 15 tasks, 17 runs, 3 explicit context items and 1 pending review; production model attempts remained 0. The post-upgrade schema 3 backup contains 10 manifest-protected files and excludes credentials. Development source registration remains empty, so both development capabilities are unavailable in production. Private-source disclosure, household access and background Documents access were not expanded. Historical failures and cancellations remain recorded.

## Capability evidence and background observations (2026-11-07)

Policy-bound task-attempt evidence now separates configuration admission, current-policy success/failure/interruption and outcomes from other policies. Legacy runs are not backfilled as verified. An independent 60-second sampler records full-ledger aggregate counts, attempt budgets, lease/approval state and logical bytes in the limited private state scope. Reports retain at most seven days/10,080 rows; reads do not modify samples. The console handles unknown, stale, clock-anomalous, partial and pruned records, clearing cached reports on lock or request failure.

A real temporary service recorded 60,004 ms of sampled coverage while continuing to observe an exhausted attempt budget. Restart produced two instances and one discontinuity without extending coverage across the restart. Current-policy task success evidence was available; observations contained neither the synthetic private body nor the token, and model calls were zero. See the [sanitized report](evidence/observability-2026-11-07.json) and [observability guide](observability.en.md). This is a minute-scale validation, not a 24-hour health acceptance.

The full Go regression, core race tests, 23 Python tests (including real recovery of observations, retention counters and execution evidence), seven release tests and real Chrome monitoring/lock/mobile checks passed. Independent review found an eager directory-read issue, now replaced by batches of at most 128 entries with entry/depth limits. Scans are not atomic; partial bytes must not be presented as a complete point-in-time total.

## Observability release deployment

Fixed commit `10ee967ce112cd07896ae8b8d8946cad1f2a6955` was built and deployed to the existing LaunchAgent after full release-inventory verification, preserving model approval and source permissions. Post-release local guide extraction succeeded; artifact hashes and current-policy execution evidence verified. One stable restart retained 16 tasks, 18 runs, three context items and one pending review, with production model attempts still zero. Two real samples belong to two process instances, and the report explicitly records one discontinuity.

Consistent private backups were saved before and after the upgrade. The post-upgrade schema 3 backup includes 11 manifest-protected files and was checked to contain two observations and one run with policy provenance. Older runs were not backfilled as verified. The sampling loop is now enabled in the resident service; later actual observations are required for long-term acceptance. This deployment did not expand household reading, background Documents access or private-source sharing permissions.

## Task assessment and structured context upgrade regression (2026-11-07)

Actual readiness checks for fixed release `5cddfd6` found that the previous schema-3 database lacked the new source metadata table, causing the snapshot API to fail. The continuous perception barrier prevented new claims. The service was rolled back to `10ee967`, preserving 16 tasks, 18 runs and one pending review, with zero production model attempts. Passing fresh-database tests does not establish upgrade compatibility.

The fix creates the table idempotently within every `Store.Open` transaction, without rewriting existing records or the schema version. A regression first reproduced the failure, then checked legacy source semantics, complete snapshots and repeated opens; independent review passed. A private copy of the actual pre-upgrade backup was opened for migration only, without starting Engine: row digests for all 10 existing tables stayed unchanged, the new table was empty and the original backup hash remained unchanged. Fixed-release deployment is recorded separately; the initial upgrade was unsuccessful.

## Corrected task-assessment release deployment

Fixed commit `6d4e2740481e265e657d577881d050236679be8b` completed standalone packaging, full inventory verification and an actual LaunchAgent upgrade. The previous schema-3 database gained the missing table successfully; all 11 task profiles and source-status endpoints are available. Policy changes superseded the old pending review and created a new one without production model execution.

Post-upgrade local guide extraction, artifact SHA-256 checks, L1 task assessment and current-policy execution evidence passed. A real restart preserved 17 tasks, 19 runs, three explicit context items and one pending review, with zero model attempts. There were 49 samples across six process instances, five explicit discontinuities and 2,580,141 ms of sampled coverage (about 43 minutes). This does not establish continuous health or 24-hour acceptance. Consistent private backups were saved before and after upgrade.

Actual household reading remains disabled, development source registration is empty and private-source disclosure permissions were not expanded. The isolated VM passed separate synthetic acceptance but is not yet connected to daemon task execution; the full goal remains in progress. See [sanitized evidence](evidence/assessment-context-2026-11-07.json).

## Daemon-managed isolated development verification (2026-11-07)

The new L3 `development.test` reserves a durable job before execution and binds its exact baseline/candidate input, image and controller profile. Recovery must confirm owned-container cleanup before new claims proceed; changing runner configuration cannot prove cleanup of the old environment. Strict candidate reconstruction preserves original tests. Automatic local delivery includes the separate test report alongside the four static proposal artifacts.

A live Codex synthetic task completed snapshot, proposal, actual VM baseline failure/candidate success, two script-simulated approvals and hash-verified local delivery. A second test was interrupted by killing the temporary Agent while Docker confirmed its container was running. Restart cleaned both possible phase containers, preserved cancellation and did not rerun the probe. Total: five tasks/five runs; original source and tests unchanged. The production Outbox was not approved. See [scope and usage](development-testing.en.md) and [sanitized evidence](evidence/development-runner-2026-11-07.json).

Full Go regression, affected race/vet checks, 16 controller tests, 14 bootstrap tests, six canary I/O tests, 23 general Python tests (including separately run real-service backup/restore), seven release-boundary tests and real desktop/mobile Chrome regression passed. Independent review corrected digest-format mismatch, missing exit-code defaults, stale-source delivery handling, cleanup configuration drift and interrupted atomic-file recovery. This establishes the selected offline Go workflow, not arbitrary repositories, automatic application, a general L5 capability or long-term health.

### Fixed-package content regression

Upgrade readiness for package `ef3ffd4` found that the release allowlist omitted new runner files. The service exited during configuration validation before executing tasks. It was rolled back to `6d4e274`, preserving 17 tasks, 19 runs and one pending review, with zero production model attempts. The allowlist now includes the runner and dependencies, related bilingual guides and evidence. A new regression executes entry points and sibling imports from the actual exported directory and checks every public Agent guide/evidence file. It reproduced the missing-file failure before all eight release tests passed; corrected deployment is recorded separately.

### Corrected isolated-runner release deployment

Fixed commit `fed7910e7723d7ae7293ece07948b342a5f244d4` passed complete package inventory verification, exact-package startup with an empty temporary ledger and migration-only validation on a private copy of the previous backup. All 11 existing tables remained unchanged; the backup copy never started Engine. The corrected package then upgraded the actual LaunchAgent successfully, configuring fixed runner paths while leaving development-source registration empty.

A real post-release guide task, artifact hashes, task assessment and current-policy execution evidence passed. Restart retained 18 tasks, 20 runs, three explicit context items and one pending review, with zero production model attempts and no active runner jobs. The report recorded 73 observations across nine process instances, eight discontinuities and 3,840,822 ms of sampled coverage (about 64 minutes); this is not continuous or 24-hour acceptance. Consistent private backups were saved before and after deployment. Household access and private-source disclosure were not expanded. VM login startup and broader real-task authorization remain separate work.

## VM login recovery and read-only monitoring (2026-11-07)

A user login service runs every 60 seconds, starting only the already installed, explicitly stopped dedicated VM and verifying pinned configuration, Docker and image. An independent supervisor holds the task lock; CLIs do not inherit it. Startup intent is durable, and supervisor interruption retains unknown state that blocks new tests. The dashboard reads bounded private status, marking records older than 180 seconds stale without treating environment readiness as overall health.

The first real stop/start found that Lima descendants inherited locks, disproving the earlier source-only inference. After correction, killing the foreground process during startup left the independent supervisor to finish in 9.58 seconds. Both locks could be reacquired, the configuration inventory was unchanged, containers were empty and a repeat check did not restart the VM. Independent review also reproduced an unconnected guard through the real CLI; the corrected entry point rejects pending/malformed state before recording a job or invoking Docker, while exact cleanup preserves unrelated containers.

The final controller again passed the live Codex synthetic loop: four primary tasks plus one running-process kill/recovery probe, totaling five tasks/five runs. Original files and tests remained unchanged; two approvals were scripted simulations in temporary state only. The complete Go suite, relevant race/vet checks, 55 runner Python tests, eight release-boundary tests and desktop/mobile Chrome passed. Fixed-package deployment is recorded separately. See the [guide](isolated-runner.en.md) and [sanitized evidence](evidence/runner-lifecycle-2026-11-07.json). Pre-login operation, real private-source authorization and continuous 24-hour acceptance remain incomplete.

### Fixed-release VM login service deployment

Commit `56b01f81f52b235c280040bef91dea94965c2c28` passed empty-ledger startup using the actual package and complete inventory verification, upgraded the resident Agent and installed the `com.atrium.agent-runner` user login service. Both RunAtLoad and a second scheduled invocation completed successfully with exit code 0. The fixed service hash matched, the VM remained ready and the startup count did not increase. The live dashboard API returned fresh environment state. No host reboot or user logout was performed; this is distinct from the separately completed foreground-process kill test.

The post-upgrade public-guide task succeeded, including artifact hashes, L1 assessment, current-policy execution evidence and restart preservation: 19 tasks, 21 runs, three context observations, one pending approval and zero production model attempts, with no active isolated jobs. The development-source registry remains empty. The report contained 95 samples across 11 instances and ten discontinuities, with 5,041,458 milliseconds of sampled coverage (about 84 minutes), not continuous 24-hour health. Pre/post private backups contained 13 and 14 files respectively. Real household access and private-content disclosure authorization were not expanded.

## 2026-11-07 authorized Core read-only integration

The user explicitly approved a 90-day Core identity with only `home.read`, `family.read` and `archive.read`, limited to the current household and existing members. Its new credential and MCP configuration are mode 0600. Issuance and permission checks passed: all three authorized reads returned 200; admin, photos, NAS, screens and family-write probes returned 403. `archive.read` can also create a local archive view ticket, so read-only describes the business scope, not a promise to reject every HTTP POST. Fixed Agent perception only calls status, members and archive search.

A real temporary Agent synchronized through TLS/MCP. Home status and members were available; archive search retained partial coverage and `has_more`; unauthorized sections stayed unavailable. Restart refetched data while preserving semantic generations and context identities without duplication. No model was called or task automatically created, and temporary private state was removed. This does not establish complete household archive coverage or authorize external model processing of private material. Production enablement is recorded separately. See [sanitized evidence](evidence/core-readonly-2026-11-07.json).

## 2026-11-07 public-source ongoing-goal loop

Durable monitors and cycles now support parallel collection from fixed sources, report dependencies, complete-response checks, artifact hashes and execution identity verification, atomic baseline advancement, persistent next-due times, failure backoff and intervention after three failed cycles. The dashboard exposes cycle history, reports and generation-bound pause/resume; local notifications contain pending counts only. Queue pressure permits existing work to drain. Superseded cycles and results after configuration changes or pauses cannot advance baselines.

A real temporary service read official Pi and Superagent package metadata, completing an initial cycle and a second cycle after an actual 300-second wait: six tasks and six runs, each successful on its first attempt. The second classification was `unchanged`. An intervening restart preserved cycle, task, run and next-due identities without duplication. Both cycles' raw responses, reports and proofs were verified, and the continuing goal remained `active`. Observed package fields were Pi `1.5.0` and Superagent `0.1.8-rc1`; this was not upgrade acceptance and installed dependencies did not change. No model, private material or external message was involved; temporary state was removed. See [sanitized evidence](evidence/public-monitor-live-2026-11-07.json) and the [configuration guide](public-monitoring.en.md).

Full Go regression, relevant race/vet checks, real desktop/mobile Chrome checks and 13 backup/restore tests including a real service restart passed. Restore preserved monitor generations, future due times, baselines, cycles and task bindings. Acceptance of a cycle does not complete the ongoing goal or establish general L5 autonomy. Fixed-release deployment and longer observation are recorded separately.

## 2026-11-07 fixed release and live background activation

An independent package was built from clean commit `b146f437237cbcfec814b1cf64a3306892e9bf93`, with locked dependencies, complete manifest verification and an empty-ledger package preflight before upgrading the existing LaunchAgent. One ongoing Pi/Superagent monitor now runs every six hours alongside user-authorized Core read-only perception. Its first production cycle was accepted; downloaded source and report artifact hashes matched. A stable restart preserved its cycle, baseline, next-due time, 22 tasks, 24 runs and one pending decision without duplicate tasks. Production model attempts remained zero.

The initial background archive observation returned `invalid_response`; the next real poll recovered to partial coverage. Independent validation with the same release and credential passed, the response was within bounds, and the cause was not reproduced; no speculative code change was made. After correcting the deployment check to await complete perception, restart refetched all six sources while preserving semantic generations and context identities. Unauthorized photos, NAS and screens remained unavailable. Archives remain a paginated authorized view, not complete coverage. External model processing still requires separate Outbox approval.

Consistent private backups were completed before and after upgrade. The latter contains 17 manifest-protected files preserving monitor and context ledgers while excluding credentials. VM status was healthy. The independent VM login-maintenance service retains verified release `56b01f8`, whose code did not change. At acceptance there were 130 observations and 7,021,477 ms of sampled coverage; this is not continuous uptime, and 24-hour acceptance is still incomplete.

The user approved project background reads, but two controlled Git probes still timed out; timeout alone does not identify TCC as the cause. The current worktree's Git common directory remains in the protected directory, and no Agent project-permission entry appeared. Production `workspace` remains empty. A [project-scoped read-only companion plan](../plans/2026-11-07-agent-project-access.md) records synthetic-prototype and background-validation gates before the user confirms a directory in a native picker. It has not been implemented, and no full-disk access was requested.

## 2026-11-07 public research loop and synthetic directory authorization

This branch adds separate research goal, run and task-binding ledgers while reusing scheduling, approvals and artifacts. Selected public package data goes through real model planning, parallel analyses, synthesis and host field verification before local delivery; repairable issues allow at most two revisions. Failure, rejection and source changes remain distinct. Model interpretations and recommendations stay unverified, with no new L5 profile. Drafts separately retain inspectable coverage manifests distinguishing included, truncated, omitted and nontext artifacts.

[Live public research evidence](evidence/public-research-live-2026-11-07.json) records four actual Codex calls in an isolated service, overlapping analysis execution, exact field/citation and artifact-hash verification, and five explicitly simulated reviewer approvals. Real restart deduplication passed. The second cycle began 300.103146 seconds after the first completed; unchanged content produced no repeated inference or approvals. The real model required no revision; one revision, two-revision exhaustion, rejection, generation changes, artifact corruption and recovery were separately checked with synthetic protocols. Simulated approval is not production authorization; delivery stayed local to the temporary service.

Full Go regression, affected race/vet checks and 14 backup tests including an actual restored background service passed. Real Chrome checks cover research progress, generation controls, desktop/mobile layouts and delayed responses after lock. Research cards use synthetic presentation data, separate from live-model acceptance. Independent review reproduced and corrected new-objective disclosure under stale consent, consumed-approval replay rewriting successful history, and a history-retention boundary. Fixed packaging and production upgrade are recorded separately; this section does not claim deployment.

[Synthetic directory prototype evidence](evidence/project-scope-prototype-2026-11-07.json) records actual native-picker interaction and relaunch: the selected file hash matched, write-open and sibling reads were denied by the system, and the bookmark restored in a new process. A `/private/tmp` versus `/tmp` normalization mismatch was corrected. The prototype did not access a real project or integrate with the daemon, and login/crash/update recovery remains unverified. It does not establish working background project access; no full-disk permission was requested.


## 2026-11-07 public research fixed-release deployment

Fixed commit `c15ff64abbb211718171915235ed18e807927b76` passed complete inventory verification and an empty-ledger preflight before deployment to the existing LaunchAgent. The first registration failed: launchd logs showed bootstrap preceding removal of the old service. Automatic rollback restored the old service. Waiting for the old registration to disappear before bootstrap allowed the new release to start.

Production retains six-hour public monitoring and read-only Core perception, adding one research goal limited to Pi/Superagent package metadata. All 18 task profiles are available; the research plan awaits model-disclosure consent. The prior policy approval was superseded and requested again. Counts are 23 tasks, 24 runs, two pending decisions and zero production model attempts. An actual restart preserved goal/run identities, task bindings, evidence, approval digests, monitor baseline and next due time. The normally refreshed goal `updated_at` is excluded from identity comparison. Fresh Core reads preserved context identities and generations, with partial archive coverage and denied sections still unavailable.

Public-source artifact hashes were rechecked. The isolated VM status is fresh and ready, with no active isolated jobs. Consistent private backups were saved before and after upgrade; the latter contains 17 manifest-protected files and the schema-3 ledger, excluding credentials. Observations total 379 samples, 18 instances, 17 discontinuities and 21,661,482 milliseconds of sampled coverage, not continuous 24-hour acceptance. Only the first production monitor cycle had been observed at this point; actual second-cycle evidence remains from isolated services. Real project registration remains empty, private-content disclosure was not expanded and production Outbox entries were not approved on the user's behalf. See [sanitized production evidence](evidence/public-research-production-2026-11-07.json).

## 2026-11-07 layered selected-project-file validation

Source adds the nineteenth task profile, `project.snapshot`. A native read-only directory companion exports explicitly listed text files; the daemon verifies the task lease, grant generation, request identity, coverage and byte digests before saving local artifacts. The model planner cannot create this task kind. Pause, revoke, restart and restored backups have separate authority fences; offline waiting consumes no task attempts. See the [project access guide](project-access.en.md) for configuration and limits. Production `c15ff64` retains 18 task profiles with no new project scope enabled.

Full Go regression and race/vet checks for the five affected packages passed. Fifteen real-service backup/restore tests confirm that restoring history does not restore directory-read authority. The native build passed 116 exporter assertions, 42 protocol assertions, private-storage and durable-state tests. Separate actual TLS tests verified the pinned certificate and rejection of wrong pins, IP identities, validity periods and redirects; rejected certificates produced zero HTTP requests. These tests cover native networking and the daemon separately, not the full native-picker-to-daemon integration.

[Exporter OS evidence](evidence/project-exporter-fixture-2026-11-07.json) records synthetic directory selection and relaunch for two versions: read hashes matched, while writes, sibling reads, symlinks and FIFOs were rejected. The final TLS client has a separate build identity; earlier fixture results cannot establish its outcomes.

Subsequent [real native TLS integration](evidence/project-companion-live-2026-11-07.json) completed three tasks and three runs with zero model calls. Initial reading, reading after daemon restart, and reading after pause/resume all passed exact byte and digest checks; paused, revoked and stale-generation requests were rejected. Actual client exit/relaunch restored pairing state and renewed a fresh connection. No additional file read followed that relaunch, so this is not acceptance of file access after client relaunch. The daemon acknowledged final revocation, the synthetic pairing was forgotten, the app exited and both temporary HTTP/TLS ports closed. Real project access, login startup and stable upgrade signing remain unverified.

Independent review also closed three issues: pairing now queries private SQLite read-only instead of sending a dashboard token over HTTP (11 tests, including zero requests to a malicious placeholder listener and current WAL reads); heartbeat regressions prevent lease extension after revocation, pause, connection expiry or startup reset; and JSON/UTF-8 response sizing no longer rejects valid content because of optional HTML or Unicode-separator escapes, while retaining the actual 64 KiB wire limit. The latter two fixes have separate targeted tests and review; the earlier live binary is not presented as runtime evidence for those subsequent changes.
