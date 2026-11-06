# 研发补丁候选

中文 | [English](development.en.md)

可选的 `development.test` 现已实现独立[隔离测试报告](development-testing.md)。需要显式配置固定测试范围；本页提案的静态清单仍保持未验证，不由后续测试改写。

本阶段实现 `development.snapshot` 和 `development.propose`：从已登记仓库的固定提交读取明确授权的文件，经过源码共享审批后，请配置的无工具模型生成结构化修改，再由宿主生成补丁、清单和候选文件包。它是 **L3 中间成果**，不是可以自动运行测试、修改原仓库或提交 PR 的编码代理。此文档描述当前分支实现；不代表已经部署或已为真实私人仓库授予权限。

## 配置与使用

运维在私有 Agent 配置中登记来源；路径必须已获得操作系统和用户授权，提交必须是完整小写十六进制 SHA（40 或 64 位），不能用分支名。以下仅是合成示例，应替换为已经审阅的固定提交与文件集合：

```json
{
  "development_sources": {
    "synthetic-repo": {
      "path": "/absolute/authorized/synthetic-repo",
      "commit": "<full-reviewed-commit-sha>",
      "files": ["src/greeting.go"],
      "allowed_creates": ["src/greeting_test.go"]
    }
  }
}
```

首版仅支持真实 `.git` 目录的普通仓库；拒绝 linked worktree、bare 仓库、仓库/对象目录软链接、object alternates，以及可执行文件、软链接或 submodule 来源。宿主使用私有 Git 配置，核验 commit/tree/blob 对象哈希并检查选定路径的大小写别名，不加载仓库 hooks，也不读取未提交文件。

仓库 ID 匹配 `[A-Za-z0-9][A-Za-z0-9_-]{0,63}`。能力是否可用以看板为准；生成提案还需要已配置的模型。模型上下文还包含已登记来源 ID、可用能力与允许网页主机等元信息，不包含本地路径或凭据。计划器不能自行选择提交、文件或命令。

1. 新建 `development.snapshot`，高级 JSON 输入 `{"repository_id":"synthetic-repo"}`。宿主读取固定提交的文件并保存可下载快照；不执行仓库代码。
2. 在成功快照的详情点击“基于此快照生成补丁候选”，或新建 `development.propose` 并选择同仓库的成功快照。输入 `{"repository_id":"synthetic-repo","goal":"修正合成问候语"}`。目标最多 4096 个 UTF-8 字节。
3. 在 Outbox 核对完整目标、接收方和依赖证据，下载快照查看**实际将共享的源码**。批准后才会把快照、文件哈希清单及目标发送给配置的模型；若启用安全检查服务，也会使用该服务。批准规划不等于批准源码共享。
4. 下载提案的四份成果：审阅说明、统一差异、JSON 哈希清单、候选 ZIP。看板使用实际成果路径，文件名可能是内容哈希。交付确认会包含全部四份成果，在本地核验后生成回执；这不授权应用到原仓库、执行代码、发送消息或发布。

模型规划最多 8 步。每个 `development.propose` 必须依赖恰好一个同仓库的 `development.snapshot` 步骤；宿主另附规划父任务。UI 的选择检查只是辅助，权限、依赖、来源与成果完整性由宿主再次验证。

## 边界与结果解释

模型使用现有 `draft` 协议返回文本，内容必须严格为 `{"changes":[{"path":"src/greeting.go","operation":"update","base_sha256":"<original-sha256>","content":"complete replacement text"}]}`。更新仅限快照文件且必须匹配原始 SHA-256；新增仅限 `allowed_creates` 的精确路径，省略或使用空 `base_sha256`。宿主拒绝未知字段、删除、改名、权限/链接/二进制操作及无实际变更的提案。模型生成的差异文本不具有路径授权效力。

最多 8 个快照文件、8 个允许新增路径、8 项修改，结果文件总数也最多 8。每个文件最多 8 KiB，快照、修改内容和结果分别最多 32 KiB。完整模型提示还包含目标、哈希清单和协议，受独立 32 KiB 上限约束；超限在启动模型前失败，不截断源码。路径采用保守 ASCII 相对路径集合，拒绝大小写别名、路径穿越和前缀冲突；依赖清单、CI、凭据、Agent 指令、可执行脚本等敏感路径在首阶段禁止。

成功清单为 `validation: static_validated`、`verification: unverified`。这只表示格式、范围、基线哈希、结果树和差异经静态校验；没有编译或执行生成代码的测试。测试文件可以成为候选内容，也不会自动运行。候选只在内存中构造，原仓库不变；ZIP 中普通文件权限设为 0600。没有通用 shell、自动安装依赖、TCC 绕过或原仓库应用接口。未来执行测试和应用补丁需要单独的隔离执行器与明确授权。

路径保护不能证明源码没有秘密或恶意内容。登记文件范围与审核实际源码共享仍是必要边界。授权绑定具体资料和策略；源码或配置变化需要重新核验。

## 验证范围

协议测试覆盖登记 ID、可用能力、同仓库快照依赖、越权字段和 UTF-8 预算。真实 Chrome 对临时本地服务验证了源码共享文案、完整证据入口、禁止缺少或不匹配快照的表单提交，以及锁定、移动布局和个人上下文回归。研发 UI 的任务/审批使用明确的合成展示夹具，没有调用真实模型或批准真实源码。内核的合成 Git 测试检查差异互操作性；这些都不等同于执行模型生成代码的测试或生产部署验证。


## 真实合成补丁闭环

2026-11-07，`scripts/agent/development-e2e.py` 使用实际临时 daemon 和现有 Codex 适配器，在新建的虚构算术仓库上完成了快照 → 源码共享确认 → 补丁提案 → 四份产物核验 → 本地交付确认 → 回执，共三个任务/运行、两次脚本模拟批准。重启保留待确认的共享请求，登记的原仓库未被修改。详见[脱敏证据](evidence/development-2026-11-07.json)。

独立前台验证器先要求候选源码除空白外与已知安全的算术函数完全一致，才在新副本运行固定 Go 测试。原始测试失败，补丁实际应用后测试通过。这验证了补丁兼容性和该项特定修复；daemon 仍报告 `verification: unverified`，没有通用隔离 runner。脚本不会执行任意模型生成代码。

```sh
python3 scripts/agent/development-e2e.py \
  --binary /path/to/atrium-agent \
  --model-adapter /path/to/release/adapters/agent/run-codex.mjs \
  --model-env /path/to/private/model-env.json --node /path/to/node
```

源码快照和候选文件是保存在 Agent 私有状态目录中的产物，也会进入产物备份。移除来源登记使后续模型策略失效，但不会删除历史产物或备份。上述验证不代表已经获准共享私人源码，也不代表任意仓库均达到生产验收。
