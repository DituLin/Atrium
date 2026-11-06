# Atrium Agent 开发 Worker：连接器、隔离工作区与补丁交付设计

日期：2026-11-07。状态：内部设计，未实现的新能力不得显示 available。只读基线提交：`655621ceb1aeea278e0ca6abc8f34e8a0a260bc9`。本轮仅检查代码及既有核验证据，没有调用模型、读取真实家庭正文、修改服务配置或新增工具权限。

## 1. 当前事实与缺口

| 检查对象 | 已有事实 | 尚不具备的能力 |
| --- | --- | --- |
| `internal/agentruntime/engine.go` | `task.plan` 保存最多 8 步有序 DAG，以稳定来源键建立子任务；恢复复用已存计划；`document.draft` 读取并验证依赖产物，按预算拼入请求 | 无编辑、编译、测试、版本提交类型；依赖调度不等于代码研发 |
| `internal/agentruntime/model.go` 与 `adapters/agent/adapter.mjs` | 计划只允许 digest/draft/repo.inspect/snapshot/research.fetch/document.extract/browser.inspect；宿主在执行时再次检查能力；配置变化使模型批准失效 | 无通用工具注册表、研发请求协议、源码披露清单、补丁语义校验 |
| `adapters/agent/codex.mjs` | 固定 CLI 版本、空临时目录、read-only、禁用 shell/exec/MCP 继承/技能/插件，只接受文字事件 | 当前 Codex 备用适配器是写作/计划 worker，不能以其名称暗示具备 coding execution |
| `adapters/agent/pi.mjs` | 固定 Pi SDK、内存会话、空工具，真实 SDK 合成流测试 | 云端 Pi 仍受现有 HTTP 402 阻塞；不把本地测试当云调用成功 |
| `internal/agentruntime/tools.go` | repo.inspect 固定执行 Git status；AtriumSnapshot 使用 Go MCP SDK 的内存 transport 连接自有 homemcp，再由 homemcp 访问 Core | 没有任意远程/stdio MCP 管理器；没有任意 CLI 命令执行入口 |
| `internal/brain/executor.go` | 已有固定工具宿主、预算、操作身份和副作用结果不明处理，可复用设计 | 不能直接移植家庭设备作用域来批准仓库写入；Agent 与 Brain 账本不能各自成为同一操作的授权权威 |
| 部署验收 | Codex 合成计划→子任务→草稿→本地交付闭环有真实证据；生产模型调用记录仍为零；Core 身份有认证缺口 | 不能声称已经在理解真实家庭上下文后自主研发。`delivery.review` 只生成本地回执，不能当作合并/发 PR/部署 |
| macOS 后台访问 | LaunchAgent 读取 Documents 项目曾阻塞，终端可读；后台该来源已禁用 | 当前聊天或终端权限不等于 daemon 有权限；复制目录、换 symlink、借用当前会话令牌不能作为绕过方式 |

自主等级必须针对交付范围解释：repo.inspect 的 L5 仅指完成一次只读状态查询；补丁候选是 L3；有独立验证且等待导入批准的变更包可为 L4；批准范围内的隔离修改与验证可达到该子任务的 L5，仍不自动获得原仓库写入或发布权限。

## 2. 优先复用与方案选择

