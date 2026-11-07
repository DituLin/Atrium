# Atrium Agent

中文 | [English](README.en.md)

Atrium Agent 是独立于 Core 的本地任务控制服务。它从明确配置的上下文文件和授权 Atrium MCP 读取信息，在私有 SQLite 中保存事项、执行、批准和产物，并提供受鉴权保护的本机监控台。

## 当前边界

此分支正在建设和验收中，不能把它理解为已经完成全部自主管家能力。已经实现任务账本、依赖任务图、有限并发、租约与重试、人工确认、私有看板、文件感知、受限 MCP、文档草稿和计划适配协议。已接入白名单 HTTPS 检索、隔离浏览器读取及 Atrium 文档解析器；具体范围见本目录的验收记录。实际模型、通知和部署状态也分别记录。

[项目选定文件访问](project-access.md)已在当前源码实现，尚未部署到生产 `c15ff64`。生产版本保留 18 个任务契约；源码新增 `project.snapshot` 后为 19 个。原生只读目录书签、名单摘要、持久授权代次、独立 TLS 1.3 证书固定通道和最终完成事务共同限定读取范围。当前没有真实项目、登录恢复或稳定跨发布签名的完整验收；合成测试和源码能力不能写成生产权限已经启用。

模型给出的计划不能授予权限。现有模型执行器没有任意 shell、隐式 MCP、用户扩展或浏览器登录会话。`delivery.review` 确认的是本地成果交付，不会发送邮件、发布网页或修改 Core。真实对外操作需要单独实现受控适配器和相应验收。

## 构建和启动

需要仓库要求的 Go 版本以及 Node 22.19+（仓库整体开发仍建议 Node 24+）。

```sh
make build-agent
cd adapters/agent
npm ci
npm test
cd ../..
python3 scripts/agent/doctor.py
./bin/atrium-agent init --data-dir /path/to/private/agent --config /path/to/private/agent/config.json
./bin/atrium-agent serve --config /path/to/private/agent/config.json
```

初始化拒绝覆盖已有配置。状态目录必须为 0700，数据库和 `dashboard.token` 为 0600。默认控制台为 `http://127.0.0.1:8790`；打开后输入本地 token，浏览器仅在内存中使用它，不写 URL、localStorage 或 sessionStorage。锁定按钮会移除私有内容。没有 token 的 API 请求返回 401。

以 [`deploy/agent/config.example.json`](../../deploy/agent/config.example.json) 为配置参考。路径必须为绝对路径；示例占位路径不能直接运行。不要把真实配置、token、模型凭据或家庭产物提交到 Git。

## 感知、计划和执行

`sources` 是操作员明确选定的文本文件列表，不递归扫描家庭目录。读取上限为 64 KiB，不接受源文件符号链接。内容摘要形成幂等身份，重复观察不会重复建立任务。优先级来自源配置；`context.digest` 提取未完成 Markdown 待办，保存带来源摘要的结果。

`mcp_config` 引用已有 `home-mcp` 私有配置。服务复用现有 MCP SDK 和 Core integration principal，读取家庭状态、获授权家庭成员及最多 10 条档案检索结果；缺少权限保留 unavailable，不提升权限。观察时钟和临时查询引用不进入变化身份。家庭资料保留在本地私有状态中，不写公共日志。

启用 `model_plans` 后，文件上下文可产生最多 8 个有序依赖子任务。模型只能选择宿主允许的工具；主任务成功后才开始子任务。计划先持久化，再创建子任务；重试复用同一份计划。独立子任务由有界 worker 并行推进。

个人上下文现在保存在独立账本中，记录明确写出的目标、偏好、事实和事项，保留来源行、首次与最近观察时间，以及可解释的优先级。删除、无法读取和明确完成分别处理；来源变化会在数据库事务中阻止旧版本计划及其尚未开始的子任务。启动时先重新检查来源，再启动 worker。详细语法和边界见[显式个人上下文](context.md)。默认只对提取到的未完成事项或明确目标生成计划；需要解释普通正文时，可在该来源上显式设置 `plan_unstructured: true`，模型分享仍需 Outbox 确认。

