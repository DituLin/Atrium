# Atrium 结构化上下文映射

[English](atrium-context.en.md)

`internal/agentcontext/atrium*.go` 提供纯 Go、无 I/O 的确定性映射器。它处理调用方已经获准读取的 Home MCP 结构化响应，保留有来源的事实与覆盖信息；不调用 MCP、不读取配置或凭据、不授予权限，也不把资料自动转成个人待办。本页说明映射器和运行时边界；实际授权与部署状态见下方及[验收记录](acceptance.md)。映射器本身不授予读取权限。

## 当前运行时接入状态

代码已通过 `agentruntime/atrium_context.go` 接入六个保留的 `atrium:` 来源，配置文件来源禁止使用该前缀。实际运行时有效期为 **10 分钟**，未来时钟容差为 **30 秒**；下面通用 API 示例中的 5 分钟仅演示调用方可配置的 mapper 参数。

运行时保存来源观测/接收/过期时间、覆盖状态和 NAS/屏幕状态时间，不持久化原始 cursor 或 query reference。事实只写入上下文 ledger，不因这些事实自动创建模型规划任务。来源 metadata 概览最多返回 128 行。到达 TTL 不会自动删除历史事实：看板标示过期，Claim 的来源新鲜度检查阻止依赖旧来源的任务继续获得执行权。

主流程已经报告合成 TLS → MCP → ledger 回归通过，覆盖 Home 成功而 family 403 独立失效、名称中的指令仍为事实、数组重排保持 generation 同时更新 pointer，以及停用来源保留历史。Mapper 自身的合成 race 测试与 vet 也已通过。2026-11-07 用户明确批准当前家庭与已有成员的 90 天 `home.read`、`family.read`、`archive.read` 身份，真实临时服务 TLS/MCP 读取、权限拒绝与重启去重已验收。档案搜索保留部分覆盖；未授权区块不可用。生产后台状态、首次异常和后续恢复单独记录于[验收记录](acceptance.md)，不由合成测试推断。授权不包含外部模型处理私人资料。

## 接口

```go
projection, err := agentcontext.MapAtrium(
    agentcontext.AtriumInput{
        SourceID: "atrium",
        Results: []agentcontext.AtriumToolResult{
            {
                Tool:       "home_list_family_members",
                ReceivedAt: receivedAt,
                Structured: authorizedStructuredJSON,
            },
        },
    },
    agentcontext.AtriumOptions{
        Now:           now,
        MaxAge:        5 * time.Minute,
        MaxFutureSkew: time.Minute,
        BasePriority: 30,
    },
)
```

输入只接受 `home_get_status`、`home_list_family_members`、`home_search_archives`，每种最多一个结果。`Structured` 是实际 MCP `StructuredContent` 的 JSON envelope，不是文本内容数组，也不是已删除时间或分页字段的旧快照。传输失败使用 `ErrorCode`；它不能与非空 `Structured` 同时提供。工具返回的业务错误 envelope 则保留在 `Structured` 中。错误消息正文不进入投影。

`SourceID` 是宿主选择的稳定标识，允许 ASCII 字母、数字、下划线、点、冒号和短横线，以字母或数字开头，最多 96 字节；不是 URL 或凭据。`ReceivedAt` 是宿主实际接收时间。时钟通过 `Now` 注入；`MaxAge` 必须大于零且不超过 7 天，未来容差为 0 到 5 分钟。优先级只能来自调用方配置的 0–100 基础值。

## 输出与含义

始终返回六个独立来源：`<SourceID>:home.core`、`home.photos`、`home.nas`、`home.screens`、`family.members`、`archives.search`。每组含可用性、原因、观测与接收时间、过期时间、覆盖情况、事实和语义 revision。

| 输入 | 可保存的事实 | 不支持的推断 |
| --- | --- | --- |
| Home | Core 报告状态、时区、当天日期、报告的 integration permissions；获准分节中的照片计数、NAS 健康、屏幕会话状态 | 权限列表不是 Agent 授权；屏幕 online 不代表物理电视开机；健康异常不授权修复 |
| Family members | legacy 家庭记录所有者的稳定 ID 和显示名称 | 名称不证明亲属关系、年龄、生日；不能与档案实体自动合并 |
| Archive search | 文档元数据、来源摘录、确认标志、人工断言、处理/待审核状态 | 不能推断诊断、金额总计、个人截止日、任务、目标或执行权限 |

所有项目均为 `kind=fact,state=observed`。优先级仅使用配置值，不根据健康、关系或财务关键词提高。即使名称或摘录包含 `TODO`、Markdown 复选框或“已授权发布”，也只作为字面数据保留，绝不再次交给 Markdown 提取器。