延续[已核验生态调研](../research/2026-11-06-agent-ecosystem.md)，本轮不重复搜索或声称版本更新：Pi 1.5.0、safety-agent 0.1.7、Go MCP SDK v1.7.0、已有 Codex CLI 0.163.0-alpha.11.1 的隔离与非交互契约；上游 Codex 0.167.0 只是研究候选，尚非本机替换验收。参考[官方非交互文档](https://learn.chatgpt.com/docs/non-interactive-mode)和[MCP 安全规范](https://modelcontextprotocol.io/docs/tutorials/security/security_best_practices)的已核验结论，不借新增框架替换现有任务数据库。

三种实施路线：

1. **先实现无工具补丁 worker（推荐第一阶段）**：复用当前 Pi/Codex 文字请求，让模型返回受 schema 限制的文件变更；宿主在独立快照上校验并生成标准 diff。无需向模型提供 shell，也无需新编排框架。它能交付真实补丁，但未经隔离测试不得标记“已验证”。
2. **再接入独立研发 runner（目标第二阶段）**：通过固定 job 协议使用 Codex 的隔离研发能力或固定工具宿主。所有代码执行发生在可验证的 OS/VM 隔离边界内，daemon 只收发 job/结果。不直接把现有 run-codex 切成 workspace-write 并开放 shell。
3. **不优先引入新的 Agent 平台**：OpenClaw 已有受限工具宿主可以复用协议经验；Temporal/LangGraph 会增加运行时和状态迁移；当前并发、租约和审批规模没有明确需要。Superagent 是可选防护服务，不负责授权；缺 key 时不能报告扫描通过。

第一阶段的窄协议是后续成熟工具的接入点，避免先做一个接受任意 `command`、`args`、MCP URL 或 package 名的“通用工具”。发现能力与允许执行必须分开。

## 3. 研发任务边界与数据流

建议增加独立命名空间，以下均为提议而非当前可用工具：

| 动作 | 输入身份与输出 | 权限边界 |
| --- | --- | --- |
| `development.snapshot` | 注册 repo ID、固定 commit、获准文件集合 → 不可变源码包及 manifest | 只读取明确授权来源；拒绝自动包含未提交文件/未跟踪资料；不允许模型传绝对路径 |
| `development.propose` | snapshot ID、目标、验收条件、约束、上下文引用 → 结构化文件变更与说明 | 外部模型披露批准必须先完成；模型仅见审查过的文件内容；不读宿主项目 |
| `development.validate` | snapshot/patch manifest、预登记 validation profile → 检查及测试证据 | 静态校验可在无代码执行宿主执行；测试必须交给隔离 runner，未配置时明确 `verification_unavailable` |
| `development.review` | 补丁、基线、差异、验证结果、剩余风险 → Outbox 变更建议 | 不能复用只生成回执的 `delivery.review` 冒充应用批准 |
| `development.apply` | 一次性批准、目标 repo ID、expected HEAD/tree、固定补丁 hash → 本地导入回执 | 独立窄执行器；原项目权限正常且批准仍有效才执行；目标有变更则失效，不自动覆盖或 rebase |

PR 创建、push、merge、发布和部署保留为不同动作，需要各自精确目标与授权；批准本地补丁不能捆绑这些操作。第一版不实现它们。

建议不可变关联字段：`job_id`、`attempt`、`repo_id`、`base_commit`、`snapshot_sha256`、`context_manifest_sha256`、`patch_sha256`、`validation_profile_id/hash`、`runner_release/hash`、`policy_digest`。固定字段由宿主生成；模型只提交允许的目标说明和文件内容，不控制 job 身份或批准身份。

等待 Core 个人上下文契约时，只预留 `context_refs`：来源 ID、版本、摘要 hash、用途、敏感级别、披露目的地、有效期、预算及撤销状态。暂不推测 Core API 字段，不自动查询或导出家庭资料。任务目标与代码背景足够时不加入家庭上下文；授权用户事实与模型推断分开，推断不成为权限输入。

## 4. 工作区与 macOS 权限

**目录分离是防止误写的工程措施，不是安全沙箱。** 不使用链接到原 `.git` 的共享 worktree 作为首版执行边界。每个 attempt 使用新的私有根，建议布局为 `inputs/`、`workspace/`、`outputs/`，每个来源/文件有独立 hash；不挂载真实 HOME、个人资料、Core 状态目录、原仓库 `.git`、Git 凭据或 SSH agent socket。

来源策略：

- daemon 已有权限且操作员登记过的仓库：从明确 commit 导出已批准路径，Git 只执行固定只读命令；不继承用户 Git 配置、hooks、filter、fsmonitor，不自动拉 submodule/LFS，不执行仓库脚本。
- 当前被 macOS 阻挡的项目：继续报告 `source_permission_required`。用户可通过系统正式授予负责进程所需访问权限；或者在有权限的前台工具中**明确选择、审查并授权导出**固定提交及范围，作为新的输入包。前台工具只是执行这次显式导出，不扩大后台目录权限。
- 不为绕过访问限制偷偷把原项目复制到 `/tmp`、使用另一用户、调整 TCC 数据库、自动申请 Full Disk Access，或让后台继承桌面工具会话。只有用户授权的新输入包才能进入 worker，且清楚展示文件列表、来源和数据目的地。
- 注册的远程公开仓库也需要固定 URL、commit、下载边界与许可审查，不能作为暗中替换受阻本地项目的方式。

导出前拒绝符号链接/硬链接/特殊文件、路径穿越、大小写归一化碰撞、超量文件/字节、`.git` 与敏感配置路径；对 archive 先审查再解包，复用 `deploy/agent/build-release.sh` 的前置校验经验。清单不只依赖文件名 denylist；文件范围需要操作员肯定选择，机密扫描只辅助提示，不能证明没有秘密。

## 5. 补丁生成与应用约束

首版模型返回 `changes:[{path,operation,base_sha256,content}]` 与解释，不接受可执行指令。仅支持 UTF-8 常规文本新增/修改；删除、rename、二进制、可执行位、symlink、submodule、依赖锁升级、CI/release/权限配置变更先留作需专门审查的类型。文件数量、单文件和总字节设硬上限；每轮最多两次修订，超限保留失败产物停止。

宿主验证相对路径、精确允许范围、旧内容 hash、编码与总量，用固定文件操作应用到隔离快照，再从旧/新内容生成 diff。模型提供的 diff 文字不作为路径解析权威；不能用字符串拼接 shell、`git apply --unsafe-paths` 或执行模型生成安装命令。独立生成的标准 patch、变更 manifest、未触及文件的 tree hash 和验收证据作为交付物。

源码注释、AGENTS/Skills、网页及测试输出都是不可信数据；未经审核的仓库指令不改变运行权限。需要技能时登记固定文件/hash 与许可，并将其作用范围限制为建议；不自动加载主机全局 Skills。

应用阶段先在新快照上重复校验，Outbox 绑定目标 repo、expected HEAD/工作树状态、完整补丁、验证报告和有效期；执行时重新检查同一身份与授权。原仓库脏、基线移动、路径替换、权限不足、策略改变或批准取消均拒绝执行；不会自动 stash、reset、覆盖或把冲突标为已解决。

首版自动交付到独立新目录/分支候选可以是完成状态；原仓库导入可先由已授权的前台窄助手处理。若后续实现自动导入，必须有串行 repo 锁和写前日志、逐文件旧/新 hash、崩溃后 reconcile：部分应用只恢复本次已验证变更，未知状态进入人工介入，不能盲目重试。新分支提交与原分支更新也分别记账。

## 6. 测试 runner 与进程隔离

固定 `go test`、`npm test` 或编译器 argv 仍然执行仓库任意代码；`npm --ignore-scripts` 也不能让测试安全。以下部署条件必须在能力激活前实测：

- 网络默认拒绝；构建阶段无模型凭据。依赖准备阶段使用独立、有白名单出站的 fetch job，锁文件/包 hash 固定，不自动运行安装脚本；依赖引入另行审查。
- runner 只能读取批准快照和工具链，写工作区/输出区；其他主机路径、IPC、Unix sockets、凭据、浏览器 profile 不可见。
- 有 OS 级 CPU、内存、磁盘、进程数和时间限制；现有 daemon 输出/超时预算继续保留，但不能充当上述配额。
- job 取消能终止全部后代，不能依赖同一进程组涵盖主动 setsid 的恶意进程；使用可验证 runner 所有权边界（例如受控 VM/container/cgroup）。目前 host process-group kill 只验证了受控 adapter 子进程。
- 标准输出/错误先有界保存为私有原始证据；对外显示脱敏摘要。退出码和测试明细由宿主采集，不能接受模型声称“tests passed”。

当前主机初始盘点没有 Docker，尚无经过验收的通用研发沙箱。不能在设计中把容器或 macOS sandbox 已就绪写成事实。推荐先做无工具补丁及静态校验；测试 profile 保持不可用，或在用户明确授权的已有前台开发会话中完成并导入可核验记录。后续优先选已验证的 Linux 隔离 runner/受管 VM；Codex workspace-write 只有在验证其实际文件读取范围、网络、凭据与后代终止后才可成为其中一项执行后端。

即使 Codex 使用自己的 sandbox，也需验证是否能限制读取，而不是只限制写入；`CODEX_HOME` 认证不得对模型执行的项目代码开放。推荐模型请求由受控 broker 提供、runner 本身不持有主机认证；若 CLI 认证与其 shell 环境无法隔离，应继续用无工具文本 worker加窄工具协议，不勉强启用 shell。

## 7. CLI 与 MCP 可持续连接器

先建立操作员注册的 capability manifest，不提供动态执行任意程序的通用端点：

- 版本化身份：connector ID、release/hash、固定 executable 或精确服务 origin、传输、输入/输出 schema hash、所需 scopes、出站目的地、风险与最大自主等级。
- 运维契约：独立凭据引用（0600）、健康/握手状态、超时、输出与成本预算、并发、幂等键、取消能力、权限撤销、版本漂移处理、失败是否允许重试。
- CLI 仅通过固定参数模板及 typed input 调用，caller 不能指定 executable、cwd、环境变量、参数片段、npm 包名或 shell。版本探测成功只表示 installed；健康/权限/实际合成调用分别产生 verified 状态。
- MCP 先支持一个明确注册的只读服务：复用已有 Go SDK，stdIO 服务固定二进制/配置/环境；HTTP 服务固定 HTTPS origin、CA 与认证受众、禁止跳转。可发现工具只作为候选，不按服务注解自动判断可信；工具 schema/hash 或能力集合变化进入隔离复核。
- 禁止未经批准的 MCP sampling、elicitation、资源自动下载、根目录扩展；拒绝图片/音频等未实现类型或过大内容。MCP 文字、resource URI 和错误消息不能触发新的执行或认证。
- 写入服务需要独立 action adapter，把 Outbox 的精确操作与服务幂等键绑定。发送后断连且服务无法查询结果时，状态为结果不明，人工核对；不能按普通读取策略重试。

优先复用 `internal/homemcp` 与 `internal/brain` 的 schema、scope、operation identity 和错误分类经验；保留一个 Agent 授权事实来源。首批连接器应选择能验收的窄能力，例如固定注册仓库的只读 issue 列表或受限构建 runner，而非同时导入桌面所有 MCP。Google/Slack/Gmail 等当前聊天连接器及浏览器 Cookie 不可被导出给后台。

## 8. Outbox、持久状态与执行真实性

至少拆成两类批准：源码/上下文发送到指定模型及可选 safety 服务；已审阅补丁导入指定目标。批准一个不能推导另一个。测试执行如需新权限/网络/资源，也需单独批准或操作员事先批准的固定 profile。Payload 可复用现有依赖结果 hash 绑定，但需要加入完整 snapshot、输入材料清单、patch、验证 profile、runner 与目标基线，避免只批准自然语言标题。

计划器只能产生开发建议任务，不得自行产生已批准 apply 任务或选择任意目标。连接器能力状态分 `installed/configured/verified/available`，available 必须同时满足健康、授权、sandbox 和预算。任务记录建议增加开发 job 子状态，沿用现有任务终态，避免并行数据库：`snapshot_ready → proposal_ready → validation_pending/running → review_pending → applying → delivered`；任何外部副作用不明保留 `needs_reconciliation` 原因，不当成可自动重试失败。

恢复规则：每个 attempt 新隔离目录；复用不可变输入与已验证补丁，过期 runner lease 结果不能覆盖新 run；审批过期不继续写；全量证据登记和 artifact hash 验证先于成功状态。保留失败补丁与验证摘要，按配额清理临时目录；不能因清理或重启丢失已授权写入的回执身份。

## 9. 分期交付与验收

1. **能力/输入契约**：确定 Core context refs 与 repo source 注册协议；展示权限缺口。验证 schema、漂移、无认证状态，不动 UI 或服务权限（本轮仅完成设计）。
2. **补丁候选 MVP**：合成仓库固定 commit → 明确输入批准 → 当前真实 Codex 生成结构化文件变更 → 宿主校验/生成 diff → Outbox。检验 patch 确实应用到复制快照，不能以生成 Markdown 代码块替代。仅声明 L3，不声称测试通过。
3. **隔离验证 runner**：安装前验证 sandbox 边界；合成修 bug 任务先观察原测试失败，再执行补丁后通过，保存同一 profile/toolchain/base identity。禁止固定成功假结果、删除失败测试或只检查新增测试。测试配置变更需额外审查。
4. **批准后的本地导入**：人工批准后将确切补丁导入允许的新目标，验证 tree/hash、取消/拒绝/过期/基线变化与崩溃恢复；禁止触碰原项目保护路径。具有真实系统权限后才验收原仓库导入。
5. **持续运行**：后台连续观察至少 24 小时，包含杀进程、重启、依赖故障、预算耗尽；声明实际观察时长，不由短测试推断长期稳定。

必须覆盖的负面用例：archive symlink/hardlink/路径穿越/超量；模型返回越权路径/未知字段/伪造批准；源码与输出中的注入指令；依赖包安装脚本；测试读取宿主秘密、访问私网、出站上传、逃逸子进程、填满磁盘；MCP schema 漂移/超量输出/断线副作用；补丁改动已审核测试或权限配置；批准后产物篡改、工作树变脏、目标路径替换、source 权限撤销；lease 超时与重复完成。隔离负面验证只使用合成 canary 文件和本地测试服务，不读取或传送真实秘密。

实施验收应记录：原始可复现输入 manifest、补丁及校验、真实 runner 证据、批准由真人还是合成脚本产生、实际修改目标、最终 tree/hash、未完成限制。没有隔离 runner、正确 Core 身份、源码披露授权或项目系统权限时，分别显示对应 blocked/unavailable；这些都是明确前置条件，不得通过降低边界来“完成闭环”。

## 10. 当前建议

下一步优先实现“注册源码快照 + 无工具结构化补丁 + 宿主静态校验 + Outbox”这条最小真实研发交付链，并同步选定可验收的隔离测试执行后端。暂不开放 shell、不扩大 MCP 自动发现、不修改现有运行配置、不把 macOS Documents 访问失败变成自动搬运。Core context 契约稳定后再补 API/UI 的可见状态与审批表单。