[公开来源持续监测](public-monitoring.md)可按明确配置的固定 HTTPS 来源长期执行：并行采集、核验产物、生成本地变化报告、保存已接受基线和下次检查时间。看板支持查看周期及暂停/恢复；连续三轮失败转入人工介入，并使用现有本地通知。该流程不调用模型、不读取私人资料、不自动安装或发布。

[公开证据研究目标](public-research.md)已随固定版本 `c15ff64` 部署：在已接受监测证据之上，保存模型规划、并行分析、字段核验、有限修订和人工本地交付状态。它只支持限定包元数据，建议仍标为未验证。生产计划等待 Outbox 的模型披露确认；真实模型完整闭环的验收来自独立临时服务。

任务等级描述宿主工具的交付范围，当前推进评估另行说明是否可自动执行、需要等待还是需要人工参与：内置资料整理默认 L1，规划 L2，草稿与补丁候选 L3，本地人工确认交付 L4；目前没有默认 L5 的内置工具。等级不是已完成验收或敏感操作权限。具体类别、实时等待原因、历史记录兼容与验证缺口见[任务评估](task-assessment.md)。外部或敏感能力必须进入 Outbox，确认绑定准确参数、策略版本和期限。待办来源、模型文字和网页不能批准自己。

## 工具与模型

- `context.digest`：从提供的文本整理待办并写入可核验产物。
- `repo.inspect`：在固定工作区执行固定的只读 Git 状态查询。
- `project.snapshot`：经独立授权的原生助手观察明确选定的普通 UTF-8 文件，校验完整性后生成私有产物；源码已实现、生产未部署，不开放给模型规划器。
- `atrium.snapshot`：通过现有权限过滤的 MCP 读取上下文。
- `document.draft`：通过配置的 Pi 或 Codex 适配器生成草稿。
- `task.plan`：生成并持久化受限任务图。
- `research.fetch`：从精确主机白名单获取有界 HTTPS 内容，拒绝私有与保留地址。
- `browser.inspect`：取得同样受限的网页后，在禁用脚本、禁止网络的隔离 Chromium 中提取文本。
- `document.extract`：按操作员配置的源 ID 读取 TXT/Markdown/CSV/DOCX/XLSX；PDF 需要独立安装 Atrium 原生解析助手。
- `development.snapshot`：读取已登记仓库固定提交中的明确文件集合，不执行仓库代码。
- `development.propose`：获准共享快照后生成结构化变更，由宿主静态校验并交付差异、清单和候选 ZIP；这是 L3 中间成果，尚不自动测试或改写原仓库。见[研发补丁候选](development.md)。
- `development.test`：对明确启用 `go-stdlib-v1` 的来源，自动在专用 VM 内测试基线和候选，交付独立 L3 报告；不修改原仓库。见[隔离研发测试](development-testing.md)。
- `delivery.review`：批准后核对全部选定产物哈希，生成本地交付回执。

当前分支的 `document.draft` 会为直接依赖保存证据覆盖清单：任务身份、结果摘要、产物 SHA-256、受限来源信息，以及正文完整纳入、截断、遗漏或非文本的状态。所有产物先校验完整性，文本公平分配 32 KiB 提示预算；二进制正文不进入模型。清单保存在任务结果的 `evidence_manifest` 中，覆盖不等于事实正确或目标完成。此变更已包含在 `c15ff64` 生产发布；模型策略指纹已更新，旧模型审批已作废并重新进入待确认状态。

模型配置只通过一个 0600 JSON 环境文件注入到单独子进程；可用变量和 Pi/Codex/Superagent 配置见[适配器说明](../../adapters/agent/README.md)。进程有时间与输出上限，取消会终止进程组。不要把当前聊天中的连接器权限当作后台服务自动拥有的权限。

`model_data_policy` 默认 `approval`：`task.plan`、`document.draft` 与 `development.propose` 在调用外部模型前进入 Outbox。确认显示主模型与可选 Superagent 接收方、准确输入、依赖成果及其哈希；依赖未完成时不会提前申请确认。参数、依赖成果或配置策略变化会使原授权失效。`operator-approved` 只适用于操作员已明确授权的模型与数据范围，不是关闭所有人工确认。模型配置或适配器更新后须重启服务。模型生成的 `research.fetch` 和 `browser.inspect` 子任务还会针对具体 URL 申请独立确认，显示可接收请求的主机（包括允许的重定向站点）；批准规划不等于批准向新网址传输查询参数。宿主强制的确认不能被模型输出移除。

