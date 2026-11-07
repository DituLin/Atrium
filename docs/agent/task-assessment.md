# 任务类别、交付阶段与推进评估

中文 | [English](task-assessment.en.md)

隔离测试报告 `development.test` 为 L3。活动执行保留会让其他可领取任务显示 `waiting_runner` / `runner_job_active`；仅在确认清理后解除，不因超时自动视为安全。

任务等级描述内置工具能够交付到哪一步，推进评估说明这项任务此刻能否继续。两者都不是权限或成果验收凭证。例如，`context.digest` 可以完全自动执行，但其工作范围是 L1 信息整理；无需人工操作不等于已经端到端完成个人目标。

## 宿主类别和默认等级

本文表格对应当前源码的 19 个任务契约。生产 `c15ff64` 有 18 个，已包含四个 `public.research.*` 契约；新增 `project.snapshot` 及其原生通道尚未部署。任务契约数量不代表已配置或可执行的能力数量。

新任务的类别和等级由固定的工具契约推导。调用方填写的 `category` 不能改变已知工具的可信类别；模型也不能自行指定通过验收或提升等级。

| 工具 | 类别 | 工作阶段 | 默认等级 |
|---|---|---|---|
| `context.digest` | `context` | `understand` | L1 |
| `research.fetch`、`browser.inspect` | `research` | `collect` | L1 |
| `public.monitor.fetch` | `research` | `collect` | L1 |
| `public.monitor.report` | `research` | `produce` | L3 |
| `public.research.plan` | `research` | `analyze` | L2 |
| `public.research.analyze` | `research` | `produce` | L3 |
| `public.research.synthesize` | `research` | `produce` | L3 |
| `public.research.verify` | `research` | `verify` | L3 |
| `document.extract` | `document` | `collect` | L1 |
| `repo.inspect` | `repository` | `collect` | L1 |
| `project.snapshot` | `repository` | `collect` | L1 |
| `atrium.snapshot` | `context` | `collect` | L1 |
| `development.snapshot` | `development` | `collect` | L1 |
| `task.plan` | `planning` | `analyze` | L2 |
| `document.draft` | `document` | `produce` | L3 |
| `development.propose` | `development` | `produce` | L3 |
| `development.test` | `development` | `verify` | L3 |
| `delivery.review` | `delivery` | `human_review` | L4 |

L1 负责收集、整理或提取明确资料；L2 提供受限分析和方案；L3 生成中间成果；L4 的当前实现仅表示完整产物准备好后经过人工确认的本地交付流程。**内置工具没有默认 L5**：目前没有一个任务类型同时证明个人目标达成、结果自主验证和最终业务交付。

公开监测的两项任务只由宿主为已登记的持续目标创建，不接受模型计划或手动任务接口创建。`public.monitor.fetch` 读取当前目标版本绑定的公开来源；`public.monitor.report` 校验全部来源产物并生成本地报告。周期只有在完整证据与报告再次验收后才成为 `accepted`，这不把任何任务提升为 L5，也不结束持续目标。任务 `finished` 与周期 `accepted` 是不同状态；周期状态、变化摘要及暂停/恢复见[公开来源持续监测](public-monitoring.md)。

四个 `public.research.*` 契约只由宿主为已登记研究目标创建：规划为 L2，单源分析、综合和字段核验为 L3。`verify` 只验证指定公开包字段、来源哈希和引用覆盖的一致性，不能证明上游真实、推理正确或建议有效。模型步骤仍受 Outbox 披露许可约束；一次研究运行经人工本地交付不结束持续目标。详见[公开证据研究](public-research.md)。

`project.snapshot` 是 L1 文件观察：当前授权、精确名单、完整有界响应和产物哈希均须通过，仍不证明跨文件原子性、Git commit 或项目语义理解。它只接受显式操作员任务，不开放给模型规划器；目录授权不等于外部披露许可。详见[项目访问](project-access.md)。

新任务若指定低于该工具实际范围的 `requested_level`，会被拒绝，不能把草稿工作标成 L1 后仍照常执行。能力策略上限低于所需范围时，新任务也被拒绝；已有待执行任务会被阻止，不能通过批准或重试绕过。已运行的任务保留原批准范围。

历史重放保留原任务记录和幂等摘要，不批量改写历史等级、类别或审批。新的评估仍按当前宿主契约解释已知工具的范围。未分类的自定义能力保留原有兼容行为，显示 `unclassified` 和 `custom_verification_unknown`；其旧等级不是新的 L5 验收证明。

## 当前如何推进

评估读取任务、持久依赖、当前能力策略、上下文代际与新鲜度、审批载荷及期限、重试时间和每小时运行预算。它不依赖看板截取的最近历史，因此较早完成的依赖仍可正确判断。

