# Structured Atrium context mapping

[中文](atrium-context.md)

`internal/agentcontext/atrium*.go` provides a deterministic, pure Go mapper with no I/O. It processes structured Home MCP responses that the caller is already authorized to read, preserving sourced facts and coverage. It does not call MCP, read configuration or credentials, grant permissions, or turn material into personal tasks. This page describes mapper and runtime boundaries. Actual authorization and deployment status appear below and in the [acceptance record](acceptance.en.md). The mapper itself grants no read permission.

## Current runtime integration status

The code is integrated through `agentruntime/atrium_context.go` using six reserved `atrium:` sources; configured file sources cannot use that prefix. The runtime TTL is **10 minutes**, with **30 seconds** of future-clock tolerance. The 5-minute value in the generic API example below only demonstrates caller-configurable mapper parameters.

The runtime stores source observation/receipt/expiry times, coverage, and NAS/screen status timestamps. It does not persist raw cursors or query references. Facts enter the context ledger without automatically creating model-planning tasks. The source-metadata overview returns at most 128 rows. TTL expiry does not delete historical facts: the dashboard identifies expired evidence, and Claim's freshness checks prevent tasks bound to expired sources from obtaining execution authority.

The main implementation flow has reported successful synthetic TLS → MCP → ledger regressions covering Home success with independent family 403 failure, instruction-like names remaining facts, array reordering preserving generation while updating pointers, and disabled sources retaining history. The mapper's own synthetic race tests and vet checks also passed. On 2026-11-07 the user explicitly approved a 90-day `home.read`, `family.read`, `archive.read` identity scoped to the current household and existing members. Real temporary-service TLS/MCP reads, permission denials and restart deduplication passed. Archive search retains partial coverage; unauthorized sections remain unavailable. Production background status, initial failures and subsequent recovery are recorded separately in the [acceptance record](acceptance.en.md), not inferred from synthetic tests. Authorization does not include external model processing of private material.

## Interface

```go
projection, err := agentcontext.MapAtrium(
    agentcontext.AtriumInput{
        SourceID: "atrium",
        Results: []agentcontext.AtriumToolResult{
            {
                Tool:       "home_list_family_members",
                ReceivedAt: receivedAt,
                Structured: authorizedStructuredJSON,
            },
        },
    },
    agentcontext.AtriumOptions{
        Now:           now,
        MaxAge:        5 * time.Minute,
        MaxFutureSkew: time.Minute,
        BasePriority: 30,
    },
)
```

Only `home_get_status`, `home_list_family_members`, and `home_search_archives` are accepted, with at most one result per tool. `Structured` is the JSON envelope from actual MCP `StructuredContent`, not a text-content array or an old snapshot with timestamps and pagination removed. Transport failures use `ErrorCode`, which cannot accompany nonempty `Structured`. A tool's business-error envelope instead remains in `Structured`. Error-message text is never copied into the projection.

`SourceID` is a stable host-selected identifier: ASCII letters, digits, underscore, dot, colon, and hyphen, starting with a letter or digit, at most 96 bytes. It is not a URL or credential. `ReceivedAt` records actual host receipt. The clock is injected through `Now`; `MaxAge` must be positive and at most 7 days, with a future tolerance of 0–5 minutes. Priority comes only from the caller's configured base value, 0–100.

## Output and meaning

Six independent sources are always returned: `<SourceID>:home.core`, `home.photos`, `home.nas`, `home.screens`, `family.members`, and `archives.search`. Each carries availability, a reason, observation/receipt/expiry times, coverage, facts, and a semantic revision.

| Input | Supported facts | Unsupported inferences |
| --- | --- | --- |
| Home | Reported Core status, timezone, current day, reported integration permissions; authorized photo counts, NAS health, and screen session state | The permission list does not authorize the Agent; screen online is not physical panel power; degraded health does not authorize repair |
| Family members | Stable IDs and display names of legacy family-record owners | A name does not prove relationships, age, or birth date; owners are not automatically merged with archive entities |
| Archive search | Document metadata, source excerpts, confirmation flags, manual assertions, processing/review states | No inferred diagnosis, financial totals, personal deadlines, tasks, goals, or execution authority |

Every item is `kind=fact,state=observed`. Priority uses only the configured value, with no health, relationship, or finance keyword boosting. Names or excerpts containing `TODO`, Markdown checkboxes, or “publishing authorized” remain literal data and are never passed back through the Markdown extractor.

