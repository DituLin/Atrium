# Atrium 项目级后台只读访问实施计划

> **For agentic workers:** 使用 `superpowers:executing-plans` 按下列验收门逐项实施；若主协调者明确分配独立任务，可使用 `superpowers:subagent-driven-development`。原始记录属于设计阶段；后续明确授权的实现和冻结契约见末尾追加记录，不从此文自动获得生产权限。

**Goal:** 用户只选择一个项目目录后，让后台服务通过有界原生 companion 获取该项目的明确只读证据，不要求全磁盘访问、不改 TCC 数据库、不把读取许可变成源码外发许可。

**Architecture:** 独立小型 macOS app 自己展示目录选择器、持有 app-scoped bookmark、恢复访问并执行固定读取。现有 Go daemon 保留任务、租约、审批及产物职责；它接收经过校验的结果，不接收或消费 companion 的 bookmark。首版保持同一 app 身份承担首次选择和后续读取，避免假定两个不同可执行程序能共享显式书签。

**Tech Stack（当前实现）:** Objective-C / AppKit / Foundation / App Sandbox；ServiceManagement 登录集成尚未实现；现有 Go agentcore、agentruntime、agentserver；仅使用系统 API，首版无新的第三方库。

**状态（2026-11-07，更新）：** 已实现 Objective-C 原生导出器、客户端、持久项目 grant、任务/租约围栏与独立固定证书 TLS 通道，合成原型和自动测试已有局部证据。生产仍为 `c15ff64`，18 个任务契约；当前源码加入 `project.snapshot` 后为 19 个，尚未部署。完整 TLS 原生交互闭环以主协调者后续验收为准；未注册登录项，也未完成真实项目与稳定跨发布签名验收。已有用户项目只读授权不等于操作系统已经授权。

---

## 已知事实与尚不能下的结论

