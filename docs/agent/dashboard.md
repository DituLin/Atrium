# Agent 运维看板

[English](dashboard.en.md) · [能力盘点](capabilities.md)

看板由 `internal/agentserver` 内嵌在 Agent 二进制中，无独立前端构建或外部字体依赖。监听地址必须是数字 loopback 地址；服务命令进一步校验 Host，拒绝 DNS rebinding。页面静态外壳公开，所有 `/api/` 请求要求 bearer 令牌。令牌手动输入、仅保存在当前页面内存，刷新或锁定后清除，不进入 URL、Cookie、localStorage 或 sessionStorage。

## 操作流程

连接后可浏览总览、Inbox、Outbox、任务中心、执行记录与工具能力。页面每 5 秒同步，隐藏标签页暂停自动同步。任务中心显示等级、状态、尝试次数、依赖、结构化结果和交付文件；可取消、重试或重新发起确认。执行记录同时展示任务事件与各次执行尝试。

新建文本任务时填写目标和工作说明；上下文整理、文稿与规划使用文本输入。其他能力可以通过高级 JSON 输入其明确要求的字段。已完成任务的“提交交付确认”会带入成果清单，生成 `delivery.review` 任务；它执行本地交付回执，不发送邮件或公开发布。

文稿生成与任务规划默认属于向配置的外部模型共享资料的敏感操作。Outbox 明确标注“外部模型资料共享”，展示待共享的精确输入，以及已完成依赖的摘要、完整结果哈希和查看原任务证据的入口；本地成果交付则单独标注，不混同于向外发送。具有依赖的敏感任务须等待依赖完成后才产生可确认条目。

Outbox 展示完整操作内容、授权摘要和有效期。批准绑定当时的摘要与任务版本，陈旧或重复授权返回冲突。过期条目可重新发起确认。敏感内容以文本展示，不作为 HTML 渲染。下载必须对应已成功任务中的成果清单，服务器核对路径、长度和 SHA-256，固定作为附件下载。

初始快照包含全部活跃任务和最近 200 个终结任务，以及最近的执行与事件记录。依赖证据按完整结果哈希绑定，结果变化后旧授权失效。统计来自当前已加载任务；任务中心的“加载更早的任务历史”提供按 ID 游标分页。历史交付仍可通过单任务 API 和下载端点访问。

## API 契约

所有 API 使用 `Authorization: Bearer <token>`。所有 POST 还必须带与请求 Host 和协议完全相同的 `Origin`，例如 `http://127.0.0.1:8790`，并使用 `Content-Type: application/json`。不支持 CORS，不接受代理转发头作为来源凭据。JSON 最大 256 KiB，未知字段、尾随 JSON 和错误类型被拒绝。

| 方法与路径 | 输入 / 行为 |
| --- | --- |
| `GET /api/snapshot` | 任务、Inbox、Outbox、事件、执行尝试和能力；剔除任务租约令牌 |
| `GET /api/tasks/history?limit=50&before=<id>` | 每页 1–200 个历史终结任务，返回 `tasks` 和 `next_cursor` |
| `GET /api/tasks/<id>` | 完整历史单任务，剔除租约令牌 |
| `POST /api/tasks` | `kind,title,input,source_key,dependencies,requested_level,priority,category`；新任务 201，幂等重放 200 |
| `POST /api/tasks/<id>/retry` | `{}`；失败重试或重新发起授权 |
| `POST /api/tasks/<id>/cancel` | `{}`；取消任务，不等同于撤销已发生的外部效果 |
| `POST /api/outbox/<id>/decision` | `{"digest":"<exact digest>","approve":true}`；操作者记录为 `dashboard-operator` |
| `GET /api/tasks/<id>/artifacts/<index>` | 以索引选择清单内文件；16 MiB 下载上限，长度和 SHA-256 验证 |

错误响应为 `{"error":"stable_code"}`，不向客户端回传原始内部异常。常用状态为 400 输入错误、401 未认证、403 来源错误、404 不存在、409 状态冲突或成果校验失败、413 大小超限、415 内容类型错误、500 内部错误。服务器使用 CSP、`no-store`、`nosniff` 与禁止嵌入策略；文件访问使用受限目录句柄，禁止越界路径和指向目录之外的符号链接。

## 可重复验收

```sh
go test ./internal/agentserver
python3 -m unittest discover -s scripts/agent -p 'test_doctor.py'
go build -o /tmp/atrium-agent ./cmd/atrium-agent
npm --prefix scripts/e2e install
# 首次使用 Playwright 自带浏览器时安装 Chromium：
# npm --prefix scripts/e2e exec playwright install chromium
python3 scripts/agent/dashboard-smoke.py --binary /tmp/atrium-agent
```

也可提供 `--browser-channel chrome` 使用本机 Chrome，或 `--playwright-module /absolute/path/to/playwright` 复用已安装包。`--output-dir /private/path/to/evidence` 保存纯合成截图。脚本创建独立临时配置、随机 loopback 端口和私有数据库，结束后停止服务并清理状态，不使用生产家庭资料。

2026-11-06 的真实 Chrome 验收覆盖 1440px 桌面与 390px 手机布局、减少动态效果模式、文本任务创建、成果下载、人工确认后完成本地交付、历史加载、执行记录、锁定、无浏览器持久存储，以及锁定后延迟历史响应不得重填私人 DOM。页面无横向溢出，JavaScript 错误为 0。API 测试另覆盖认证、同源限制、请求体边界、租约脱敏、陈旧授权、重试/取消、成果篡改与目录逃逸。此验收不等于外部消息发送或模型联网验收。
