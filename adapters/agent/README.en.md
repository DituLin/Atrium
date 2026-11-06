# Atrium Agent model adapter

[中文](README.md) | English

Pins Pi SDK `1.5.0` and Superagent `safety-agent` `0.1.7`, converting one bounded writing/planning request into JSON. Requires Node >=22.19.0. The adapter does not execute plans or grant approvals; Atrium Core owns execution, Outbox and persistence.

```sh
cd adapters/agent
npm ci --ignore-scripts
npm test
node run.mjs < /path/to/synthetic-request.json
```

Only `prompt`, `mode` and `context` are accepted. Total input is limited to 128 KiB, with at most 32768 prompt characters. Each process accepts one JSON document:

```json
{"prompt":"Prepare a two-step plan for the synthetic project","mode":"plan","context":{"project":"Example"}}
```

Success emits `{summary,text,plan?,usage,provider,model,safety}` as one stdout line. Failure exits 2 with `{error:{code,message}}` on stderr. Raw provider errors, credentials, model reasoning and complete transcripts are not emitted.

`draft` returns text. `plan` requires 1–8 steps shaped as `{id,title,kind,input,dependencies}`. Allowed kinds are `context.digest`, `document.draft`, `repo.inspect`, `atrium.snapshot`, `research.fetch`, `document.extract` and `browser.inspect`. Duplicate IDs, unknown dependencies, cycles, extra permission fields and truncated responses fail validation. Neither input nor model output can choose tools, endpoints or credentials.

## Explicit configuration

Have the deployment manager inject private configuration into this child process. Never place keys in command arguments, source control or task input. The adapter does not discover user auth.json or personal settings.

| Environment variable | Meaning |
| --- | --- |
| `ATRIUM_AGENT_PROVIDER` | Required Pi provider ID |
| `ATRIUM_AGENT_MODEL` | Required exact model ID |
| `ATRIUM_AGENT_API_KEY` | Explicit runtime key, preferred over provider-specific variables |
| `ATRIUM_AGENT_BASE_URL` | Optional OpenAI completions-compatible endpoint; HTTPS or loopback HTTP only; URL credentials, query and fragment are rejected |
| `ATRIUM_AGENT_TIMEOUT_MS` | Default 60000, range 1000–120000; includes SDK setup and safety checks |
| `ATRIUM_AGENT_MAX_TOKENS` | Default 2048, range 64–8192; Pi model output-token cap |
| `ATRIUM_AGENT_SAFETY` | `off` (default) or `guard`; guard checks both input and output |
| `SUPERAGENT_API_KEY` | Required in guard mode; missing key or service failure blocks execution |

Known providers may use their corresponding `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `GEMINI_API_KEY`, `OPENROUTER_API_KEY` or `DEEPSEEK_API_KEY`, still requiring explicit provider/model selection. Custom endpoint pricing is unknown and reported as `cost:null,costKnown:false`, not free usage.

Pi uses in-memory models, credentials, sessions and settings. An empty resource loader prevents AGENTS.md, Skills, extension, MCP and user-model discovery. The tool list is empty, including default shell/file tools. Only one model request is permitted; automatic retries, compaction and cache warming are disabled. Core owns retries. A hard process timeout applies. These controls depend on the verified SDK/dependencies and do not replace operating-system isolation of the Node process.

Superagent uses the actual SDK. Enabling guard sends checked text to Superagent model services and reports token counts. It is not an authorization boundary and cannot guarantee detection of every prompt injection. JSON wrapping prevents URL-shaped text from triggering SDK downloads. Disabled mode explicitly reports disabled rather than claiming a scan. Cloud guard availability has not been validated because no key is configured.

## Validation status (2026-11-06)

Passing tests cover actual Pi SDK requests to a synthetic local HTTP/SSE provider, empty tools/project-context isolation, token limits, sanitized model failures, truncation rejection, DAG validation, timeout and Superagent SDK responses through simulated HTTP. This does not establish live cloud-model success.

A live Pi call used existing Atrium DeepSeek configuration with synthetic text and failed; an independent minimal request returned HTTP 402. That account/service must become available or another authorized provider must be configured. No real household context or credentials were read into prompts or committed. Core delivery evidence tracks long-running acceptance.

## Codex CLI fallback

`node run-codex.mjs` accepts and emits the same protocol. Explicitly configure `ATRIUM_AGENT_CODEX_PATH` (absolute executable), `ATRIUM_AGENT_CODEX_HOME` (absolute existing authorization directory) and `ATRIUM_AGENT_MODEL`. Tokens are neither copied nor parsed; only Codex CLI reads its authentication. Currently only verified `codex-cli 0.163.0-alpha.11.1` is accepted; revalidate before changing the version allowlist.

Each invocation uses a fresh empty temporary directory and `--ignore-user-config --ignore-rules --ephemeral --sandbox read-only --strict-config`. Shell/unified_exec, Apps, plugins, hooks, browser/computer control, multi-agent and web search are disabled, as is host Skills discovery. The subprocess receives only selected system environment and its authorization directory. Tool execution events cause immediate failure. Arguments are arrays; task text uses stdin. Codex stays in the same host-owned process group as the Node adapter so host cancellation terminates both. Local timeout, SIGTERM/SIGINT and exit terminate the direct child and clean up the temporary directory. Codex daemon auto-start is disabled.

No configurable hard model-output token cap was established for Codex in this investigation. This path uses time and 1 MiB event/diagnostic output limits and reports `usage.outputTokenLimitEnforced:false`; Pi's token cap must not be described as a Codex guarantee. Read-only sandboxing does not provide complete process filesystem-read isolation; use a dedicated OS account for deployment. The complete fallback adapter passed a live synthetic call: `ATRIUM_CODEX_ADAPTER_VERIFIED`, 7207 input / 13 output tokens; see evidence/2026-11-06.json.

Plan inputs: `context.digest` / `document.draft` take `{text:string,title?:string}`; `repo.inspect` / `atrium.snapshot` require `{}`. Dependencies must reference earlier steps. The model cannot produce `delivery.review` or approve work; Core creates Outbox entries after actual artifact verification.

Extended plan inputs: `research.fetch` / `browser.inspect` accept only `{url:string}` (HTTPS, no URL credentials); `document.extract` accepts only `{source_id:string}`, never arbitrary paths. When context.capabilities is supplied, only available=true capabilities are accepted. context.research_hosts applies exact hostname matching to both URL capabilities; context.document_sources limits document IDs. Core remains authoritative for network/IP, read-scope and permission checks. The host does not need HOME in its environment; the fallback derives the child HOME from explicit ATRIUM_AGENT_CODEX_HOME.
