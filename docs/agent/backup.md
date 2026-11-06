# Agent 备份与恢复

中文 | [English](backup.en.md) | [Agent 使用说明](README.md)

`scripts/agent/backup.py` 是已经实现的本地备份工具，使用 Python 3.11+ 标准库，适用于 POSIX 系统。它通过 SQLite 在线备份 API 固定一个读取快照，运行中的 Agent 可以继续写入；复制完成后执行数据库完整性检查和产物哈希核验。工具不会停止、重启或修改服务配置。

## 备份范围

| 内容 | 处理方式 |
| --- | --- |
| SQLite 任务、运行、Inbox/Outbox、事件、策略与交付队列 | 完整数据库快照，保留所有表、索引和触发器；支持 Agent 数据库 schema 1、2、3 |
| `artifacts/`、`plans/` | 复制平面目录中的普通文件；拒绝符号链接和嵌套目录；忽略尚未发布的 `.pending-*` 临时文件 |
| 配置 | 生成 `config.template.json`，只保留经过校验的 worker 数、轮询间隔、超时和每小时执行预算；其余采用受限默认值 |
| Dashboard token、模型环境文件、登录凭据、日志及其他状态目录文件 | 不复制 |
| 源文件、Core 数据库、Git 仓库、可执行文件和 Node 依赖 | 不包含；在目标机器另行部署 |

快照中的任务和运行所引用的产物必须全部存在，并且大小、SHA-256 与数据库登记值一致。资源目录在数据库快照之后扫描，因此可能包含快照尚未引用的新增不可变产物；数据库仍保持同一时点的一致性。正在改变的文件会导致备份失败，不产生成功包。

**备份仍包含私人任务、输入、结果、计划和审批内容。** 排除凭据文件不等于清洗数据库中的私人内容；如果任务本身包含密钥，备份也会保留它。备份应存放在受保护的位置，不能提交到 Git。SHA-256 用于发现损坏，不是包的签名；只恢复来自可信存储的备份。

## 在线备份

从仓库根目录执行，以下路径均为占位符。源状态目录必须已存在；备份父目录须已存在，最终备份目录必须不存在，且位于源状态目录之外。

```sh
python3 scripts/agent/backup.py backup \
  --state /absolute/private/agent-state \
  --output /absolute/private/backups/agent-2026-11-06
```

成功输出只包含操作、文件数和数据库 schema/任务/运行数量，不输出正文或凭据。包中包含 `agent.db`、`artifacts/`、`plans/`、`config.template.json` 和最后写入的 `manifest.json`；空资源目录可以不存在。manifest 登记 UTC 时间、文件路径、字节数、SHA-256 和数据库计数。不要直接复制运行中的 `agent.db`，因为最新事务可能仍在 WAL 中。

要求目录权限为 `0700`，参与备份的普通文件为 `0600`。新建目录和文件使用同样权限。单个资源上限 16 MiB，数据库上限 512 MiB，总文件大小上限 1 GiB，最多 10,000 个登记文件，manifest 上限 4 MiB；每次 SQLite 备份或完整性验证设有 60 秒期限。达到限制会失败，应先调整存储和保留策略，再重新备份。

如果配置实际位于状态目录之外，工具不会读取该外部配置，生成的模板采用默认值。即使状态内有 `config.json`，凭据路径、来源路径、模型目标和研究主机也不复制；模板将模型数据策略重置为 `approval`，关闭自动模型计划、Atrium 感知与桌面通知，并清空外部来源。

## 验证并恢复到新目录

```sh
python3 scripts/agent/backup.py restore \
  --backup /absolute/private/backups/agent-2026-11-06 \
  --state /absolute/private/agent-restored
```

目标目录必须不存在，且位于备份之外。恢复前先检查 manifest 格式、重复路径、路径穿越、符号链接、文件权限、所有哈希、SQLite 完整性、数据库计数和产物引用；验证未通过时不创建目标目录。复制期间重新计算哈希，失败则清理本次新建的目录。已有状态绝不会被覆盖。

恢复生成 `config.template.json`，其中 `data_dir` 已指向新目录，并写入 `restore-report.json`。它不会恢复 token，不会生成可直接替代原配置的 `config.json`，也不会启动服务。

启动前完成以下操作：

1. 在目标机器部署兼容的 Agent 二进制及锁定的适配器依赖，按 [Agent 使用说明](README.md) 配置运行环境。
2. 将恢复模板作为新配置起点，设置本机绝对路径、来源 ID、模型/MCP 凭据引用和研究白名单。私有配置保持 `0600`；重新确认模型数据授权范围。不要复用源机器登录文件来绕过授权。
3. 切换运行环境前停止原服务，或明确隔离两个实例的来源和外部操作。恢复是账本回到旧时点，不会撤销快照之后已经发生的外部操作；需要人工对账，以免重复执行。
4. 检查待执行任务、未决 Outbox、失败任务与交付队列，再使用新配置运行 `atrium-agent serve --config /absolute/private/agent-restored/config.json`。服务会为缺少 token 的新状态生成新的私有 dashboard token，旧浏览器凭据不再适用。

恢复数据库保留已有租约和执行状态，由正常运行时的恢复机制处理；工具不擅自将任务标记成功、不批量重试，也不批准未决操作。审批仍受当前能力策略、有效期和依赖结果校验约束。不要同时让多个服务写入同一恢复目录。

## 验证记录与维护

2026-11-06 至 2026-11-07 的合成验证覆盖 12 个测试：在线 WAL 持续写入、完整恢复、schema 2 交付队列保留、schema 3 上下文来源及条目完整恢复、凭据和日志排除、损坏文件/数据库、路径穿越、重复 manifest 条目、符号链接、大小限制、缺失产物以及拒绝覆盖。真实临时 Agent 进程测试完成了任务执行、在线备份、停止原进程、恢复到新目录和再次启动，确认任务/运行/产物保留、真实上下文表逐行一致、dashboard token 更新。该测试不调用外部模型，也不使用真实家庭资料；它不等同于长期灾难恢复演练。

```sh
go build -o /absolute/test-bin/atrium-agent ./cmd/atrium-agent
ATRIUM_AGENT_TEST_BINARY=/absolute/test-bin/atrium-agent \
  PYTHONDONTWRITEBYTECODE=1 \
  python3 -m unittest discover -s scripts/agent -p 'test_backup.py'
```

未提供 `ATRIUM_AGENT_TEST_BINARY` 时，真实进程恢复测试会明确跳过，其余测试仍运行。失败时工具输出稳定错误码并返回非零状态；保留原状态和可信备份，排查后向新的目标目录重试。后续数据库 schema 必须先更新验证器并补充恢复测试，不能直接忽略版本检查。