| `advance` | 含义 |
|---|---|
| `ready` | 本次数据库评估未发现领取阻碍，仍须由调度器重新判断 |
| `waiting_dependencies` | 等待依赖完成，或先处理失败、阻塞、缺失的依赖 |
| `waiting_budget` | 当前每小时运行次数预算耗尽 |
| `waiting_retry` | 等待退避或租约恢复处理 |
| `needs_approval` | 缺少有效批准，或批准已过期、策略或证据发生变化 |
| `needs_configuration` | 能力未登记、未配置、范围不足，或阻塞状态需要明确重试 |
| `needs_selection` | 项目任务的授权代次、名单或状态已失效，需要明确重新选择/授权；旧任务不自动升级到新授权 |
| `waiting_companion` | 当前项目授权有效，但助手离线或已有同项目观察在运行；等待本身不消耗新尝试 |
| `needs_replan` | 来源代际、新鲜度或旧任务来源绑定已不满足要求 |
| `needs_outcome_review` | 外部或敏感执行结果不确定，需要先核实副作用 |
| `running` | 已领取的任务仍在运行 |
| `finished` | 该任务执行成功，不表示个人目标或内容质量已验收 |
| `stopped` | 已失败、取消、耗尽尝试次数，或处于不能自动推进的状态 |

`reasons` 可以同时包含多个原因。每项有固定 `code`、责任方 `owner`（`system`、`human` 或 `wait`）以及可选 `related_id`。例如，依赖未完成时可以同时显示 `dependency_pending` 和 `approval_after_dependencies`；不能提前批准尚未形成的完整证据。原因不会复制任意任务错误文本、模型结果或私有来源内容。

`needs_selection` 的固定原因是 `project_scope_changed`；`waiting_companion` 对应 `project_companion_unavailable` 或 `project_observation_active`。`active` 授权和仍未到期的 `connected_until` 是不同事实，服务启动会清空连接新鲜度；重新连接不自动改变授权代次。Claim/Complete 仍须再次核对，评估不会续期或授予文件访问。已被调度器取消的旧授权任务仍显示终态，不通过评估重新开启。

已完成、取消或正在运行的记录不会被评估重新开启。上下文过期不抹掉历史结果；未知副作用也不会被包装成普通取消或自动重试。

## API

以下接口与看板共用本地鉴权；未授权请求返回 401。请求不会触发模型调用、工具执行、审批刷新或任务写入。

- `GET /api/snapshot`：返回现有快照，以及 `task_profiles` 和 `context_sources`。
- `GET /api/tasks/assessments?ids=TASK_ID_A,TASK_ID_B`：一次评估最多 200 个不同任务，按请求顺序返回。
- `GET /api/tasks/TASK_ID/assessment`：评估一个任务，返回相同的数组包装。

`TASK_ID` 为占位符。空、重复或超出上限的 ID 请求返回 400；不存在的任务返回 404。批量接口整个请求失败时不会返回一部分成功结果。HTTP 评估设置 5 秒上下文期限。

两个评估接口均返回 `{"assessments": [...]}`。每个条目包含：

- 身份和时间：`task_id`、`task_version`、`task_status`、`as_of`、`profile_version`。
- 工作范围：`category`、`work_stage`、`level`、`scope`、`verification_gaps`。
- 推进依据：`advance`、`reasons`、`configured`、`policy_digest`、可选 `evidence`。

`policy_digest` 是当前基础能力策略摘要，不能代替包含具体任务限制的 Outbox 批准摘要。`configured` 只表示登记策略允许配置准入，不证明安装、凭据、连通性或实际工作可完成。

宿主 `task_profiles` 包含 `kind`、`category`、`work_stage`、`default_level`、`scope`、`checks`、`gaps`、`version`。其中 `checks` 是实现声明的检查契约，**不是当前任务逐项通过的记录**。固定契约也提供给模型规划器，并纳入模型配置指纹；模型输出仍须经过现有宿主工具和依赖校验。

## 历史证据与验证缺口

`evidence` 使用[能力执行证据](observability.md)的当前策略及历史策略区分。一次成功仅证明过去某次尝试成功；失败可能发生在工具调用前。没有证据时明确为 `unknown`，历史失败不会自动关闭权限或屏蔽队列，旧策略成功也不验证新策略。

目前明确保留这些缺口：

- 抓取、提取和快照不证明来源真实、研究充分或语义完整。
- 规划成功不意味着子任务成功，更不意味着目标完成。
- 草稿保存不证明事实正确或已获用户接受。
- `development.propose` 只静态校验结构、基础哈希、补丁和候选包。显式配置的 `development.test` 可另在隔离 VM 执行固定离线 Go 测试；其通过不证明测试覆盖完整或整个目标达成，也不会应用到原仓库。
- 本地交付回执不证明上游内容正确，也不代表对外发送或发布。

`ready` 仍有运行期不确定性。评估不会重新读取文件或凭据、检查产物当前磁盘内容、探测网络、运行模型，或预留 worker；它也不能代表全局感知屏障和存储准入检查已经通过。可执行任务会带 `runtime_preflight_not_evaluated` 提示。领取任务时重新检查数据库条件；感知过程中或感知失效尚未安全恢复时，运行时阻止新领取。后续实际执行仍可能失败。

相关：[显式个人上下文](context.md)、[人工确认与服务配置](README.md)、[研发补丁候选](development.md)。
