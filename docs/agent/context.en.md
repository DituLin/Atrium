# Explicit personal context

[中文](context.md) | English | [Agent guide](README.en.md)

`internal/agentcontext` extracts actions, goals, preferences and facts from Markdown explicitly selected by the operator. Fixed rules perform all parsing without models, file access or network access. Words about health, relationships or finances do not imply personal conditions. The runtime owns configured-source reading, observation persistence and subsequent task authorization; the parser only returns observations with evidence.

## Recognized content

```markdown
# Goals
- Finish the synthetic project description

# Preferences
- Keep replies concise and list decisions needed

# Facts
- The example project uses Go

# This week
- [ ] Organize the project description due:2026-11-10 priority:high
- [x] Create the example repository
TODO: Proofread the contents 截止:2026-11-12 优先级:中
```

- `- [ ]` denotes an open action; `- [x]` and `- [X]` explicitly denote completion. The list markers `-`, `*`, `+` and numeric markers are supported and must be followed by whitespace.
- `TODO:`, `TODO：` or `TODO ` at the beginning of a standalone line or list item denotes an action, case-insensitively. TODO embedded within prose does not trigger extraction.
- List items under `#` through `######` headings named `Goal`, `Goals`, `目标`; `Preference`, `Preferences`, `偏好`; or `Fact`, `Facts`, `事实` become goals, preferences or facts respectively. English heading names are case-insensitive; a trailing colon is allowed. Lower-level ordinary subheadings inherit the category, while another heading at the same or higher level ends it. A new recognized heading sets a new category.
- Ordinary prose, ordinary lists under other headings, quoted lines, fenced code, four-space/tab-indented code, lines containing HTML comments and multiline comment contents are excluded. Only this explicit grammar is supported; Setext underlined headings and implicit natural-language intentions are not parsed.

Goals, preferences and facts have state `observed`; actions have state `open` or `completed`. These types describe **what the source explicitly says**, not verified truth. Source text cannot grant execution or external data-sharing permission.

## Identity, evidence and duplicates

Each item contains `key`, `kind`, normalized `text`, `state`, `evidence`, `due_date`, `explicit_priority`, `priority` and `reasons`. Evidence preserves original line content and its one-based line number. CRLF is treated as a normal line ending. `text` collapses whitespace and removes list/action markers and supported metadata; evidence retains those details.

The stable key is SHA-256 of a JSON array containing source ID, kind and normalized content. Line number, checkbox state, due date and priority annotations are excluded. Moving an item, marking it completed or changing its deadline therefore retains its identity. Editing content, kind or source ID creates a new key.

Items of the same kind with identical normalized content in one source represent one item with merged evidence, returned at its first occurrence. Distinct transactions with identical names cannot be distinguished; add an explicit project name, order number or other distinction to the content. Conflicting open/completed evidence produces `conflict`, never inferred completion. If only one duplicate supplies a date or priority, its explicit value is retained. Conflicting explicit values fail the entire extraction.

## Explainable priority

The caller supplies `BasePriority` from 0 to 100 and an explicit `Now`. Scoring does not use models or domain keywords:

| Rule | Contribution |
| --- | --- |
| Configured base priority | Start at `BasePriority` |
| `priority:high` / `优先级:高` | +20 |
| `priority:medium` / `优先级:中` | +0 |
| `priority:low` / `优先级:低` | −20 |
| Open action overdue | +30 |
| Open action due today | +20 |
| Open action due in the next 1–3 calendar days | +10 |
| Later deadline or no date | +0 |

The result is clamped to 0–100. `reasons` records the base, explicit priority, deadline category and contribution, plus clamping when needed. Reasons include the actual due date without a daily changing countdown; remaining within the same urgency band does not change the explanation merely as time advances.

Dates use `due:YYYY-MM-DD` or `截止:YYYY-MM-DD`; a full-width colon is also accepted. Separate annotations with whitespace, optionally wrapping each in `()` or `[]`. Relative dates, invalid dates, unknown priorities and conflicting annotations explicitly fail. Only single-line annotations are parsed; deadlines are not inferred from natural language.

