# Task categories, delivery stages and advancement assessment

[中文](task-assessment.md)

The isolated test report `development.test` is L3. An active runner reservation makes other otherwise claimable tasks report `waiting_runner` / `runner_job_active`; only confirmed cleanup clears it, not elapsed time.

A task level describes the deliverable an implemented tool can produce. Its advancement assessment explains whether that task can proceed now. Neither is permission or proof of outcome acceptance. For example, `context.digest` can run entirely automatically while remaining L1 information organization; needing no manual operation does not establish end-to-end completion of a personal goal.

## Host categories and default levels

This table describes 19 profiles in current source. Production `c15ff64` has 18, including the four `public.research.*` profiles; the added `project.snapshot` and native channel are not deployed. A profile count is not a count of configured or executable capabilities.

New tasks derive their category and level from a fixed host tool contract. A caller's `category` cannot change the trusted category of a known tool. Models cannot declare acceptance or promote themselves to a higher level.

| Tool | Category | Work stage | Default level |
|---|---|---|---|
| `context.digest` | `context` | `understand` | L1 |
| `research.fetch`, `browser.inspect` | `research` | `collect` | L1 |
| `public.monitor.fetch` | `research` | `collect` | L1 |
| `public.monitor.report` | `research` | `produce` | L3 |
| `public.research.plan` | `research` | `analyze` | L2 |
| `public.research.analyze` | `research` | `produce` | L3 |
| `public.research.synthesize` | `research` | `produce` | L3 |
| `public.research.verify` | `research` | `verify` | L3 |
| `document.extract` | `document` | `collect` | L1 |
| `repo.inspect` | `repository` | `collect` | L1 |
| `project.snapshot` | `repository` | `collect` | L1 |
| `atrium.snapshot` | `context` | `collect` | L1 |
| `development.snapshot` | `development` | `collect` | L1 |
| `task.plan` | `planning` | `analyze` | L2 |
| `document.draft` | `document` | `produce` | L3 |
| `development.propose` | `development` | `produce` | L3 |
| `development.test` | `development` | `verify` | L3 |
| `delivery.review` | `delivery` | `human_review` | L4 |

L1 collects, organizes or extracts explicit material; L2 provides bounded analysis and plans; L3 produces intermediate artifacts. The current L4 implementation covers only local delivery with human confirmation after complete artifacts are prepared. **No built-in tool defaults to L5**: no current task type proves personal-goal completion, autonomous result verification and final business delivery together.

The two public-monitor tasks are created only by the host for registered ongoing goals; model plans and the manual task endpoint cannot create them. `public.monitor.fetch` reads a public source bound to the current goal generation. `public.monitor.report` verifies all source artifacts and produces a local report. A cycle becomes `accepted` only after its complete evidence and report are accepted again; this neither promotes a task to L5 nor ends the ongoing goal. Task `finished` and cycle `accepted` are different states. See [ongoing public-source monitoring](public-monitoring.en.md) for cycle state, change evidence and pause/resume controls.

The four `public.research.*` profiles are host-created only for registered research goals: planning is L2; single-source analysis, synthesis and field verification are L3. `verify` checks consistency of selected public package fields, source hashes and citation coverage; it does not establish source truth, reasoning correctness or recommendation effectiveness. Model steps retain Outbox disclosure gates, and human-reviewed local delivery of one research run does not end the ongoing goal. See [public evidence research](public-research.en.md).

`project.snapshot` is an L1 file observation: it checks the current grant, exact selection, complete bounded response and artifact hashes, without proving cross-file atomicity, a Git commit or project understanding. It accepts explicit operator tasks and is unavailable to the model planner. Directory permission is not external-disclosure consent. See [project access](project-access.en.md).

A new task requesting a `requested_level` below the tool's actual scope is rejected. Draft generation cannot simply be labeled L1 while proceeding unchanged. A capability ceiling below the required scope also rejects new tasks and prevents existing pending tasks from executing; approval or retry cannot bypass it. Already running work retains its original approved scope.

Historical replay preserves the original task record and idempotency digest. Existing levels, categories and approvals are not rewritten in bulk. A new assessment still explains known tools using the current host contract. Unclassified custom capabilities retain compatibility behavior, with `unclassified` and `custom_verification_unknown`; their old levels are not new evidence of L5 acceptance.

## How a task can proceed

The assessment reads the task, durable dependencies, current capability policy, context generation and freshness, approval payload and expiry, retry timing and hourly run budget. It does not depend on the dashboard's recent-history window, so older completed dependencies remain visible to the decision.

