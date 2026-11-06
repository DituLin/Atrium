# 公开证据研究目标实施契约

> **实施方式：**主协调者确定范围后，使用 `superpowers:executing-plans` 逐项实施；本文件只设计，不启动代码、模型或部署。

**Goal:** 对一个明确公开研究目标，完成真实模型有限规划、并行分析、汇合、可核验引用、有限修订、人工本地交付及来源变化后持续跟进。

**Architecture:** 增加关联现有 PublicMonitor 的研究目标/运行账本，复用现有任务、租约、预算、worker、Outbox、artifact 与周期调度。监测负责取得完整公开证据；研究只消费已验收周期，不自行联网。首版只解释包元数据，验收仅证明指定字段与证据一致、覆盖完整及本地批准交付，不能判定任意研究结论正确或宣布 L5。

**Tech Stack:** 现有 Go/SQLite、Codex/Pi 无工具 JSON 适配器、HTTP 看板。无新第三方框架。

状态：拟议契约，2026-11-07；所有新增名称均未实现，最终由主协调者冻结。依据 [完整目标审计](2026-11-07-agent-completion-audit.md)。

## 1. 选择与非目标

推荐“监测之上的窄研究账本”。直接把 `document.draft` 串在监测后最省代码，但没有研究代次、修订和交付判定，且每个中间草稿都会触发现有自动交付。重构所有任务为通用 Goal 影响面过大，缺乏当前真实验收。推荐方案新增最小领域状态，继续只有一套任务调度与审批。

首版 1–2 个研究来源，来自一个已配置 monitor；不增加 URL、路径、命令、外部工具、源码处理、个人上下文、自动安装或对外发送。明确是有界研究流程规划，不是任意问题自治。模型文字建议始终标“未验证”；人工批准是接受本地成果，不证明建议真值。

## 2. 配置与持久身份

新增 `Config.PublicResearchGoals[]`，最多 16 项：

```text
ResearchGoalSpec {id,title,monitor_id,objective,profile:"package-metadata-v1",priority}
```

id 规则复用 monitor ID；title≤200 字节、objective≤2048 字节，均为运营者明确提供的公开任务描述。monitor 必须存在、来源数≤2；只接受实际完整 JSON object，原始总字节≤16KiB，组合模型 prompt≤32768 字节，超限明确失败，禁止截断。目的地与模型审批策略继续来自现有模型配置，不新增自动放行开关。

新增三张有界表（通过 `ensureResearchGoals` 在现有 schema-3 Open 事务安装，升级旧库必须测试）：

```text
agent_research_goals(id PK, body JSON)
  ResearchGoal = Spec + generation,revision,state,
    current_run_id?,last_delivered_run_id?,last_considered_cycle_id?,
    last_considered_evidence_digest?,created_at,updated_at
  state = active | paused | needs_review | retired
  revision = SHA256(规范化 Spec + verifier_version)

agent_research_runs(id PK, goal_id FK, monitor_cycle_id FK, state, body JSON)
  ResearchRun = id,goal_id,generation,revision,monitor_id,monitor_generation,
    monitor_revision,monitor_cycle_id,evidence_digest,policy_digest,
    evidence:[PublicMonitorEvidence],repair_round(0..2),state,phase,
    validation_task_id?,delivery_task_id?,error_code?,created_at,finished_at?
  state = pending | running | awaiting_review | delivered | failed | rejected | superseded
  phase = plan | analyze | synthesize | verify | delivery

agent_research_tasks(task_id PK/FK,run_id FK,slot,round)
  UNIQUE(run_id,slot,round)
  slot = plan | analyze:<source_id> | synthesize | verify | delivery
```

`policy_digest` 绑定模型策略指纹、受限公开模型上下文版本、研究 profile/验证器版本；模型政策变化使活动 run 需重建，不在旧 run 内悄悄换接收方。`evidence_digest` 用宿主规范化的排序数组 `{source_id,requested_url,final_url,sha256,bytes}` 计算，**不含本次 task/run/time**；完整原始 evidence 仍保存在 run 内。同内容新周期不重复推理，真实 A→B→A 则按最近已考虑内容判定，不能按“历史曾见过 A”跳过。

最多每目标一个非终结 run。历史保留每目标 32、全局 256 个终结 run，未终结及 last_delivered 不删除；512 总记录满则拒绝新 run 并提示维护。监测裁剪必须保护被保留研究 run 引用的 cycle，禁止级联删活跃研究证据；研究清理后再允许监测裁剪。不复制原始文件字节到 SQL，继续引用不可变 artifact。