Each fact contains the tool, an RFC 6901 JSON Pointer, and the original JSON value. Archive evidence also retains document/publication/observation/segment identifiers, locator, confirmed, source_kind, assertion, and extraction provenance. The complete original `SearchEvidence` object remains in evidence `value`, so a consumer storing only tool/pointer/value still preserves these distinctions. A citation may point to another original document. Multiple citations of one observation are grouped and stably sorted rather than overwritten by the first citation.

NAS `last_check_at/last_success_at/last_scan_at` and screen `last_seen_at` are retained in source `timestamps`, including entity ID, JSON Pointer, and original time or null. They do not become tasks or affect semantic revision. The consumer must explicitly decide how to persist this metadata.

## Lifecycle and incomplete data

- Unrequested tools are `unavailable/not_requested`. Omitted optional Home sections are `unavailable/section_not_provided`; explicit null is `section_null`. Neither means a zero value or empty list.
- A successful, complete empty member array means the current authorized view is empty; it does not prove deletion.
- Nonempty `next_cursor`, incomplete backend coverage, or metadata-only, truncated, review-required, unparsed, or ownership-waiting archive items make the archive source `partial`. Returned facts still have evidence; omitted older items must not be described as deleted, completed, or nonexistent.
- Permission/transport failures are `unavailable`; invalid structure or a clock beyond the future tolerance is `invalid`; observation or receipt reaching its expiry boundary is `stale`. `FreshUntil` is the earlier of `ObservedAt + MaxAge` and `ReceivedAt + MaxAge`; expiry is inclusive, so tolerated source clock skew cannot extend freshness. These sources emit no current facts while retaining validated source times. Other tools are processed independently: Home failure does not discard a successful member response.
- The mapper holds no history, merges no older pages, and performs no deletion. Consumers must distinguish “not observed” from “completed” and must not combine older partial views into a supposedly fresh, complete authorized catalog.

Coverage preserves `complete/has_more/index_status/reason`. Original `next_cursor/query_ref/generation` remain in the mapping result. Cursors and query references are host transport metadata, not authority, and should not enter long-term context without need. The current runtime stores coverage and status timestamps while explicitly excluding these opaque cursors/query references.

Stable fact keys depend on source and entity/field identity, not values, array indexes, or observation clocks. Semantic revisions bind fact values, provenance, availability, coverage, and archive generation. They exclude observation/receipt/expiry times, status timestamps, opaque cursor/query-reference values, and evidence pointer array positions. JSON object key order is canonicalized; numbers use `json.Number` to preserve precision. After array reordering, pointers still locate the actual new response. Persistence must permit evidence-location and clock refresh under the same semantic revision without unnecessarily changing task generations.

## Bounds and validation

Total input is limited to 64 KiB and each tool to 32 KiB. JSON depth is at most 16, with at most 10,000 parsed value tokens. Individual strings, fact text, and evidence values are limited to 4,096 bytes. There are at most 200 facts, at most 16 input citations per archive item and 16 citations per fact, and at most 256 KiB total output. Coverage reasons are limited to 512 bytes, index status and generation to 256 bytes each, and each source to 600 status timestamps and 64 KiB of metadata. Nonempty metadata cannot be whitespace-only. Oversized content is never truncated. Validation uses the repository's actual integration types for required fields, types, and exact field casing; unknown fields, duplicate JSON keys, duplicate entity IDs, invalid UTF-8, and NUL are rejected.

Invalid DTOs invalidate only the corresponding tool's sources. Resource-limit and caller-contract failures return an explicit error and an empty projection. Consumers must not treat an error as a successful empty collection that replaces history.

Synthetic tests cover actual Home/member/archive DTOs; pagination and permission omissions; expiry and future clocks; identical names with different IDs; renaming and reordering; instruction text remaining facts; original/confirmed/asserted evidence; multiple citations and original-document provenance; semantic revision stability; and depth/size bounds. No real Core, credentials, or household content are accessed.

```sh
go test -race ./internal/agentcontext
go vet ./internal/agentcontext
```

Contract references: [integration DTOs](../../internal/integration/types.go), [archive DTOs](../../internal/archive/search.go), [Home MCP](../../internal/homemcp/server.go), and [archive multiple-citation producer](../../internal/store/archive_search.go). These tools provide no personal-goal list. Archive task reads separately require known task IDs; this initial mapper does not call them.