Dates are compared using the calendar date in the supplied `Now` timezone, independently of 23/25-hour daylight-saving days. Completed, conflicting and `observed` items retain dates without a deadline urgency bonus, with an explicit `due_not_scored` reason. The runtime determines whether a goal should be planned; the parser performs no execution.

## Interface and resource limits

```go
items, err := agentcontext.Extract(markdown, agentcontext.Options{
    SourceID:     "synthetic-project-notes",
    BasePriority: 40,
    Now:          now, // Injected by the caller; its timezone determines dates.
})
```

Input must be valid UTF-8 without NUL, and `Now` must be nonzero. Limits are measured in bytes or explicit counts:

| Resource | Limit |
| --- | --- |
| Markdown input | 64 KiB |
| Source ID | 128 bytes, nonempty, without newlines/NUL |
| Extractable occurrences, including duplicates | 200 |
| Normalized text and each original evidence line | 4096 bytes each |
| Evidence lines per item | 16 |
| Entire serialized result array | 256 KiB |

Limit violations return explicit errors with **no partial result or silent truncation**. Date/priority errors include a line number without echoing private text. An empty file or ordinary prose returns an empty array. A missing source does not imply completion; persistence must distinguish “no longer observed” from “explicitly completed.”

## Persistence, planning and revocation

Agent database schema 3 stores source revisions, original item evidence, first/last observation times and priority reasons. Content changes or urgency-band changes update the revision; identical observations only refresh observation time. Missing items retain history as `not_observed`; explicitly completed items retain `completed`. Removing configuration, read failures or parse failures suspends a source. Recovery creates a new generation instead of reusing old consent.

With `model_plans` enabled, only open actions or explicit goals trigger plans. Sources containing only completed/conflicting actions, preferences or facts do not trigger plans; ordinary prose does not by default either. Explicitly setting `plan_unstructured: true` on a source enables planning for prose with no extracted items. Model requests still require the model-sharing Outbox gate; extracted text cannot grant permissions. Combined planning input above 32 KiB explicitly fails while its observations remain stored locally.

Plans and their children bind the source and generation. Approval, claim and retry recheck that binding inside a database transaction; stale unexecuted tasks are cancelled and cannot use old consent. Startup reobserves sources before starting workers; failure to complete database revocation prevents workers from starting. Already-started work keeps its historical evidence, and historical results must not be described as conclusions about the latest context.

On upgrade, automatic source plans without generation binding and their unexecuted descendants must be replanned. Ancestry is checked through durable parent records, independently of the dashboard history window. Old model-generated network requests also gain stricter approval; retrying historical failed/cancelled tasks cannot bypass this rule. External operations that started but have an uncertain result retain `outcome_unknown`, rather than becoming ordinary cancellations when their source changes.

Model-generated `research.fetch` and `browser.inspect` children need separate Outbox approval showing the exact URL and allowed redirect recipients. Approving a model plan does not approve network addresses it subsequently generates. The read-only context dashboard shows source, state, deadline, priority explanation and expandable evidence, with an explicit notice when more than 500 items exist.

## Validation and current scope

Implemented parser tests cover Chinese/English syntax, original evidence, stable identity, duplicates/conflicts, code/comment exclusions, date boundaries, timezones and daylight saving, priority bounds, absence of domain inference, and input/output limits. Run:

```sh
go test -race ./internal/agentcontext ./internal/agentcore ./internal/agentruntime
```

Runtime tests additionally cover source removal, unreadable/invalid sources, revocation before startup, new generations for A→B→A changes, priority changes, rejection of old consent and separate approval of model-generated network requests. Real temporary-service/Chrome tests verify six synthetic observations, conflicting evidence, deletion distinct from completion and locking races. Actual backup/restore tests compare schema-3 context tables row by row. See the [acceptance record](acceptance.en.md) for deployment status.

The parser does not understand arbitrary natural language, verify facts, infer unstated preferences or mark deleted items complete. Cross-source entity merging and preference learning are not implemented; Atrium MCP JSON snapshots are not yet mapped to these semantic observations. Synthetic tests do not authorize real household access or establish long-duration stability.
