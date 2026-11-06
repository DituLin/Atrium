# Atrium Agent 开源生态调研（2026-11-06）

中文 | [English](2026-11-06-agent-ecosystem.en.md)

本文记录调研时核验的上游事实、依赖候选与集成建议；不是部署验收报告。GitHub API、npm registry 与一手文档已核验。版本固定不代表代码已完成安全审计，也不代表模型账号、远程服务或后台执行已可用。日期按 Asia/Singapore；执行主机 UTC 时间为 2026-11-06，未发现跨日期异常。

## 结论与复用边界

保留 Atrium Go Core / SQLite 作为任务、授权、Outbox、上下文与审计记录的权威。Pi 提供可替换的模型与工具执行层，Codex CLI 处理受限研发任务；复用现有 home-mcp、档案解析、Brain host 和 OpenClaw 接入。浏览器能力通过受控 Playwright MCP 工作进程提供。Superagent 是可选输入/输出安全检查，不能代替权限校验或持久任务调度。

这是一项基于当前仓库的工程选择：单机家庭系统优先降低运维依赖，避免同时引入多个持久工作流数据库。任务分解、依赖、租约、重试与人工确认应通过 Atrium 的统一状态机管理；SDK 会话不是任务数据库。

## 上游项目核验

| 项目 | 核验结果 | 建议 |
| --- | --- | --- |
| [Pi](https://github.com/earendil-works/pi) | 原 `badlogic/pi-mono` 已重定向至 `earendil-works/pi`；MIT；当前包作用域为 `@earendil-works`，1.5.0 含原生 MCP | 使用固定版本、项目内依赖与受控 Node 工作进程；不要照搬旧 `@mariozechner` 安装说明 |
| [Superagent](https://github.com/superagent-ai/superagent) | 当前为 `safety-agent` 安全 SDK，提供 guard / redact / scan；MIT；常规服务调用需要 API key | 可选安全适配器；未配置时明确显示 unavailable，不伪装成已执行扫描 |
| [Open-SuperAgent](https://github.com/DUXUCHONG/Open-SuperAgent) | 不同项目；README 描述并行规划/执行；skills、MCP 部分标为预留接口；核验时只有一次提交、无 release；README 声称 MIT，但递归树没有 LICENSE 文件 | 不作为生产依赖，也不复制源码；成熟度与许可证据不足 |
| [Codex 非交互运行](https://learn.chatgpt.com/docs/non-interactive-mode) | `exec --json` 提供事件；`--output-schema` 提供结构化最终结果；默认 read-only sandbox | 研发 worker 使用明确 sandbox、工作目录、超时与事件解析；不得开启 danger-full-access |
| [Playwright MCP](https://github.com/microsoft/playwright-mcp) | Apache-2.0；可使用可访问性树驱动浏览器；origin allowlist 不是安全边界 | 每次任务独立 profile；由操作系统/容器限制网络与文件，不复用个人浏览器登录状态 |
| [Temporal Go SDK](https://github.com/temporalio/sdk-go) | MIT；v1.50.0 要求 Go 1.26；需要 Temporal 服务 | 当前不引入；跨主机执行和更大吞吐量出现时再评估 |
| [LangGraph](https://docs.langchain.com/oss/python/langgraph/durable-execution) | MIT 仓库；支持 checkpoint、恢复与人工介入，副作用仍需幂等设计 | 本轮不增加 Python 编排运行时；可作为复杂图工作流后续候选 |
| [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk/tree/v1.7.0) | 仓库已经依赖 v1.7.0；LICENSE 正处于 MIT → Apache-2.0 过渡，部分原始贡献保留 MIT | 复用现有版本；保留完整上游许可，不能简化标成单一 MIT |

“Super-Agent”不是唯一项目标识。当前暂按维护中的 `superagent-ai/superagent` 配置可选安全能力，不能声称这已实现另一个同名框架。用户以后提供不同仓库 URL 时，应重新评估许可、接口与运行边界。

## 可复现依赖候选

以下 release commit 通过 GitHub `/commits/{tag}` 核验；npm 包通过 registry 核验。使用 lockfile 的 integrity 固定传递依赖，禁止部署时自动选择 `latest`。

| 用途 | 精确版本 | 不可变来源 |
| --- | --- | --- |
| Pi | `@earendil-works/pi-coding-agent@1.5.0` | [`f9a26365568127461c47a07a37dcb42c140a3ac5`](https://github.com/earendil-works/pi/tree/f9a26365568127461c47a07a37dcb42c140a3ac5) |
| Superagent SDK | `safety-agent@0.1.7` | npm `gitHead`: [`b53b3be8e1cb2ad903038ffd020071caa4a9d537`](https://github.com/superagent-ai/superagent/tree/b53b3be8e1cb2ad903038ffd020071caa4a9d537) |
| Codex CLI | `@openai/codex@0.167.0` | [`086ccc833bc9cf01024ad2dd6af7dbd421b6bf9a`](https://github.com/openai/codex/tree/086ccc833bc9cf01024ad2dd6af7dbd421b6bf9a) |
| Browser MCP | `@playwright/mcp@0.0.84` | [`be26c080edfae7c761db1e757c4aff9f6453b4d7`](https://github.com/microsoft/playwright-mcp/tree/be26c080edfae7c761db1e757c4aff9f6453b4d7) |
| 已有 Go MCP | `github.com/modelcontextprotocol/go-sdk@v1.7.0` | [`bc72835f62eb94d0fb484439f886b6885b075f36`](https://github.com/modelcontextprotocol/go-sdk/tree/bc72835f62eb94d0fb484439f886b6885b075f36) |

注册表来源：[Pi 1.5.0](https://registry.npmjs.org/@earendil-works/pi-coding-agent/1.5.0)、[safety-agent 0.1.7](https://registry.npmjs.org/safety-agent/0.1.7)、[Codex 0.167.0](https://registry.npmjs.org/@openai/codex/0.167.0)、[Playwright MCP 0.0.84](https://registry.npmjs.org/@playwright/mcp/0.0.84)。

注意：Superagent 的 GitHub latest release `node-v0.0.9` 与 npm 当前稳定版不一致；main 的包版本是 `0.1.8-rc1`，不能据此误装 prerelease。Playwright MCP 0.0.84 固定依赖 `playwright` / `playwright-core` `1.65.0-alpha-2026-10-30`，必须保留并验证对应浏览器版本，不得把它称作稳定 Playwright release。

核验时 upstream HEAD（研究快照，不是安装 pin）：Pi `7fd1ee05012259ab43882645117e2c9b40be75cd`；Superagent `c9e646271bf15cf7ea7b8e2de9de98008ea1099d`；Open-SuperAgent `d42261a2c38414c85b6815d345dac984cbe3953c`；Temporal SDK `72dabe87bba70ab346a4688c13b974dc181aa892`；LangGraph `5847733bcb186c26b32da5cc822eaf8a89deffeb`。

## 本机能力与配置建议

只读取程序位置和版本，没有读取凭据内容。实际工具清单仍须由运行时探测刷新。

| 本机检查 | 2026-11-06 观察 | 对集成的影响 |
| --- | --- | --- |
| Node / npm | 24.21.0 / 11.19.0 | 满足 Pi Node >=22.19.0 与 safety-agent Node >=18.17.0 |
| Go | 1.27.1；仓库 go.mod 为 1.25.0 | 本机能编译新 SDK不代表可以提升项目最低要求 |
| uv / Python | uv 0.11.3；Python 3.12 路径可用 | 可运行文档工具，但本轮不需要引入 Python 编排服务 |
| Pi | PATH 不存在 | 需项目内安装后验证；不能写成现成可用 |
| Codex | PATH 有入口，但 `--version` 报 darwin-arm64 vendor 二进制缺失 ENOENT | 能力状态应为 broken；先验证备用二进制或修复项目内固定安装 |
| Docker / Playwright CLI | PATH 不存在 | 不能假定容器隔离或浏览器运行环境已就绪 |
| GitHub CLI | PATH 可用 | 另行验证认证与 scopes，不能将存在等同于已授权 |

Codex 当前聊天提供的 MCP/Skills/浏览器工具属于宿主能力，不能假设新后台服务能继承这些工具、账号或审批机制。持久部署需要独立、可重建的 adapter、授权与健康检查。技能只记录批准的路径、版本/hash 与能力说明，不复制宿主 token、个人配置或真实家庭文档。

建议在单独 adapter 目录使用 `npm install --save-exact --ignore-scripts` 安装精确依赖，并提交 `package.json` / `package-lock.json`；干净机器使用 `npm ci --ignore-scripts`。浏览器下载、可选原生二进制和 postinstall 需求必须单独验证。依赖安装成功不等于模型端到端调用成功。

## Pi、Codex 与 MCP 集成契约

依据 [Pi CLI](https://github.com/earendil-works/pi/blob/v1.5.0/packages/coding-agent/docs/cli.md)、[CLI 集成](https://github.com/earendil-works/pi/blob/v1.5.0/packages/coding-agent/docs/cli-integration.md)和 [SDK](https://github.com/earendil-works/pi/blob/v1.5.0/packages/coding-agent/docs/sdk.md)：

- Go worker 可以启动固定路径的 Node/Pi 子进程，或调用 Node adapter；`createAgentSession()` 必须显式传入受控工具、资源和会话配置。
- JSON 模式返回 JSONL 事件；错误/中止可能不体现为非零退出码。RPC `prompt` 接受响应不代表执行完成；应等待 `agent_settled`，检查最终停止原因、usage 和产物。
- `--tools read` 本身不会移除 MCP 能力。隔离执行使用 `--no-mcp --no-extensions --no-skills --no-prompt-templates --no-context-files --no-approve`，再按任务显式开放必要能力。工具限制不是文件系统 sandbox。
- Pi 的基础工具包含 shell/写文件能力。禁止将工作目录设置成真实家庭数据根目录；工具与敏感环境变量使用白名单；不要加载任意仓库扩展。

Codex worker 应使用 JSONL、结构化结果 schema、明确工作目录和 `read-only` / `workspace-write` sandbox。记录 `turn.failed` / `error`，成功还要独立校验文件、命令与测试；命令退出 0 不等于目标完成。任务 prompts 通过 stdin 传递，不拼接 shell；不能把所有账号凭据注入 worker 环境。[官方非交互说明](https://learn.chatgpt.com/docs/non-interactive-mode)

MCP 工具发现与执行分离：登记 schema、来源、版本、只读/写入分类、所需 scopes 与成本；Core 决定本次调用是否授权。服务端工具注解和工具返回文本不是安全依据，外部内容不能增加权限。HTTP MCP 验证受众与 token 边界，禁止把客户端 token 透传给任意下游。[MCP 安全最佳实践](https://modelcontextprotocol.io/docs/tutorials/security/security_best_practices)

## 建议的自主等级与持久执行

下列是 Atrium 设计建议，不是上游项目声称已实现的能力：

1. 将“可完成程度”与“权限”分开。L5 表示在当前授权内可端到端验证，不表示可以自动发信、购买、删除、发布或导出敏感数据。
2. 感知记录带来源 ID、时间、作用域、内容摘要/hash 与去重键；模型提取的兴趣和待办保持 proposed，人工事实与推断分层。
3. 规划器输出经过 JSON Schema 校验的 DAG，限制节点数、深度、并发、token、工具次数与总时长；循环依赖及未知工具直接拒绝。
4. 执行器使用事务性 claim、租约、attempt、heartbeat、下次重试时间及父子任务关系。租约过期可恢复计算任务；外部副作用状态不明确时转人工核对，不能盲目重试。
5. Outbox 保存确切操作、目标、正文/参数 hash、必要证据、风险与审批有效期。内容改变使旧审批失效；执行前再次校验权限，拒绝/取消必须真实阻止执行。
6. 交付项包含产物路径/hash、验证命令及结果。看板展示实际事件、耗时、成本、工具调用与错误；私密数据、凭据、完整模型思考过程不进入公开日志。
7. 高风险动作由窄工具适配器执行，审批不能授权一段无限制 shell。后台 watcher 只读接入已批准上下文，自动产生的任务也受同一预算与权限策略。

## 必须保留的验收门槛

依赖安装与版本探测、无密钥启动、真实模型调用、真实 MCP 握手/调用、受控浏览器访问、计划与 DAG 调度、进程中断恢复、重试上限、审批修改/拒绝/过期、授权后实际执行、产物验证和后台重启必须分别留证。真实任务使用合成输入与受限工作目录开始，最后才接入获准的个人上下文。没有真实账号/网络授权的模块应保留 blocked/unavailable 状态，不能用 mock 成功代替真实闭环。

本轮研究仅验证来源与本机版本探测；实现和运行验收以对应交付记录为准。长期稳定性需要持续观测，短时 smoke test 不能证明 24 小时或七天稳定性。

## 同日集成补充

随后已在 [Agent 适配器](../../adapters/agent/README.md) 中安装固定版本 Pi/Superagent，并通过 21 项协议、隔离与错误处理测试。Pi 的真实云端调用遇到现有 DeepSeek 服务 HTTP 402；Superagent 无已配置 key，因此云端 guard 仍未验收。已验证宿主自带 Codex CLI `0.163.0-alpha.11.1` 的受限备用适配器真实调用（合成文本、现有授权），不是最新上游 `0.167.0` 的安装验收。npm 依赖审计报告 0 项已知公告，不等于完整安全审计。详情见[脱敏证据](../../adapters/agent/evidence/2026-11-06.json)。
