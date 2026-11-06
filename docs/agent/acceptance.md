# Atrium Agent 验收记录

中文 | [English](acceptance.en.md)

日期：2026-11-06。本记录区分代码能力、真实环境验证和未完成事项；不把短时测试写成长期运行保证。所有公开测试资料为合成内容，私有运行配置与产物不在仓库。

| 模块 | 已验证 | 边界或待完成 |
| --- | --- | --- |
| 持久任务中心 | SQLite 事务、幂等发现、L1–L5 能力上限、依赖图、有界并发、租约恢复、重试、取消、历史分页 | 单机部署；未实现跨主机调度 |
| 人工确认 | 参数、策略、接收方、依赖成果哈希绑定；依赖完成后申请；拒绝/失效；变更重新申请 | 真实对外发送与发布适配器尚未实现；`delivery.review` 只生成本地回执 |
| 文件感知 | 明确来源、内容变化去重、待办提取、计划触发 | 不扫描整个个人目录；优先级主要来自配置和任务策略，不声称已有完整个人长期记忆 |
| Atrium MCP | 复用现有 MCP SDK 与权限过滤；测试覆盖受限读取和变化去重 | 本机旧凭据返回 401；新的只读身份等待用户授权，真实家庭感知尚未验收 |
| Pi | 安装固定 SDK；真实 SDK 连接合成 streaming provider，规划/草稿/超时/截断验证通过 | 现有 DeepSeek 账号返回 HTTP 402，不能宣称 Pi 云模型可用 |
| Codex | 已有授权 CLI 的真实合成模型调用、规划→依赖子任务→草稿→人工门控→本地交付流程成功 | 本次审批由合成测试脚本模拟；没有发送真实家庭材料。硬 token 配额未验证，费用未知 |
| Superagent | 固定安全 SDK、接口/拒绝/无凭据失败测试 | 未提供服务 key；云端 guard 未验收，不当作现有保护 |
| 检索与浏览器 | 官方 MCP 文档 HTTPS 获取、Pi GitHub 页面读取、真实 Chrome 隔离解析通过 | 精确主机白名单、公网地址限制、禁用网页脚本；不使用个人登录状态或任意网页交互 |
| 文档 | 合成 DOCX/XLSX/CSV、真实原生 PDF 解析助手通过；本机项目指南提取成功 | PDF 需安装原生助手；保留不确定性说明；不是所有 Office/PDF 格式均已覆盖 |
| 看板 | 真实浏览器桌面/移动端、锁定竞态、审批、下载、历史查询通过 | 仅本机 loopback；没有远程多用户权限体系 |
| 常驻服务 | 独立 macOS LaunchAgent 已启动；真实本地任务成功；重启保留历史 | 尚未达到 24 小时或更长连续观察；Linux 模板未在本轮实际部署 |
| 资源 | 执行次数事务预算、worker/时间/输出上限、日志轮转、磁盘准入保护 | 不是严格 OS 级磁盘/CPU/内存配额；当前用户进程不是容器隔离 |

## 可重复验证

```sh
GOCACHE=/path/to/private/go-cache go test -p 2 ./...
make test-agent
ATRIUM_BROWSER_E2E=1 ATRIUM_BROWSER_CHANNEL=chrome npm test --prefix adapters/agent
python3 scripts/agent/e2e.py --binary /path/to/release/atrium-agent
python3 scripts/agent/dashboard-smoke.py \
  --binary /path/to/release/atrium-agent --browser-channel chrome \
  --playwright-module /path/to/release/adapters/agent/node_modules/playwright
```

可选真实模型闭环在 `e2e.py` 后追加 `--model-adapter /path/to/release/adapters/agent/run-codex.mjs --model-env /path/to/private/model-env.json --node /path/to/node`。它只提交脚本内置的虚构资料，并明确模拟确认，不批准生产 Outbox。浏览器与完整 Go 回归建议依次执行，避免高负载导致超时误报。

代码测试不能代替用户授权。实际家庭读取、新数据接收方、对外发送和发布需要对应授权与逐项真实验收。接下来应完成家庭身份授权、在批准的数据范围内启用主动计划、持续观察后台恢复与资源使用，再逐步增加受控外部执行器。
