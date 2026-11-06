# Atrium Agent 模型适配器

中文 | [English](README.en.md)

固定 Pi SDK `1.5.0` 与 Superagent `safety-agent` `0.1.7`，将一次受限的文字生成或规划请求转换成 JSON 结果。Node >=22.19.0。适配器不执行计划，也不授予审批；工具执行、Outbox 与持久化由 Atrium Core 管理。

```sh
cd adapters/agent
npm ci --ignore-scripts
npm test
node run.mjs < /path/to/synthetic-request.json
```

输入只允许 `prompt`、`mode`、`context`，总大小最多 128 KiB，prompt 最多 32768 字符。每个进程只接受一个 JSON 文档：

```json
{"prompt":"为合成项目整理两步计划","mode":"plan","context":{"project":"Example"}}
```

成功输出 `{summary,text,plan?,usage,provider,model,safety}`，只有一行 stdout。失败退出 2，stderr 为 `{error:{code,message}}`；不输出原始提供商错误、凭据、模型思考或完整对话。

`draft` 返回文字。`plan` 要求 1–8 个步骤，每步为 `{id,title,kind,input,dependencies}`；kind 仅允许 `context.digest`、`document.draft`、`repo.inspect`、`atrium.snapshot`、`research.fetch`、`document.extract`、`browser.inspect`。重复 ID、未知依赖、循环、额外权限字段和截断结果会被拒绝。输入和模型输出都不能选择工具、端点或凭据。

## 显式配置

通过部署管理器将私有环境配置注入此子进程。不要把 key 放在命令参数、仓库或任务输入中。适配器不会查找用户 auth.json 或个人配置。

| 环境变量 | 含义 |
| --- | --- |
| `ATRIUM_AGENT_PROVIDER` | 必填的 Pi provider ID |
| `ATRIUM_AGENT_MODEL` | 必填的精确模型 ID |
| `ATRIUM_AGENT_API_KEY` | 显式运行时 key；优先于对应 provider 环境变量 |
| `ATRIUM_AGENT_BASE_URL` | 可选 OpenAI completions 兼容端点；只允许 HTTPS，或本机 loopback HTTP；禁止 URL 凭据、query 与 fragment |
| `ATRIUM_AGENT_TIMEOUT_MS` | 默认 60000，范围 1000–120000；包含 SDK 初始化和安全检查 |
| `ATRIUM_AGENT_MAX_TOKENS` | 默认 2048，范围 64–8192；Pi 模型输出 token 上限 |
| `ATRIUM_AGENT_SAFETY` | `off`（默认）或 `guard`；guard 对输入和输出均检查 |
| `SUPERAGENT_API_KEY` | guard 模式必需；缺失或服务失败时拒绝执行 |

已知 provider 可使用其对应 `OPENAI_API_KEY`、`ANTHROPIC_API_KEY`、`GEMINI_API_KEY`、`OPENROUTER_API_KEY` 或 `DEEPSEEK_API_KEY`，仍要求显式 provider/model。自定义兼容端点的费用无法推断，返回 `cost:null,costKnown:false`，不能把未知成本当成免费。

Pi 使用内存模型、凭据、会话和设置存储；资源加载器为空，不发现 AGENTS.md、Skills、扩展、MCP 或用户模型目录。工具列表为空，禁止默认 shell/文件工具。只有一个模型请求，关闭自动重试、压缩和缓存预热；重试由 Core 决定。进程具有硬超时。此限制依赖经过验证的 SDK 与依赖，不能代替整个 Node 进程的操作系统隔离。

Superagent 是实际 SDK 调用；guard 打开后会把待检查文本发给 Superagent 模型服务，并上报 token 计数。它不是权限隔离机制，也不能保证检测所有提示注入。以 JSON 文本包装输入，避免 URL 形状的文字被 SDK 自动下载。未配置时 `off` 明确显示 disabled，不声称已扫描。guard 的云端可用性尚未实测（无已配置 key）。

## 验证状态（2026-11-06）

测试通过，覆盖实际 Pi SDK 对本机合成 HTTP/SSE provider 的请求、空工具/项目上下文隔离、token 限制、模型错误脱敏、截断拒绝、DAG 校验、超时与 Superagent SDK 的模拟 HTTP 返回。此测试不等于真实云端模型通过。

使用已有 Atrium DeepSeek 配置与合成提示进行了真实 Pi 调用，未成功；独立最小请求返回 HTTP 402。当前需要恢复该服务账号的可用性或另行配置已授权 provider。没有读取或提交真实家庭上下文与凭据。长期运行验收由 Core 交付记录追踪。

## Codex CLI 备用适配器

`node run-codex.mjs` 接受相同输入并输出相同结果。必须显式配置 `ATRIUM_AGENT_CODEX_PATH`（绝对二进制路径）、`ATRIUM_AGENT_CODEX_HOME`（现有授权目录的绝对路径）和 `ATRIUM_AGENT_MODEL`。不复制或解析 token；只有 Codex CLI 读取自己的授权文件。当前只接受已验证的 `codex-cli 0.163.0-alpha.11.1`，其他版本需复验后修改代码中的版本白名单。

工作目录为新建空临时目录。使用 `--ignore-user-config --ignore-rules --ephemeral --sandbox read-only --strict-config`；禁止 shell/unified_exec、Apps、插件、hooks、浏览器、电脑控制、多 Agent 和网页搜索，关闭主机 Skills 发现。子进程仅继承明确的系统环境与授权目录；收到工具执行事件立即失败。命令参数由数组构造，任务内容经 stdin 发送。Codex 与 Node 适配器留在宿主管理的同一进程组，宿主取消可同时终止两者；本机超时、SIGTERM/SIGINT 或退出会终止直接子进程并清理临时目录。关闭 Codex daemon 自动启动。

Codex 没有在本轮核验中找到可配置的模型输出 token 硬上限；此路径使用时间和 1 MiB 事件/诊断输出上限，返回 `usage.outputTokenLimitEnforced:false`，不能把 Pi 的 token cap 描述为 Codex 保障。只读 sandbox 不等于完整进程的文件读取隔离；运行环境仍应使用专用 OS 用户。真实备用适配器合成调用已成功：`ATRIUM_CODEX_ADAPTER_VERIFIED`，输入 7207 / 输出 13 token；见 evidence/2026-11-06.json。

规划输入契约：`context.digest` / `document.draft` 的 input 为 `{text:string,title?:string}`；`repo.inspect` / `atrium.snapshot` 必须为 `{}`。依赖只能引用前面步骤。模型不能生成 `delivery.review` 或自行批准任务；Core 在实际产物验证后创建 Outbox。

扩展规划输入：`research.fetch` / `browser.inspect` 只接受 `{url:string}`（HTTPS、无 URL 凭据）；`document.extract` 只接受 `{source_id:string}`，不能传任意路径。若提供 context.capabilities，只允许 available=true 的能力；context.research_hosts 对两个 URL 能力执行精确 hostname 匹配，context.document_sources 约束文档 ID。Core 仍负责网络/IP、读取范围与权限的最终校验。根进程无需 HOME 环境变量；备用适配器从显式 ATRIUM_AGENT_CODEX_HOME 推导子进程 HOME。