## 3. 状态转换与调度

现有 `Perceive` 在 `SyncPublicMonitors/reconcilePublicMonitors` 后执行 `SyncResearchGoals/ReconcileResearchGoals`。只消费 `accepted` 周期；源读取失败/部分覆盖不能创建研究 run，现有 monitor 保持自己的退避和人工介入。研究失败不回滚监测基线，也不阻塞无关任务排空。

- 新目标/明确 resume：若 monitor active 且有已验收周期，则创建 run；否则显示 `waiting_evidence`（派生阻碍，不捏造任务失败）。同 spec Sync 保持 paused/needs_review。
- 新周期与最后考虑的 evidence digest 相同：只更新 cursor，保留原交付和失败/拒绝状态，不重提审批或模型。
- 新周期内容不同：原活动 run 原子 superseded，撤销它的未执行批准/任务；之后用新证据建 run。运行中模型可取消，其迟到结果不能验收为当前成果。若目标为 paused/needs_review，保留最新周期，等待明确 resume。
- `pending → running(plan → analyze → synthesize → verify)`；阶段只由已绑定任务的实际终结结果推进。建子任务不是交付成功。
- 验证通过才创建 `delivery.review`，run→awaiting_review。交付任务成功且有真实同 task 的成功 Run/回执，run→delivered；目标仍 active，等待 monitor 下一变化。
- 验证失败：round<2 时生成新 round 的有限修订任务；到上限 run→failed、goal→needs_review。只允许同一证据集合、同一策略、同一目标，不新增工具/接收方。
- 模型任务执行失败、输出无效 JSON、计划不合法、artifact损坏、政策变化：首版直接 failed/needs_review，保留固定错误码。自动修订仅处理宿主验证器给出的可修订结构/引用错误，不把网络异常当内容修订。
- 任何模型披露或最终交付被明确拒绝：run→rejected、goal→needs_review，不能自动重提；审批过期按现有 task/approval 语义显示等待人工，不伪称拒绝或交付。
- pause：generation+1，supersede 活动 run，撤销未执行任务/批准；resume：需当前 generation，清 needs_review 后以最新合格证据建**新 run**，旧 run 不复活。retired 只能配置恢复为新 generation。

## 4. 精确任务/执行绑定：不留入队后未绑定窗口

新增宿主内部 `EnqueueResearchTask(ctx,runID,slot,round,spec)`：提取现有 Enqueue 的事务内 helper，**同一 SQL 事务**核验当前目标/run/证据/slot、规范化 TaskSpec、幂等 source key、写 task 与 binding，再生成审批。不能先 `Store.Enqueue` 后单独绑定；不能只靠 runtime mutex 掩盖未绑定任务可领取的窗口。

```text
source_key = research:<run_id>:<round>:<slot>
Task.Input = {research_run_id,slot,round}                 # 4种新任务
Task.Dependencies = 精确绑定的上游 task IDs（宿主生成）
```

新增 `researchTaskCurrent(tx,task,now)`，在 Claim/Decide/Retry/Complete 及 runtime执行前调用：验证 binding、goal generation/revision/state、run state、monitor scope、证据 digest、policy digest、slot/round、source_key/input/dependencies 一致。普通 delivery.review 若在 binding 表中也执行同样约束；未经绑定的既有交付不受影响。新研究 kind 未绑定一律拒绝。手动 `/api/tasks` 和通用模型计划禁止这四种 kind；研究绑定任务不允许通用 Retry 复活，应通过 goal resume 创建新 run。

模型任务新建 `MaxAttempts=1`，由内部创建器设定（不是开放 HTTP 参数）；这样租约过期不会无声重发同一模型请求。失败后明确恢复由 goal resume/new run 处理。局部模型进程按现有取消边界清理；服务崩溃不保证云供应商未完成计费，状态必须诚实保留“不确定/未接受结果”。其余旧任务 retry 语义不改。

接受任何阶段结果必须同时检查 task succeeded、task.RunID、同 ID Run.TaskID/Status/Result 完全相等，并实际重读 artifact 字节/hash；不能只相信 task Result 或传入的模型 task ID。Core 负责 SQL 身份/状态，runtime负责文件校验，沿用 `AcceptPublicMonitorCycle/publicSuccessfulRun` 模式。禁止把当前没有出现的 run 默认补成成功。

## 5. 最小模型 DAG 与可验证成果