每小时执行次数在数据库事务中限制，并在重启后保留；默认 24 次、2 个 worker、单任务 120 秒。Pi 有输出 token 上限；Codex CLI 的硬 token 上限未获验证，只承诺超时、输出字节和执行次数限制。费用未知时不报告为零。`max_storage_mb` 默认 1024 MiB，按数据库、WAL、产物、计划与日志统计，超限停止新感知和工具执行；它是准入保护，不是严格磁盘配额，并发写入及账本元数据可能小幅超出。活动任务最多 2000 个，终态任务保留并分页查询。服务日志轮转为单文件 10 MiB、最多 3 个旧文件、保留 7 天。

## 人工确认和看板

看板包含 Inbox、Outbox、任务、运行记录、事件、能力、产物及[后台运行观察](observability.md)。配置可用性与真实任务尝试证据分开展示；后台每分钟记录有界元数据采样，采样覆盖不等于连续健康；隔离 VM 的独立登录服务状态按时效展示，页面读取不会启动 VM。支持创建任务、取消、重试、批准、拒绝、历史分页及产物下载。任务 lease token 不提供给浏览器。产物下载按已登记 manifest 校验大小及 SHA-256，不接受任意文件路径。

`document.draft` 或 `development.propose` 完成后，周期性对账生成本地交付确认，研发交付绑定全部四份产物；启用固定测试配置时，先完成隔离测试报告并共同绑定。macOS 可通过 `desktop_notifications: true` 启用系统通知，通知仅包含待决策数量，不包含私人事项正文。系统是否展示横幅取决于 macOS 通知设置；看板 Outbox 始终是决策事实来源。

## 常驻和迁移

macOS 使用独立 LaunchAgent，不替换 Core：

```sh
python3 deploy/agent/install-launchd.py \
  --binary /path/to/release/atrium-agent \
  --config /path/to/private/agent/config.json \
  --log-dir /path/to/private/agent/logs
```

安装器拒绝覆盖已有同名服务。Linux 用户服务模板见 [`deploy/agent/atrium-agent.service`](../../deploy/agent/atrium-agent.service)，需要按实际安装位置修改。运行路径应固定到版本目录；迁移时重新安装锁定的 Node 依赖、调整路径和本机凭据引用，不复制源机器的登录认证来冒充新机器授权。

使用[备份与恢复工具](backup.md)获得在线 SQLite 一致快照、产物和计划，并校验哈希。默认排除凭据和日志，配置另以脱敏模板保存；恢复只允许新目录。不要直接复制运行中的 `.db` 文件，它可能漏掉 WAL。恢复后重新配置本机凭据与授权，不覆盖 Core 数据库。

## 验证

```sh
make test-agent
python3 scripts/agent/e2e.py --binary /absolute/path/to/bin/atrium-agent
```

端到端脚本只使用合成资料，启动真实进程和 HTTP 服务，验证感知、去重、产物哈希、鉴权、批准门控、重启恢复、篡改拒绝和本地交付。它不代表真实外部发布验收，也不能代替 24 小时或更长运行观察。

浏览器配置及网络限制见[浏览器说明](browser.md)，主机出现代理合成 DNS 时，`research_ips` 只允许操作员核实过的公网地址，仍验证 HTTPS 主机名；地址失效应更新配置并重启，不能放开私网访问。

相关材料：[项目选定文件访问](project-access.md)、[任务判断](task-assessment.md)、[结构化 Atrium 上下文](atrium-context.md)、[隔离研发环境](isolated-runner.md)、[验收记录](acceptance.md)、[固定提交发布](../../deploy/agent/release.md)、[生态调研](../research/2026-11-06-agent-ecosystem.md)、[本机能力发现](capabilities.md)、[实施计划](../plans/2026-11-06-atrium-agent.md)。