- 两次临时后台探针分别针对原始项目与 worktree，`git status` 在 15 秒内未完成，任务进入重试等待；没有模型调用。探针已经停止，生产 `workspace` 仍为空。这是失败观察，不是权限成功，也不足以独立证明 TCC 是唯一原因。
- 当前 worktree 的 `.git` 指向原项目下的 `.git/worktrees/...`，Git common directory 仍位于 Documents 内。只移动 working tree 没有消除共享 Git 数据目录的权限依赖。公开说明只用占位路径，不复制真实用户路径。
- System Settings 没显示 `atrium-agent` 的 Files & Folders 项，并不证明它已获准、必然会弹窗或不能采用用户选择的目录访问。
- 需要在下一轮只读诊断中区分实际阻塞点、底层 `errno`、调用进程的 GUI session 与代码归属。权限模型还包含 BSD/ACL、App Sandbox、MAC 和 Endpoint Security；不要通过超时自动归因或扩大权限。[Apple 文件权限说明](https://developer.apple.com/forums/thread/678819)

## 后续受控诊断：已复现的边界

使用同一已发布 Agent 二进制、相同 LaunchAgent 环境、固定 `repo.inspect` 参数和 30 秒超时，仅改变 workspace：独立合成仓库约 0.9 秒成功；Documents 内原项目约 31 秒进入 `retry_wait / tool_timeout_or_cancelled`，只有一次 attempt，没有模型调用。实际执行的是系统 Git shim 解析后的 Command Line Tools Git，不是交互终端优先找到的 Homebrew Git。

原项目 Git 的采样稳定停在 `strbuf_getcwd → __private_getcwd → __getcwd → __open_nocancel`。独立原生探针没有调用 Git，也没有读取文件正文：合成目录 `open/chdir/getcwd` 均成功；原项目 `chdir` 成功，但 `getcwd`、目录 `open` 和 Git HEAD 的只读 `open` 均停在内核 open，观察窗口内没有返回 errno。该对照排除了 Git 状态解析本身是唯一原因，尚不能识别内核等待的全部原因。

相关系统日志确认 sandboxd 为该实际 Git 进程执行了 TCC `SystemPolicyAllFiles` preflight，检查在毫秒级返回否定；随后另有授权 IPC，没有足够证据说明剩余等待发生在哪一端。不能把快速 preflight 当作 30 秒阻塞根因，更不能据此认定必须授予 Full Disk Access。日志中的原 Agent 归属为通用 `a.out`；签名检查为 linker/ad-hoc、没有 Team identifier。这支持先验证清晰原生身份和显式目录选择，但不是修复已经有效的证据。

两个对照的 launchd PATH 相同；runtime 为 Git 显式提供的环境没有 HOME，父 PATH 与交互终端不同。相同受控环境的合成仓库成功，且无 Git 的 open 也能复现，故当前证据不支持仅修改 HOME/PATH 作为修复。检查的项目祖先没有 symlink 或 dataless 标记；此事实不代表已排除全部文件系统/授权问题。

所有精确临时 LaunchAgent 均已卸载并确认不存在，生产配置未改。原始 sample、日志、私有任务及路径仅留在私有临时诊断目录；此文只保存脱敏结论。后续合成 scoped-app 原型应以“原生读取在正式后台身份下成功”为门，继续禁止 TCC 数据库变更和全盘权限扩张。

## 范围及授权边界

首版只支持一个显式项目 ID 和一个用户选中的根目录。目录选择器只允许选择目录，显示“读取项目资料；不修改项目、不运行项目代码、不发送到外部模型”。目录本身可能含敏感文件：目录授权只是上界，实际读取仍限 host 配置的相对文件名单。

- 允许：固定文件的名称、大小、SHA-256、有限 UTF-8 文本；记录观察时间、项目授权 generation、读取覆盖范围。只有明确登记为可导出的文件才返回内容。
- 禁止：任意绝对路径、调用方增加文件名单、递归整盘扫描、执行源码/安装依赖、读取环境或钥匙串作为项目内容、网络 fetch、提交/修改仓库、外部模型调用。
- 原项目是独立 `.git` 目录时，一次选中项目根目录可覆盖它。若后续需要 worktree，而其 common directory 位于另一个根目录，必须额外明确授权；不得自动跟随 `.git` 指针扩大范围。首版普通 Git 仓库限制优于偷偷拓展权限。
- 书签、令牌、真实路径、源码和未脱敏错误不进入仓库、公开日志或通知。公开测试使用合成项目。
- 目录选择、后台注册、本地读取、模型披露是四个不同事件。后续模型任务仍须绑定实际依赖产物与目标接收方的 Outbox 授权，不从“用户选过项目”推导许可。

## 原生身份、书签与生命周期

建议固定 bundle ID（实施前确定，不随 release hash 变化），固定 app 容器及持久状态格式。应用主可执行文件必须是原生 Mach-O；不采用 shell/Python 作为 bundle 的主入口。

最小 entitlements：

```xml
<key>com.apple.security.app-sandbox</key><true/>
<key>com.apple.security.files.user-selected.read-only</key><true/>
<key>com.apple.security.files.bookmarks.app-scope</key><true/>
```

若采用下述 loopback client 通道，另外需要 `com.apple.security.network.client`。该 entitlement 在 OS 层不是“只允许 loopback”；必须由实现固定目的地与禁重定向，测试证明实际无外联。没有网络 server、项目写入、临时路径例外或 Documents 全目录 entitlement。

选择后创建 `.withSecurityScope` 与 `.securityScopeAllowOnlyReadAccess` 的 bookmark；恢复时使用 `.withSecurityScope`，检查 stale 状态，成功进入 scope 后在所有成功、失败、取消路径平衡 `stopAccessingSecurityScopedResource()`。stale bookmark 仅在仍持有合法 scope 且身份核验通过时更新；解析失败、项目替换或 scope 失败回到 `needs_selection`，不能退回裸路径读取。[Apple bookmark API](https://developer.apple.com/documentation/Foundation/NSURL/bookmarkData(options:includingResourceValuesForKeys:relativeTo:))、[只读 scope 选项](https://developer.apple.com/documentation/Foundation/NSURL/BookmarkCreationOptions/securityScopeAllowOnlyReadAccess)、[启用持久 bookmark](https://developer.apple.com/documentation/professional-video-applications/enabling-security-scoped-bookmark-and-url-access)

显式 app-scoped bookmark 受创建 app 的代码签名身份约束；不能把 blob 放入 daemon 配置并假定 Go 服务可以恢复权限。跨进程临时文件描述符传递是 Apple 支持的另一种模式，但本方案由拥有书签的 app 完成读取，不需要把文件能力传给 daemon。隐式 bookmark 的临时作用域也不替代重启后的持久授权。[Apple 跨进程说明](https://developer.apple.com/forums/thread/785735)、[隐式 scope 生命周期](https://developer.apple.com/documentation/foundation/nsurl/bookmarkcreationoptions/withoutimplicitsecurityscope)

发布身份方案：

1. 只读核对可用签名方式、designated requirement、bundle ID 与 entitlements；不导出或创建签名私钥，不把证书存在视为已获签名操作许可。
2. 合成原型可使用明确标注的本机测试签名。ad-hoc 重建不提供稳定升级身份保证，不能宣称用户只需授权一次。
3. 正式跨版本发布应保持受信签名身份与 bundle ID，并保留 app 容器。是否已有可用 Developer ID/开发签名、其更新和分发条件，当前未验证。没有稳定身份时，只交付技术原型和明确的重新选择限制，不偷偷创建自签名信任根。
4. 同签名身份 A→B 升级、B→A 回滚、签名身份改变、bundle ID 改变分别实测。Apple 文档规定身份约束，但不能用这句话替代本机升级测试。[Apple bookmark API](https://developer.apple.com/documentation/Foundation/NSURL/bookmarkData(options:includingResourceValuesForKeys:relativeTo:))

后续计划用 `SMAppService.mainApp` 注册同一 app 为登录项（当前实现尚不注册登录项），由 app 自身提供选择目录、暂停、撤销、退出入口。隐藏窗口不等于退出进程；用户退出后能力明确 unavailable。不要声称 mainApp 注册具有已验证的崩溃自动拉起语义；若需要自动重启，单独验证并选定 Apple 支持的生命周期方案。退出登录后停止访问，后续登录再恢复；不提供登录前的系统 daemon 读取。[Apple SMAppService](https://developer.apple.com/documentation/servicemanagement/smappservice)、[注册行为](https://developer.apple.com/documentation/servicemanagement/smappservice/register())、[注销行为](https://developer.apple.com/documentation/servicemanagement/smappservice/unregister())

`AssociatedBundleIdentifiers` 只帮助负责 app 的归属，不授予目录权限；后台项目授权失败不得用 Full Disk Access、`tccutil reset` 或写入 TCC 数据库补救。[Apple 文件权限说明](https://developer.apple.com/forums/thread/678819)

## 固定导出器与沙箱 Git 的选择

首个可验收切片是**原生只读导出器**，不是新的 Git 客户端。它不启动任何项目子进程：按登记相对路径逐级打开，只接受普通文件，拒绝软链接、绝对路径、`..`、设备/FIFO/socket 与大小写/前缀别名。通过 descriptor 的文件身份、实际字节数与 SHA-256 建立产物证据；读取前后文件变化则返回 `project_changed_during_read`，不声称得到一致快照。即使所有文件逐个稳定，也只称“有时间范围的工作树观察”，不称 Git 固定 commit 快照。

建议首版限额：最多 8 个文件；每文件 8 KiB；总内容 32 KiB；总响应 64 KiB；单次操作 15 秒；同时只处理一个请求。全部超限均明确失败，不静默截断并标成功。名单默认空；敏感路径如 `.env`、凭据、私钥、`.git/config` 不进入内容名单。拒绝范围以代码和测试定义，不依赖模型判断。

Git 状态是后续独立验收门，不能把普通导出成功标为 `repo.inspect` 成功。若确实需要 Git：固定受信 Git 可执行文件和参数、清空继承环境，禁用 hooks/fsmonitor/untracked cache/可选锁、pager、replace refs、外部 diff、lazy fetch 与交互；拒绝 submodule、外部 gitdir/common-dir/alternates 未授权边界。sandbox 子进程继承父 sandbox，但原项目仍可能借 Git 配置影响命令行为；保留独立进程组、输出上限和超时终止。只运行系统受信程序，不运行选中目录内可执行文件。[Apple sandbox 继承说明](https://developer.apple.com/forums/thread/678819)

现有 `internal/agentruntime/tools.go` 的 `repo.inspect` 不能仅换成 companion 路径就宣称这些限制已经完成。首版新增独立 `project.snapshot` L1 profile，并在 UI 明确它是已选文件观察；后续 Git 验证成功再决定替换或扩展旧工具。

## 原始 daemon 通道提案（已被文末 TLS 冻结契约取代）

最初提案采用现有 loopback HTTP 服务的专用 companion client 通道；安全审查确认 bearer 不能认证服务端，已改为独立 pinned TLS，以下保留设计沿革。原提案希望避免直接读取另一个 app 的受保护容器。companion 只连接安装时绑定的 `127.0.0.1:<port>`，禁 DNS、代理、跳转及外部 URL；不持有 dashboard 全权限 bearer token。

可信本地安装过程自动建立一次性配对，再签发随机 256-bit 专用 token，只准读取本 companion 请求和提交对应响应；通过受控 stdin/FD 交付 bootstrap secret，不使用命令行、继承环境、URL query 或公开日志。此配对过程的 app 启动身份、容器写入与 FD 传递必须先在合成原型实测；若不能可靠自动配对，采用短时一次性本地配对 UI，而不是扩大 token 权限或默认放行同 UID 客户端。token 是本机协议能力，不是模型工具可读信息。

建议协议字段：

```text
Request {
  schema: 1, request_id, task_id, run_id,
  project_id, grant_generation, operation: "snapshot",
  selection_digest, deadline_at
}
Response {
  schema: 1, request_id, project_id, grant_generation,
  selection_digest, observed_at, completed_at,
  outcome: "succeeded" | "failed", error_code?,
  files: [{path, bytes, sha256, text}], coverage_complete
}
```

请求不含任意路径/命令；`selection_digest` 对应双方预登记的文件名单、限额与操作版本。companion 维护自己同意的项目 ID、根目录授权、名单和 generation；daemon 的请求不能单方面增加文件。该名单配置是本地 operator 操作，不接受模型输入。响应重复 key/null/未知字段、超限、额外文件、hash 不符、generation 不符均拒绝。

Go Engine 使用既有 Claim/Heartbeat/Complete：在 worker 获得 task lease 后创建一个有界 request slot；每项目至多一个在途请求，重试使用新的 run ID/request ID。提交时再次核对 task/run/有效 lease/请求 nonce/期限/grant generation；晚到、重复或撤销后的响应不得完成任务。companion 不接触 Core lease token。取消立即使 request slot 失效；app 检查 deadline 并停止读取；即使 app 未及时看到取消，daemon 仍拒绝迟到结果。只读任务允许既有有界新尝试，不复用旧响应。

daemon 重启后遗失的短时 request slot 不恢复为成功；旧任务按既有 lease 规则恢复，下一 attempt 生成新请求。无需为纯只读请求引入 runner 那样的外部副作用 ledger。租约的运行/失败/完成事件与产物 hash 使用现有持久审计；新增请求事件只存 ID、generation、digest、固定错误码与耗时，不存目录或源码。最终 artifact 仍按现有私有权限和 hash 校验写入。

授权撤销时：companion 立即停止本地读取、单调增加 generation 并移除 bookmark；通过专用控制消息要求 daemon 原子更新 grant generation、使所有旧 request slot 失效，收到确认后才显示“daemon 撤销已确认”。若 daemon 不可达，显示“本地已停止，服务确认待完成”，重连先同步撤销再获取任务；不能声称分布式撤销瞬间生效。daemon 已确认撤销后，旧 generation 响应不得被接受。已保存的历史产物不会因撤销自动变成“从未读取”；需要单独的显式保留/删除策略。`project.snapshot` capability 的 PolicyRef 绑定 companion 协议/签名验证结果/文件名单；历史成功证据不能冒充当前目录权限有效。

## 实施任务与验收门

建议文件范围（均为拟新增，尚未创建）：

| 文件 | 职责 |
| --- | --- |
| `adapters/project-companion/Package.swift`、`Sources/ProjectCompanion/` | 原生 app 生命周期、选择器、bookmark、固定导出、协议 client；模块各自单一职责 |
| `adapters/project-companion/Info.plist`、`ProjectCompanion.entitlements` | 固定 app 身份、只读沙箱权限与用途说明 |
| `adapters/project-companion/Tests/` | 合成授权记录、路径/输出/协议的纯逻辑测试 |
| `deploy/agent/build-project-companion.sh` | 独立构建、签名配置、安装包校验；不修改 TCC |
| `internal/agentruntime/project_companion.go`、`project_companion_test.go` | 请求 slot、期限、任务租约和产物集成 |
| `internal/agentserver/project_companion.go`、`project_companion_test.go` | 专用认证路由、限额、严格解码 |
| `scripts/agent/project-access-e2e.py` | 合成项目后台/取消/重启/泄露负例证据 |
| `docs/agent/project-access.md`、`project-access.en.md` | 通过验收后提供双语安装、选择、撤销、升级说明 |

### 1. 核验环境和冻结协议

- [ ] 只读检查当前 OS、Swift 工具链、实际目标签名身份与现有 app 打包能力；记录“未知/可用/已验证”，不打印私钥、证书凭据或项目正文。
- [ ] 审核上面的协议与文件名单规则，冻结固定错误码：`project_access_unavailable`、`project_selection_stale`、`project_scope_mismatch`、`project_changed_during_read`、`project_input_invalid`、`project_output_limit`、`project_deadline_exceeded`、`project_request_stale`。
- [ ] 为跨 generation、超时及空文件名单先写失败测试；不以当前用户名/目录存在作为通过条件。

### 2. 合成原生权限原型

- [ ] 原型只展示选择器并读取人工选择的合成文件；测试读成功、写失败、相邻目录失败、symlink 越界失败。bookmark 只保存在 app 自己的私有容器。
- [ ] 结束 app，再从正式预期的后台启动路径启动；证明没有 Terminal/Codex 临时继承权限也能恢复读取。只在此成功后引入 daemon。
- [ ] 进行同签名 A→B 更新与回滚；错误签名/bundle ID 不得获得静默授权。分别记录进程重启和用户登录重启结果；未做的机器重启验收明确保留。
- [ ] 若系统读取仍超时，记录阻塞 API/固定错误码，停止；不弹出泛化 FDA 操作指引。

### 3. 有界导出器

- [ ] 先写超限、目录替换、文件读中变化、symlink、FIFO、无效 UTF-8、重复路径、大小写别名、敏感路径及空名单的失败测试。
- [ ] 完成逐文件读取与 hash；产物中显式标注 `coverage_complete` 和观察时间范围。fixture 验证不存在项目写入、项目代码执行或任意目录递归。
- [ ] Swift 测试通过后才执行真实合成目录的 OS sandbox 负例；纯单元测试不替代权限验收。

### 4. 租约与专用协议集成

- [ ] 新建专用 token 的 scope 测试：不能访问 dashboard、通用任务 API、Outbox 或其他 companion 请求；配对值过期、重放、错误目标均失败。
- [ ] 写真实 HTTP 回归：请求取消、Core lease 过期、daemon 重启、app 重启、重复响应、乱序 run、撤销 generation 后均不能旧响应完成新任务。
- [ ] 所有请求/响应及 app 缓存有界；慢客户端与超限响应可取消。只对成功完整且 hash 匹配的结果创建产物。
- [ ] 运行 `go test -race ./internal/agentcore ./internal/agentruntime ./internal/agentserver` 与对应 Objective-C 单元测试，进行一次合成真实 app→daemon→artifact 的全链路验证。

### 5. 后台和真实项目一次性授权

- [ ] 验证 `SMAppService.mainApp` 注册/取消、用户退出、禁止登录项、断开 daemon、暂停/撤销目录后 UI 状态真实；不将系统注册成功当读取成功。
- [ ] 展示已经可用且说明清晰的原生选择器，由用户选择目标项目。这是已有授权需要的系统确认，不另索取笼统工程许可。
- [ ] 首次仅读取明确登记的非敏感文件，生成本地校验产物；禁止模型调用。核对原项目内容和权限均未被修改。
- [ ] 用实际后台进程验证一次任务与重启后一次任务，保存脱敏证据；仍失败则保持能力 unavailable，不启用旧 `workspace` 假装绕过。

### 6. 可选 Git 状态与发布

- [ ] 只有需要 Git 状态时才实施固定命令子进程；先写恶意 fsmonitor/hook/submodule/alternate/gitdir、输出洪泛、超时和取消测试，再在合成仓库执行。每项都必须证明无项目代码执行、无越界访问、无写入。
- [ ] 发布包固定签名要求、权限清单和源码 hash，签名私钥留在用户授权的密钥存储。发布验收后更新中英文实际能力与限制；不是本记录要求立刻发布。
- [ ] 由主协调者独立审查并决定版本提交与部署；本设计任务不产生 commit 或部署。

## 真实未知和停止条件

- 当前是否具备可用于持续发布的稳定签名身份，尚未验证；不据此要求用户先购买开发者账号。
- 同一 app 的实际后台启动方式能否持久恢复 scope，以及本机版本的容器/登录项行为，必须原型实测。
- stdin/FD 自动配对未采用；当前使用显式导入私有配对文件，固定 TLS 叶证书与专用 token。不能回退全权限 token 或未认证 loopback。
- 首版 login-item app 的意外退出恢复保证尚未确立；UI 必须显示失联。需要自动重启时，先补真实生命周期设计和测试。
- 当前超时根因仍未确证。若不是 TCC，companion 可能不能解决；合成门失败时先诊断，不能直接要求更大权限。
- 固定工作树读取不是原子 Git 快照；不将内容观察时间或 hash 当 commit 证明。现有 development.snapshot 固定 commit 路径的安全要求独立保留。
- 本切片只实现本机项目观察，没有授权源码发送给 Pi、Codex、Superagent 或任何第三方；模型外发继续受独立 payload 绑定审批控制。


## 2026-11-07 合成 OS 原型实测（局部验收）

脱敏证据见 [project-scope-prototype-2026-11-07.json](../agent/evidence/project-scope-prototype-2026-11-07.json)。本机 macOS 15.2 / arm64、SDK 15.2 可构建并 ad-hoc 签名 AppKit 沙箱原型；未使用签名身份或私钥。当前 Swift 6.0.3 构建遇到工具链模块重复定义，合成测试使用 Objective-C AppKit/Foundation 完成，没有修改 SDK。

主协调者实际通过原生选择器选择唯一合成目录，观察到 scope 启动、固定文件 SHA 校验通过、写打开被拒绝、相邻文件读取被拒绝。退出 app 后经 LaunchServices 再次打开，新进程通过已保存的只读 app-scope bookmark 得到同样结果，随后退出。初次选择因临时目录 OS 别名两侧标准化不一致而被误拒；修正为两侧一致标准化，并追加精确 realpath 与非 symlink 目录检查。独立 Foundation 测试覆盖两种 OS 别名和其他目录拒绝；这不是完整恶意 symlink 套件验收。

以上只证明当前同一 ad-hoc app 在**合成目录、交互选择及退出重开**下的 OS 权限边界。尚未验证真实项目、production daemon、后台 daemon 启动、登录/机器重启、崩溃恢复、更新回滚、长期签名身份或撤销协议，因此不勾选整组后台集成验收，也没有向 production 增加权限或启用能力。

## 2026-11-07 第二切片冻结协议与实现分工

状态更新：已经验证的仍是文末所述同一 ad-hoc 原生 app 的合成目录选择、只读访问和退出重开。正式原生实现使用 Objective-C / AppKit / Foundation，以避开本机 Swift 模块构建问题；不宣称已有稳定跨发布签名，也不把合成重开当作真实项目后台、登录或系统重启验收。无稳定签名不阻止源码及合成集成，但跨版本授权持久性继续列为未知。

首版仅支持一个当前配置的项目、操作员明确请求的 `project.snapshot` L1；不加入通用模型 planner，不自动发模型任务，不运行 Git、项目代码或 shell。用户选择真实项目必须等完整 app 和合成通道验收完成后，再进行一次真实系统选择。

### 纯导出协议与摘要

原生纯导出器接口冻结为 `APCreateSelection(paths,error)` 与 `APExportDirectory(root,selection,timeout,cancelled,error)`；只输出 schema 1、profile `selected-text-v1`、selection_digest、observed_at、completed_at、files、coverage_complete。每个 file 为 path/bytes/sha256/text。成功必须全覆盖，失败整批返回固定错误码；不返回原始目录、bookmark、凭据或原始系统错误。15 秒是协作期限，不能保证中断阻塞中的内核调用；daemon 的绝对截止时刻是最终接收边界。

selection_digest 是以下对象的 SHA-256：所有键按 ASCII 字典序、紧凑 UTF-8 JSON、无 slash escaping。路径排序后加入，组件仅允许 `[A-Za-z0-9][A-Za-z0-9._-]*`，最多 8 层、每路径 256 字节；敏感组件和后缀由纯验证器明确定义。两语言必须共享 canonical 原始字节与摘要 golden fixture，不能仅假定各自 JSON encoder 默认相同。

```json
{"limits":{"max_file_bytes":8192,"max_files":8,"max_response_bytes":65536,"max_total_bytes":32768},"paths":["README.md","src/main.go"],"profile":"selected-text-v1","schema":1}
```

通道请求固定 schema、instance_id、request_id、task_id、run_id、project_id、grant_generation、selection_digest、operation=`snapshot`、deadline_at。响应回显身份，成功时将纯导出 DTO 平铺到响应并带 outcome=`succeeded`，失败时 outcome=`failed`+固定 error_code+空 files；没有请求方选择路径或命令的字段。协议严格拒绝 duplicate keys、非法 null、未知字段、额外文件与超限；没有可领取请求的 poll 响应明确使用 request=null；原生 app 只对自己已确认的文件名单执行。原生单请求和 daemon 每项目单 slot 都有界。

### 持久 grant，而非仅内存校验

新增 additive schema-3 grant 表，仅存元数据。`ProjectScopeSpec{id,profile,selection_digest}` 是操作员配置；`ProjectGrant{project_id,profile,selection_digest,companion_id,state,generation,sequence,connected_until,updated_at}` 表示独立的本机读取许可。配对身份由受控安装产生，专用 token 不能调用 dashboard/Outbox/任意任务 API；真实目录及 bookmark 留在 app 容器。首版可用私有配置/明确本地配对交付 token，不必先实现通用网络配对服务，也不能通过参数、query、公开日志暴露它。

Core 接口冻结：`SyncProjectScopes`、`ProjectGrants`、`BindProjectCompanion(projectID,companionID,expectedGeneration)`、`ApplyProjectGrant(companionID,update)`、`RenewProjectGrant(companionID,projectID,generation,selectionDigest)`、`ResetProjectConnections`、`ValidateProjectLease(taskID,runID,leaseToken)`。所有方法带 context；Bind/Apply/Renew 返回 ProjectGrant+error。Apply 的 update 为 project_id、selection_digest、state、sequence、expected_generation。

- 配置新增始于 needs_selection；变更或移除提升 generation 并使旧 scope 无效。最多一个当前配置 scope，历史身份也有硬上限。
- 配对使用新的随机 companion ID；替换配对提升 generation、清零该配对 sequence 并要求重新选择。旧 token/peer 不能更新新 grant。
- app 的 sequence 在每次授权状态更新前持久化递增。active/paused/revoked/needs_selection 更新需同时匹配 expected_generation；成功提升 daemon generation。精确重复请求只返回原确认，不能重新延长 TTL；同 sequence 不同内容、旧 generation 或旧 companion 均拒绝。
- active 更新和匹配的 Renew 使用 daemon 时间授予 30 秒连接新鲜度；心跳不提升 generation，不修改目录授权。启动 worker 前 Reset 清空新鲜度，再等本次进程真实连接；不在只读打开数据库时偷偷修改状态。
- Task.Input 仅为 project_id/grant_generation/selection_digest。Enqueue 检查合法当前授权；Claim 在同事务核对配置、代次及连接新鲜度。active 但离线的任务等待、零 attempts，不阻塞其他能力。旧代次任务取消，不自动改写成新授权。
- ValidateProjectLease 在同事务检查 task/run/token/期限及当前 grant，供 broker 的受信 closure 使用；lease token 不发给 native app。最终 Complete 再在保存成功 task+Run 的同一事务中核对 grant。这样撤销与完成有确定的事务先后顺序，不能出现“HTTP 已检查、随后撤销、最后仍完成”的窗口。
- app 本地撤销先停止读取并移除 bookmark，发送新 sequence；只有收到 daemon 确认才能显示“服务端撤销已确认”。历史产物不被伪装成从未读取。重连优先同步撤销，不能先请求工作。
- broker slot 是短期内存状态；instance_id 防重启重放，request/run/期限防取消、重试和乱序响应。只读请求不需要 runner 式外部副作用 ledger；任务和执行记录仍由既有 SQLite、租约、预算及有界重试保存。

### 可独立实现与真实验收

1. `internal/agentcore/project_{types,grants}.go` + tests，窄改 Store 的 Enqueue/Claim/Complete/Decide/Retry 和 project.snapshot profile；测试旧 schema3 升级、同配置不复活撤销、配对/代次/sequence 重放、离线零 attempts、无关任务排空、启动 TTL 重置、真正并发 revoke vs complete、旧审批/历史不被改写。
2. `internal/agentproject/` 纯 selection/DTO/严格解码/broker，`internal/agentserver/project_companion.go` + tests；不反向依赖 Core 的纯模块。服务层验证独立凭据、限额、nonce、取消、旧实例、旧 run 和迟到响应；原生 token 与 dashboard token 双向隔离。
3. 原生 Objective-C 只读导出器及合成安全测试由独立 agent 负责；原生协议 client 只连接固定 loopback 地址，禁代理和重定向。书签选择、恢复、退出及后续发布身份验证仍由完整 app 承担。
4. root 负责 runtime/config glue：启动 freshness barrier、任务→broker→验证→私有 artifact→Core Complete。成功声明限于所选文件有时间范围的工作树观察；不称原子 Git snapshot、不称项目理解或 L5。
5. 合成 E2E 使用实际 app 和本地 daemon：选择→grant→显式任务→后台只读导出→hash/完整性核验→本地产物；取消、离线、撤销、daemon/app 重启均有反例。实际项目仅在此通过后进行一次系统确认，首次仅读取名单内非敏感文件、零模型调用、无生产配置扩大。


## 2026-11-07 安全审查后的最终 TLS 与配对契约

普通 loopback HTTP + bearer 只验证请求方，不能防止本机另一进程占用已停止 daemon 的端口冒充服务端。最终实现不在 HTTP 看板承载 companion 通道：`listen` 保留普通看板，新增不同端口的 `project_listen`，两者均要求精确 IPv4 `127.0.0.1`。专用服务仅提供 `/api/project-companion/{grant,renew,poll,response}`，拒绝无 TLS 的请求及通用 dashboard API；普通看板也不回退代理 companion 请求。

- 首次启用时，Go 在私有状态目录 `project-tls/`（0700）创建 `server-cert.pem` / `server-key.pem`（0600）；ECDSA P-256 自签单叶证书，IP SAN 为 `127.0.0.1`，用途仅 serverAuth，有效期 90 天，TLS 最低 1.3。没有系统或钥匙串信任根安装。
- 后续启动复用同一证书与私钥；非私有、损坏、过期、缺失或身份不匹配材料导致启动失败，不静默换证。维修/轮换必须明确重新导出配对并在原生 app 核对。
- 私有配对 JSON 固定字段：`schema:1`、`endpoint:https://127.0.0.1:PORT`、`server_cert_sha256`、`companion_id`、`project_id`、`token`、排序 `paths`、`selection_digest`、`grant_generation`、`sequence`。指纹为单个 CERTIFICATE PEM 解码后的精确 DER 字节 SHA-256；不能哈希 PEM 排版或把它当 SPKI 指纹。
- 原生客户端在 TLS 握手中核对精确 leaf pin、有效期、IP SAN 和独立 server SSL policy；只信任该叶作为本次局部 anchor，禁止网络证书获取、系统认证回退、代理与重定向。验证后才发送 token 或文件正文。独立传输测试覆盖错 pin、错 IP、DNS 字面值/CN-only、过期/尚未生效证书以及同进程先成功再错 pin，拒绝时 HTTP 请求数为零。
- 配对导出不得向未认证 HTTP 端口发送 dashboard token。最终导出方案只读取受保护的私有配置、专用凭据、证书及 SQLite 当前 grant，不读取 dashboard token、不请求网络、不修改身份或授权。mode=ro/query_only 的固定表只读事务包括当前 WAL；允许 SQLite 使用已有 SHM 读锁，不宣称所有共享内存字节绝不变化。WAL 模式缺少现有 WAL/SHM 时，在连接前拒绝，操作步骤要求先运行 daemon；检测到文件身份/sidecar 变化也拒绝结果。标准 SQLite 若与 daemon 删除 sidecar 恰好并发，可能创建协调文件后被检查拒绝，不能扩大为任意并发下文件系统零写承诺。导出不是连通性证明，随后 TLS/代次握手仍须通过。具体边界与回归以 `scripts/agent/project-pairing.py` 为准。
- app 的 `Forget local pairing` 是明确人工操作：本地立即停止读取，原子写入不含凭据的 tombstone 并删除 bookmark；显示远端撤销尚未确认。它允许旧 token 或 scope 已失效时重新导入配对，新配对必须重新选目录，迟到旧确认不得恢复权限。它不代替远端 revoke，也不删除 daemon 已有历史产物。
- 备份保存 grant/任务/运行历史及成果，不复制专用 token、TLS 证书/私钥或 app bookmark。默认恢复配置无项目 scope；实际恢复 daemon 在 worker 前退役旧 grant、清除连接新鲜度。真实临时 daemon 的合成回归验证成功快照/哈希保留、旧任务零 attempt 取消、Retry 拒绝及无 HTTP companion 回退。

当前自动验证覆盖源码和合成状态，不能据此宣称生产已部署、真实项目已授权、跨发布书签稳定或登录/崩溃自动恢复已验收。后续任何完整原生 E2E 应记录所用二进制/协议版本、TLS 拒绝反例及临时进程清理，保留零模型调用和不修改源文件的边界。