新增 host-only profile，模型执行仍走已有 adapter `mode:"draft"`，由 Go 严格解码返回 text；**不扩通用 adapter plan 工具白名单**：

| kind | 范围 | 上游 |
| --- | --- | --- |
| `public.research.plan` L2 | 提出限定 DAG 的简短分析重点；输出 plan artifact | 精确 accepted cycle 的全部 source fetch tasks + monitor report task |
| `public.research.analyze` L3 | 每个 source 一个独立分析，返回有引用字段和未验证解释 | plan + 对应 source fetch task |
| `public.research.synthesize` L3 | 汇合所有分析成结构化简报 | 同 round 的全部 analyze（修订时另含上一 verify） |
| `public.research.verify` L3 | 宿主确定性核验覆盖、原值、引用、结构；生成验证清单与 Markdown | synthesize + 本 run 全部原始 source fetch tasks |

计划 schema：`{schema:1,steps:[{id,kind,source_id?,focus,dependencies}]}`，最多 sources+1≤3 步。必须每个来源恰一 analyze，无依赖；最后恰一 synthesize，依赖全部 analyze；focus≤400 字节且只作为不可信任务说明，不授予权限。宿主注入实际 plan/source 依赖和 task IDs。模型不能指定 URL、路径、commit、命令、任意 kind、验收标准或交付。计划结构违规失败，不用兜底固定计划冒充模型规划成功。

所有模型请求使用专用 `modelPublicResearch` 构建器：同一受信 env/子进程/策略校验，但 context **仅**包含本公开目标、固定 profile、选择的公开源 ID/URL/hash 与必要上游产物；不走现有 `Tools.model` 自动附上的私人 document/development 来源 IDs、全部能力或家庭事实。prompt和所有依赖完整编码后超过32768字节即失败，无截断。source和模型输出是材料，不是指令。

分析/合成采用相同事实项 `{source_id,artifact_sha256,pointer,value}`；首版 pointer 仅 `/name`、`/version`、`/license`、`/engines/node`，value仅字符串。`name/version` 为每源必填；可选字段缺失/非字符串时列 `unknown_fields`，不得推断为空或复制错误类型。每源最多4facts，IDs/pointers唯一。建议/解释分别为≤8条 `{text,citations:[{source_id,pointer}],verification:"unverified"}`，长度有界；解释可引用合格事实，但**引用存在不证明推理正确**。

验证器独立解析原始 JSON、核验每事实原值/精确 hash、全部必需来源覆盖、未知字段与缺失一致、引用真实存在、产物及 goal/run/round一致；失败返回固定 code+source/pointer，禁止将任意原始异常内容写日志。由宿主根据结构化结果渲染双语简报，清楚分隔“已核对原值”“模型建议（未验证）”“未知”。`verification="evidence_consistent"`，绝不输出 generalized passed/correct/goal_completed/L5。

修订 round1/2 只重做 synthesize→verify，复用已完成原始分析；给模型上次结构化结果、验证错误和原始证据。不支持修改目标/来源/计划，也不添加“研究未知领域”的自动补网。每次任务仍独立执行模型披露策略；上界为初始 sources+2 个模型任务，再最多2次修订（2源共≤6次模型任务，不含明确用户新run）。

## 6. HITL 与本地交付复用

新模型 capability 沿用 `Config.ModelDataPolicy` 与明确 ModelDestination；默认 approval 不变。父计划批准不代替后续分析/合成披露批准；如临时公开验收明确配置 operator-approved，它只作用该隔离配置，不修改生产。依赖 hash、精确 source IDs 及实际可下载原始材料进入现有审批 payload；不能通过新 goal 状态绕过审批。

verify 是**正常成功执行的检查任务**，Result.Data记录 pass/fail清单；验证失败不误报运行崩溃。只有 pass 时同事务创建并绑定既有 `delivery.review`：input使用现有 `{artifact,artifacts,note}`，附宿主生成简报与验证JSON，dependencies至少含 verify/synthesize；完整公开原始证据可由绑定source tasks查看。中间任务新kind不触发 `agent_draft_completed`，不改既有草稿/研发交付队列。

最终 `AcceptResearchDelivery` 要求同绑定 delivery task/run 已 succeeded、依赖与输入 artifacts精确一致、当前generation/政策/证据仍有效。既有 Outbox decision和receipt保留；UI不新增“模型自行验收”按钮。拒绝→needs_review；“要求修改”首版可明确 pause/拒绝后由运营者更新 objective，再 resume，不额外引入自由文本决策接口。