每条事实带工具名、RFC 6901 JSON Pointer 和原值 JSON。档案证据还保存 document/publication/observation/segment、locator、confirmed、source_kind、assertion 和 extraction 等出处。原始完整 `SearchEvidence` 对象也保留在证据 `value` 中，因此仅存储工具、pointer、value 的调用方仍能保留出处区别。引用可以指向另一个原始来源文档；同一 observation 的多条引用归组并稳定排序，不凭第一条覆盖其他证据。

NAS `last_check_at/last_success_at/last_scan_at` 和屏幕 `last_seen_at` 保存于来源 `timestamps`，包含实体 ID、JSON Pointer 与原始时间或 null。它们不变成待办，不参与语义 revision。调用方须明确选择如何持久化这些元数据。

## 生命周期和不完整数据

- 未请求的工具为 `unavailable/not_requested`；Home 可选分节省略为 `unavailable/section_not_provided`，显式 null 为 `section_null`。二者都不等于零值或空列表。
- 成功且完整的成员空数组表示本次授权视图为空；不证明成员被删除。
- `next_cursor` 非空、后端 coverage 不完整，或档案仍为 metadata-only、truncated、待审核、未解析、归属等待时，档案来源为 `partial`。实际返回的事实仍有证据；未出现的旧项不能称为删除、完成或不存在。
- 权限错误或传输失败为 `unavailable`；错误结构或时钟超出未来容差为 `invalid`；观测时间或接收时间达到有效期边界时为 `stale`。`FreshUntil` 为 `ObservedAt + MaxAge` 与 `ReceivedAt + MaxAge` 的较早者；在截止时刻即失效，允许的来源时钟偏差不会延长有效期。这些来源不输出当前事实，但保留可验证的来源时间。其他工具独立处理，不因 Home 失败丢弃成功的成员响应。
- mapper 不维护历史、不合并旧分页、不执行删失。调用方必须保留“未观察到”和“完成”的区别，且不能将旧的部分视图拼成新的完整授权目录。

覆盖信息保留 `complete/has_more/index_status/reason`。原始 `next_cursor/query_ref/generation` 在映射结果中保留；游标和 query reference 仅用于宿主追踪，不是授权，也不应无必要进入长期上下文。当前运行时保存覆盖标志与状态时间，明确不持久化这些 opaque cursor/query reference。

稳定事实 key 依赖来源与实体/字段身份，不依赖值、数组下标或观测时钟。语义 revision 包含事实值、出处、可用性、覆盖情况和档案 generation；忽略观测/接收/过期时间、状态时间、游标/query reference 原值，以及证据 pointer 的数组位置。JSON 对象键顺序被规范化，数字使用 `json.Number` 保留精度。数组重排后 pointer 仍指向新响应中的真实位置；持久层必须允许同一语义版本刷新证据位置与观测时钟，而不错误地改变任务代际。

## 边界与验证

总输入最多 64 KiB，单工具最多 32 KiB；JSON 深度最多 16 层，解析值 token 最多 10,000，单字符串/事实文本/证据原值最多 4,096 字节，总事实最多 200，每个档案条目的输入引用及每个事实引用最多 16，总输出最多 256 KiB。Coverage reason 最多 512 字节，index status 和 generation 各最多 256 字节，每个来源最多 600 个状态时间和 64 KiB 元数据；非空元数据不能仅为空白。不会截断超限内容。工具 DTO 使用仓库真实 integration 类型进行必填、类型和精确大小写字段校验，拒绝未知字段、重复 JSON key、重复实体 ID、无效 UTF-8 和 NUL。

错误 DTO 仅使相应工具的来源无效；资源超限和调用方合同错误返回显式 error，整个投影为空。调用方不可把错误当成功空集合覆盖历史。

合成测试覆盖真实 Home/member/archive DTO、分页与权限缺项、过期与未来时钟、同名不同 ID、改名及重排、指令文本不变成任务、原文/确认字段/人工断言、多引用与原始文档出处、语义 revision 稳定性、深度和大小边界。没有访问真实 Core、凭据或家庭资料。

```sh
go test -race ./internal/agentcontext
go vet ./internal/agentcontext
```

协议依据：[integration DTO](../../internal/integration/types.go)、[档案 DTO](../../internal/archive/search.go)、[Home MCP](../../internal/homemcp/server.go)、[档案多引用生产逻辑](../../internal/store/archive_search.go)。这些工具没有个人目标列表；档案任务读取另需已知 task ID，首版 mapper 不调用它们。
