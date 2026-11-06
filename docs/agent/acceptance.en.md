# Atrium Agent acceptance record

[中文](acceptance.md) | English

Date: 2026-11-06. This record separates implemented behavior, live verification and outstanding work. Short tests are not a long-running reliability guarantee. Public fixtures are synthetic; private configuration and artifacts are outside the repository.

| Module | Verified | Limits or outstanding work |
| --- | --- | --- |
| Persistent task center | SQLite transactions, idempotent discovery, L1–L5 capability caps, dependencies, bounded concurrency, leases/recovery, retries, cancellation and history pagination | Single host; no distributed scheduling |
| Human approval | Parameters, policy, recipient and dependency-result hashes are bound to consent; dependencies defer approval; rejection, expiry and renewed approval after change | External sending/publishing adapters are not implemented; `delivery.review` creates a local receipt only |
| File perception | Explicit sources, change deduplication, open-item extraction and planning trigger | No whole-home scan; priority mainly follows configuration/task policy, not complete personal long-term memory |
| Atrium MCP | Existing MCP SDK and permission filtering reused; scoped-read and change-deduplication tests | Existing host credential returns 401; a new read-only identity awaits user authorization. Live household perception is unverified |
| Pi | Pinned SDK installed; actual SDK against a synthetic streaming provider validates plans, drafts, timeout and truncation | Existing DeepSeek account returns HTTP 402; Pi cloud-model availability is not established |
| Codex | Live synthetic call using an already authorized CLI; plan→dependent subtasks→draft→human gate→local delivery succeeded | Approvals were simulated by the synthetic test script; no real household material was sent. Hard token quota unverified; cost unknown |
| Superagent | Pinned safety SDK, protocol, rejection and missing-key tests | Service key unavailable; cloud guard not validated or counted as active protection |
| Research/browser | Official MCP document fetched over HTTPS; Pi GitHub page read; real Chrome isolated rendering passed | Exact-host/public-address restrictions, page scripts disabled; no personal authenticated sessions or arbitrary interactions |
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