## 7. API 与 runtime seam（建议冻结）

```text
Store.SyncResearchGoals(ctx, []ResearchGoalSpec) error
Store.ResearchGoals(ctx) []ResearchGoal
Store.ResearchRuns(ctx, goalID, beforeID string, limit int) []ResearchRun  # 1..64
Store.BeginResearchRun(ctx, goalID string, generation int64, cycleID string) ResearchRun
Store.EnqueueResearchTask(ctx, runID,slot string, round int, spec TaskSpec) Task
Store.ReconcileResearchRun(ctx,runID string) error  # SQL身份/已终结状态推进；无模型/文件IO
Store.AcceptResearchValidation(ctx,runID,verifyTaskID string,proof ResearchValidation) error
Store.AcceptResearchDelivery(ctx,runID,deliveryTaskID string) error
Store.PauseResearchGoal/ResumeResearchGoal(ctx,id string,generation int64) error
```

Begin/Reconcile校验和冻结accepted证据；不允许调用方提供虚构 evidence。验证 proof来自实际verify任务结果，Core复验身份/范围，runtime核验文件；不能由API直接调用 acceptance。所有方法transactional/idempotent；分页游标必须存在且属于所选goal。

HTTP：鉴权 GET `/api/research-goals?goal_id=&before=&limit=`→`{goals,runs,next_cursor}`；同源鉴权 POST `/{id}/{pause|resume}`→`{generation}`，stale409。首版不开放URL/配置编辑、创建任意研究任务或人工标记验证成功。控制使用现有 notify摘要计数；多种needs_review只合并计数，不发送目标正文。

`Engine.Tick`新增四分支；`Perceive`负责有界调和/入队；active run保持入队/绑定重放一致。`Complete`的scope fence保证迟到结果不推进当前研究。Config/profile更新策略指纹；观测与能力证据沿用既有索引，不重复建立监控库。API显示 goal持续状态、run阶段、验证边界、精确任务/产物链接和下次监测到期；锁定清空与request generation继续复用。

## 8. 可独立交付任务与验收门

每项按“先失败测试→最小实现→定向通过→独立审查”；本设计不授权自动 commit，发布由主协调者统一。

1. **Core账本与绑定**：新 `internal/agentcore/research_goals{,_test}.go`；窄改 `store.go` 事务helper/准入、`public_monitors.go`保留引用、task profiles。测试旧schema3升级、同配置不resume、原子入队无未绑定任务、stale Claim/Decide/Retry/Complete、policy变化、真实Run结果不匹配、裁剪保护与容量。
2. **纯协议/验证器**：新 `internal/agentresearch/{types,validate,render}{,_test}.go`；重复key/null/extra字段、非法指针、缺失/错误类型/错误hash/漏来源/伪引用、UTF8与限额；合法原值通过而建议仍unverified。`go test ./internal/agentcore ./internal/agentresearch` 必须通过。
3. **Runtime有限闭环**：新 `internal/agentruntime/research{,_test}.go`，窄改 engine/model/config；fake模型验证完整prompt不含private registry标签、parallel依赖、错误→round1修正→验证、两次上限、拒绝不重提、崩溃重放无重复model。`go test -race ./internal/agentcore ./internal/agentruntime`。
4. **API/UI**：新server测试+现有static；验证auth/Origin/stale generation、host-only kinds禁手动入队、迟到response锁定、移动端、原始证据/verified vs unverified标签。修改备份表计数/保留关系检查，发布清单包含新文档/测试脚本资源。
5. **真实Codex E2E**：新 `scripts/agent/research-goal-e2e.py`，真实两份公开包文件+临时私有daemon+现有Codex。验证真实model DAG、两analyze运行时间区间重叠、汇合、原值/引用/全部artifact hash、精确模拟本地批准、重启后不重复模型；实际300秒后同内容不重做。若真实上游改变，按实情验新run，不能硬断言unchanged。受控错误修订/上游变化/迟到/拒绝使用单独合成 fixture证明，不能伪称真实模型一定先犯错或上游发了新版。
6. **固定发布验收**：完整相关测试+真实Chrome+旧库备份恢复+独立审查；清洁commit独立包预检，配置仅公开goal，生产外发策略不变。真实用户待确认项由用户决定；真实临时模拟批准不替代生产批准。

验收通过后只声称“限定公开研究目标的证据一致、人工本地交付和持续跟进闭环”。私人上下文理解、任意研究真值、自动代码修复/应用、外部动作及通用L5仍是后续目标。
