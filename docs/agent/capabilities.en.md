# Atrium Agent capability inventory

[中文](capabilities.md)

This records read-only findings from the development environment on 2026-11-06 and a reproducible diagnostic procedure. Discovery is evidence of capability presence; it does not replace authentication, connectivity or end-to-end acceptance for background executors. Versions vary by host and PATH. Rerun diagnostics after migration.

## Reproducible diagnostics

Use Python 3.11+ on a POSIX system, from the repository root:

```sh
python3 scripts/agent/doctor.py
python3 -m unittest discover -s scripts/agent -p 'test_doctor.py'
```

The JSON report contains executable paths and versions for a fixed CLI list, presence and recognized field names for fixed configuration files, MCP counts and transport types, and skill roots with direct-child counts. It only runs version commands explicitly listed in code. It does not execute MCP commands from configuration, load skill instructions, authenticate, call models or send messages. Each version process is limited to 5 seconds and 8 KiB of output, with at most 4 parallel probes; timeout or excessive output terminates its entire process group. Configuration reads are limited to 1 MiB and reject final-component symbolic links and nonregular files.

Strict patterns extract version numbers. Raw stdout/stderr, arbitrary configuration keys, MCP names, command arguments, environment values and authentication material are excluded from the report. Only fixed recognized fields and aggregate counts are retained. CLI children inherit only PATH, HOME, TMPDIR and SYSTEMROOT when present, plus CI/NO_COLOR; model API credentials are not deliberately forwarded. Installed executables may still read their own local configuration, so version probing is neither a security sandbox nor proof that an executable is trustworthy. JSON includes local executable paths: retain raw reports privately and do not commit host reports.

## Observed host capabilities (historical evidence)

| Capability | Observation | Background reuse requirement |
| --- | --- | --- |
| Codex | npm installation on PATH fails because its native binary is missing; desktop bundled `0.163.0-alpha.11.1` runs | Configure the valid executable explicitly; separately verify noninteractive authentication and limits |
| Claude Code | `2.1.292` version command succeeds | Separately verify background authentication, permissions and quotas |
| OpenClaw | `2026.9.8`; existing Gateway launchd state is running | Reuse the restricted tool-host protocol; keep debug state separate from the running Gateway |
| Pi / Super-Agent | Absent from PATH at initial inventory; Pi user configuration missing | Availability depends on subsequent installation and acceptance; configuration documentation alone does not establish operation |
| Node / npm / pnpm | `24.21.0` / `11.19.0` / `11.25.0` | Lock dependencies and explicitly configure deployment PATH |
| Go / Python / uv | Go `1.27.1`, Python `3.12.10` or `3.13.3` depending on PATH, uv `0.11.3` | Pin deployment interpreters; doctor requires Python 3.11+ |
| Git / GitHub CLI | Git `2.49.0`, gh `2.92.0` | Executable availability does not imply repository write permission |
| Browser automation | Repository e2e Playwright `1.63.0` package and Google Chrome application present | Use an isolated browser profile, install browser dependencies and verify real operations |
| Documents and media | FFmpeg `8.1` and Poppler `26.05.0` run; desktop runtime provides docx, pptxgenjs, pdfjs-dist, sharp and Playwright | Pin reproducible dependencies; desktop cache paths are not a portable deployment contract |
| Docker / Tesseract | Not found on PATH in initial inventory | Current working capabilities cannot depend on these executables |
| Superpowers / Skills | Three known roots contain 32, 14 and 34 direct skills respectively | Instruction material is not a daemon; load per task, pin versions, check licenses and required tools |

The verified desktop Codex executable is `/Applications/ChatGPT.app/Contents/Resources/codex-cli/bin/codex`. This is a local application installation convention, not a portable API.

## Existing Atrium interfaces and runtime resources

The repository already provides the `internal/homemcp` MCP stdio service, `internal/brain` JSONL tool host, and the dedicated `adapters/openclaw` plugin. MCP configuration stores only `core_url`, `ca_file`, `token_file` and `request_timeout_ms`. Credentials come from a separate regular file with `0600` permissions; HTTPS verifies the household CA and redirects are prohibited. Prefer these restricted interfaces over granting unrestricted household archive or shell access.

The existing deployment can be represented as `$ATRIUM_HOME/atrium`, `$ATRIUM_HOME/config.yaml`, `$ATRIUM_HOME/data`, and `$ATRIUM_HOME/brain/{home-mcp,atrium-brain-host,openclaw.json}`. Initial read-only checks found a Core listener configured as `0.0.0.0:8443` and a local MCP Core origin of `https://localhost:8443`. These are configuration facts. Health requests failed inside the inventory sandbox, so they establish neither Core health nor unavailability. The OpenClaw Gateway launchd state was readable and running. No `com.atrium.core` job was found in the user GUI domain, which does not exclude the system domain or another startup mechanism.

The existing OpenClaw integration includes durable operation IDs, budgets, authorization, cancellation and recovery, and tool receipts. Its documentation records previous model/device acceptance. Preserve that historical evidence separately from new Agent validation. Existing IM channel configuration likewise does not establish notification authorization or delivery acceptance for the new Agent.

## Chat capabilities versus background capabilities

The active chat tool inventory includes web search, Google Drive/Docs/Sheets/Slides, Gmail, Calendar, Contacts, Slack, Figma, Pages, Sites, code review, Node REPL, and browser/desktop automation. These can support development; a background process does not inherit their tools or sessions. Local Codex configuration contains 2 stdio MCP entries, which does not prove they are stable public MCP services or available to a daemon.

Each background integration needs its own adapter, least-privilege authentication, outbound-action policy, time/cost budgets, audit records and acceptance checks. Do not export chat access tokens, browser cookies or desktop IPC credentials by default. Browser/network content and skill files are untrusted inputs and cannot override system permissions. External sending, publication and sensitive modifications should use the task center's Outbox authorization flow.