| `advance` | Meaning |
|---|---|
| `ready` | This database assessment found no claim blocker; the scheduler must still recheck |
| `waiting_dependencies` | Dependencies are unfinished, failed, blocked or missing |
| `waiting_budget` | The current hourly run budget is exhausted |
| `waiting_retry` | Backoff or lease recovery must occur first |
| `needs_approval` | Valid consent is absent, expired, or bound to different policy or evidence |
| `needs_configuration` | A capability is unregistered, unconfigured or below scope, or a blocked state requires explicit retry |
| `needs_selection` | The project task’s grant generation, selection or state is no longer valid; explicit selection/authorization is needed, without upgrading old tasks to new authority |
| `waiting_companion` | Current project authorization is valid, but the companion is offline or another observation for that project is running; waiting itself consumes no new attempt |
| `needs_replan` | Source generation, freshness or legacy source binding no longer satisfies execution requirements |
| `needs_outcome_review` | An external or sensitive execution has an uncertain outcome; inspect effects first |
| `running` | The claimed task is still running |
| `finished` | This task attempt succeeded; personal-goal completion and content quality are not thereby accepted |
| `stopped` | The task failed, was cancelled, exhausted attempts or otherwise cannot proceed automatically |

`reasons` can contain multiple causes. Each has a fixed `code`, an `owner` (`system`, `human` or `wait`) and an optional `related_id`. For example, unfinished dependencies may produce both `dependency_pending` and `approval_after_dependencies`; consent cannot be granted before complete evidence exists. Reasons never copy arbitrary task errors, model results or private source content.

`needs_selection` uses the fixed reason `project_scope_changed`; `waiting_companion` uses `project_companion_unavailable` or `project_observation_active`. An `active` grant and an unexpired `connected_until` are distinct facts. Service startup clears connection freshness; reconnecting does not itself change grant generation. Claim and Complete must recheck these facts; assessment neither renews nor grants file access. An old-scope task already cancelled by the scheduler remains terminal.

Assessment does not reopen completed, cancelled or running records. Expired context does not erase historical results. Uncertain effects are not disguised as ordinary cancellation or automatic retry.

## API

These routes use the same local authentication as the dashboard; unauthorized requests receive 401. Requests do not invoke models or tools, refresh approvals or write tasks.

- `GET /api/snapshot`: the existing snapshot plus `task_profiles` and `context_sources`.
- `GET /api/tasks/assessments?ids=TASK_ID_A,TASK_ID_B`: assess up to 200 distinct tasks in request order.
- `GET /api/tasks/TASK_ID/assessment`: assess one task using the same array response wrapper.

`TASK_ID` is a placeholder. Empty, duplicate or excessive ID requests receive 400; missing tasks receive 404. A failed batch returns no partial successful results. HTTP assessment has a five-second context deadline.

Both assessment routes return `{"assessments": [...]}`. Each entry contains:

- Identity and time: `task_id`, `task_version`, `task_status`, `as_of`, `profile_version`.
- Work scope: `category`, `work_stage`, `level`, `scope`, `verification_gaps`.
- Advancement evidence: `advance`, `reasons`, `configured`, `policy_digest`, and optional `evidence`.

`policy_digest` identifies the current base capability policy. It cannot replace the Outbox approval digest, which also binds task-specific restrictions. `configured` means registry policy permits configuration admission; it does not verify installation, credentials, connectivity or successful completion.

Host `task_profiles` contain `kind`, `category`, `work_stage`, `default_level`, `scope`, `checks`, `gaps` and `version`. Their `checks` describe implemented checking contracts; **they are not per-task passed-check records**. The fixed contracts are also supplied to the planner and included in the model configuration fingerprint. Model outputs remain subject to existing host tool and dependency validation.

## Historical evidence and verification gaps

`evidence` uses the current-versus-historical policy distinction in [capability execution evidence](observability.en.md). One success establishes only a past successful attempt; a failure may occur before tool dispatch. Missing evidence remains `unknown`. Historical failures do not automatically disable permission or queue admission, and success under an old policy does not validate a new policy.

The implementation explicitly retains these gaps:

- Fetching, extraction and snapshots do not establish source truth, research coverage or semantic completeness.
- A successful plan does not imply successful child tasks or goal completion.
- Saving a draft does not establish factual correctness or user acceptance.
- `development.propose` performs static checks of structure, base hashes, patches and bundles. Explicitly configured `development.test` can separately execute a fixed offline Go test command in the isolated VM. Passing does not establish complete coverage or goal completion, and does not apply changes to the original repository.
- A local delivery receipt establishes neither upstream content correctness nor external sending or publishing.

`ready` still carries runtime uncertainty. Assessment does not reread files or credentials, check current artifact bytes on disk, probe networks, run models or reserve a worker. It also does not prove that the global perception barrier or storage admission checks have passed. Eligible tasks include `runtime_preflight_not_evaluated`. Claiming rechecks database conditions; the runtime prevents new claims during perception or while safe recovery from failed perception remains incomplete. Actual execution can still fail afterward.

Related: [explicit personal context](context.en.md), [human approval and service configuration](README.en.md), [development patch candidates](development.en.md).
