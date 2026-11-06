# Public evidence research goals

[中文](public-research.md) | English

This capability is deployed in fixed release `c15ff64`. The production research plan awaits Outbox consent for model disclosure; no production model calls have run. See the [acceptance record](acceptance.en.md) for actual delivery status. It associates an explicit research objective with [public-source monitoring](public-monitoring.en.md), retaining separate planning, analysis, verification, revision and human-reviewed local delivery states. Finishing a planning task does not mean the objective has been delivered.

## Configuration and data scope

Add `public_research_goals` alongside an existing `public_monitors` configuration:

```json
{
  "public_research_goals": [{
    "id": "package-brief",
    "title": "Public package metadata brief",
    "monitor_id": "public-agent-packages",
    "objective": "Compare the selected public packages' names, versions, licenses and Node requirements, separating literal fields from unverified recommendations.",
    "profile": "package-metadata-v1",
    "priority": 50
  }]
}
```

`monitor_id` must identify an existing monitor with one or two explicitly public sources; at most 16 goals may be configured. Each run consumes complete original JSON artifacts from an accepted cycle, totaling at most 16 KiB. Name and version must be strings; absent or nonstring license and Node requirements remain unknown. A runtime research prompt exceeding 32 KiB stops instead of silently truncating evidence. The adapter adds fixed instructions and context, so this is not a byte limit for the entire provider request.

Objectives, titles and sources must be suitable for disclosure to the configured model. A request includes only this objective and selected public evidence, without household context, private document/project registry names or other sources. Model environment, recipient and `model_data_policy` reuse the [adapter configuration](../../adapters/agent/README.en.md). By default each model task enters Outbox separately; approving a plan does not authorize later disclosures.

## Execution and verification

The model proposes a bounded graph: one analysis task per source followed by one synthesis task. Separate workers may analyze sources concurrently. Models cannot add URLs, commands, permissions or acceptance criteria. The host binds each task to its exact goal, evidence, policy, generation and dependency artifacts.

Every fact includes a source ID, original artifact SHA-256, selected JSON pointer and literal value. The host independently checks `/name`, `/version`, `/license` and `/engines/node`, including all-source coverage, unknown fields and citations. `evidence_consistent` means only that these fields agree with the evidence. It does not establish source truth, compatibility, safety, stable releases or the correctness of model recommendations. Bilingual reports separately label unverified interpretations and recommendations.

Repairable evidence inconsistencies trigger at most two synthesis revisions, retaining every report and issue code. Revisions use the same authorized evidence and remain subject to model disclosure policy. Invalid protocols, tool failures, corrupted evidence or exhausted revisions request human review; retries are bounded. Rejection never automatically resubmits the same approval.

Consistent verification creates a `delivery.review` bound to report and validation artifacts. Approval creates a local receipt only, without installing updates, messaging others or publishing content. New cycles with unchanged content do not repeat model calls or approval requests; changed content starts a new research run. The continuing goal remains active until paused or removed.

## Inspection, intervention and recovery

The console's Ongoing goals view shows research phases, revision counts, error codes, verification artifacts and delivery links. Pause/resume checks the generation so stale pages cannot operate a newer version. Resuming creates a new bounded run rather than reviving a rejected approval.

Authenticated APIs are `GET /api/research-goals?goal_id=&before=&limit=64` and `POST /api/research-goals/{id}/pause` or `resume`, with `{"generation":1}`. Research tasks are host-created only, unavailable through manual task creation or general model plans. The ledger migrates through existing consistent SQLite backups; credentials require separate target-machine configuration.

The live-model end-to-end script is `scripts/agent/research-goal-e2e.py`. It reads only fixed public package files, using an isolated temporary service and simulated reviewer to validate real concurrency, evidence checks, local delivery, restart and scheduled follow-up. Simulated approval is not production authorization; script success does not establish arbitrary research, the complete personal steward or general L5 autonomy.
