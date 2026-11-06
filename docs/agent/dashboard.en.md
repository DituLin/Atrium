# Agent operations console

[中文](dashboard.md) · [Capability inventory](capabilities.en.md)

The console is embedded in the Agent binary by `internal/agentserver`; it needs no separate frontend build or external fonts. The listener must use a numeric loopback address. The service command additionally validates Host to resist DNS rebinding. The static page shell is public, while every `/api/` request requires a bearer credential. Operators enter the credential manually; it remains only in page memory and is cleared on reload or lock. It is never put in URLs, cookies, localStorage or sessionStorage.

## Workflow

After connecting, browse Overview, Inbox, Outbox, Tasks, Audit and Tools. The page refreshes every 5 seconds and suspends automatic refresh while hidden. Tasks show autonomy level, state, attempts, dependencies, structured results and deliverables. Operators can cancel, retry or renew approval. Audit includes both task events and individual execution attempts.

For text tasks, enter a goal and instructions. Context digestion, document drafting and planning accept text; other capabilities accept their defined fields through advanced JSON. “Submit for delivery confirmation” on a completed task includes the artifact manifest in a `delivery.review` task. That capability writes a local delivery receipt; it does not send email or publish externally.

Document drafting and task planning default to sensitive operations that share data with the configured external model. Outbox explicitly labels external model data sharing and shows the exact input plus completed-dependency summaries, full-result hashes and links to the original task evidence. Local delivery has a separate label and is not presented as external sending. Sensitive tasks with dependencies only create actionable approval requests after those dependencies complete.

Outbox displays the complete action payload, approval digest and expiry. Approval binds the current digest and task version; stale or duplicate approval returns a conflict. Expired requests can be renewed. Sensitive content is displayed as text, never rendered as HTML. Downloads must correspond to an artifact manifest in a successful task; the server verifies the path, byte count and SHA-256 and always serves an attachment.

The initial snapshot includes every active task and the latest 200 terminal tasks, plus recent runs and events. Dependency evidence binds the full result hash; changed evidence invalidates old approval. Counts reflect currently loaded tasks. “Load earlier task history” uses ID cursor pagination. Historical deliverables remain accessible through the single-task API and download route.

## API contract

Every API request uses `Authorization: Bearer <token>`. Every POST additionally requires an `Origin` exactly matching the request Host and scheme, such as `http://127.0.0.1:8790`, and `Content-Type: application/json`. CORS is not supported; forwarded proxy headers are not trusted as origin evidence. JSON bodies are limited to 256 KiB; unknown fields, trailing JSON and invalid types are rejected.

| Method and route | Input / behavior |
| --- | --- |
| `GET /api/snapshot` | Tasks, Inbox, Outbox, events, execution attempts and capabilities; task lease tokens removed |
| `GET /api/tasks/history?limit=50&before=<id>` | 1–200 historical terminal tasks per page; returns `tasks` and `next_cursor` |
| `GET /api/tasks/<id>` | Complete historical task with lease token removed |
| `POST /api/tasks` | `kind,title,input,source_key,dependencies,requested_level,priority,category`; 201 for new task, 200 for idempotent replay |
| `POST /api/tasks/<id>/retry` | `{}`; retry failure or renew approval |
| `POST /api/tasks/<id>/cancel` | `{}`; cancel a task, without implying reversal of external effects already performed |
| `POST /api/outbox/<id>/decision` | `{"digest":"<exact digest>","approve":true}`; actor recorded as `dashboard-operator` |
| `GET /api/tasks/<id>/artifacts/<index>` | Select a manifest artifact by index; 16 MiB download ceiling, exact size and SHA-256 checks |

Errors use `{"error":"stable_code"}` without exposing raw internal exceptions. Common statuses are 400 invalid input, 401 unauthenticated, 403 invalid origin, 404 missing item, 409 state conflict or artifact integrity failure, 413 size limit, 415 content-type mismatch, and 500 internal error. Responses use CSP, `no-store`, `nosniff` and framing prevention. Artifact reads use a restricted directory handle, rejecting traversal and symlinks escaping the directory.

## Reproducible acceptance

```sh
go test ./internal/agentserver
python3 -m unittest discover -s scripts/agent -p 'test_doctor.py'
go build -o /tmp/atrium-agent ./cmd/atrium-agent
npm --prefix scripts/e2e install
# Install bundled Chromium before the first Playwright browser run:
# npm --prefix scripts/e2e exec playwright install chromium
python3 scripts/agent/dashboard-smoke.py --binary /tmp/atrium-agent
```

Use `--browser-channel chrome` for installed Chrome or `--playwright-module /absolute/path/to/playwright` to reuse a package. `--output-dir /private/path/to/evidence` writes synthetic screenshots. The script creates a separate temporary configuration, random loopback port and private database, stops its service and removes state afterward, and never uses production household records.

Real Chrome acceptance on 2026-11-06 covered 1440px desktop and 390px mobile layouts, reduced motion, text task creation, artifact download, completed local delivery after human approval, history loading, execution records, lock, absence of browser persistence, and preventing a delayed history response from repopulating private DOM after lock. There was no horizontal overflow and zero JavaScript errors. API tests separately cover authentication, origin checks, body limits, lease redaction, stale approvals, retry/cancel, artifact tampering and directory escape. This acceptance does not establish external message delivery or live model connectivity.
