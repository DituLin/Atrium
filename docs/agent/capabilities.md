# Atrium Agent 能力盘点

[English](capabilities.en.md)

本文记录 2026-11-06 开发环境的只读发现，以及可重复运行的诊断方法。它是能力发现证据，不能替代后台执行器的授权、联网和端到端验收。版本随主机和 PATH 变化；迁移后应重新运行诊断。

## 可重复诊断

需要 Python 3.11+ 和 POSIX 系统，在仓库根目录执行：

```sh
python3 scripts/agent/doctor.py
python3 -m unittest discover -s scripts/agent -p 'test_doctor.py'
```

诊断输出 JSON：固定 CLI 清单的路径和版本、固定配置文件的存在状态与已知字段名、MCP 数量及传输类型、Skills 根目录及直接子目录数量。只执行代码中明确列出的版本命令；不会执行配置中的 MCP 命令、加载 Skill 指令、登录服务、调用模型或发送消息。每个版本进程限制 5 秒、8 KiB 输出，最多并行 4 个；超时或输出超限后终止整个探测进程组。配置读取上限为 1 MiB，拒绝最终路径组件为符号链接的文件及非普通文件。

版本探测使用精确格式提取版本号，原始 stdout/stderr、任意配置键、MCP 名称、命令参数、环境变量值和认证资料不会写入 JSON。仅保留固定的配置字段名和聚合计数。CLI 子进程只继承 PATH、HOME、TMPDIR、SYSTEMROOT（存在时），并设置 CI/NO_COLOR，不主动传递模型 API 凭据。已安装程序本身仍可能读取自己的本地配置，因此版本探测不是安全沙箱，也不证明程序可信。JSON 含本机可执行文件路径，只在私有运行目录保存；不要直接提交主机原始报告。

## 实测主机能力（历史证据）

| 能力 | 观察结果 | 后台复用条件 |
| --- | --- | --- |
| Codex | PATH 上的 npm 安装失败，缺失原生二进制；桌面应用内置版本 `0.163.0-alpha.11.1` 可执行 | 显式配置有效二进制；单独验证非交互认证与限额 |
| Claude Code | `2.1.292` 的版本命令成功 | 需单独验证后台认证、权限和额度 |
| OpenClaw | `2026.9.8`；现有 Gateway 的 launchd 状态为 running | 复用已有受限工具宿主协议；避免与现有 Gateway 共用调试状态目录 |
| Pi / Super-Agent | 首次盘点时不在 PATH；Pi 用户配置缺失 | 由后续安装和集成验收决定是否可用，不能因配置文档存在而标为已运行 |
| Node / npm / pnpm | `24.21.0` / `11.19.0` / `11.25.0` | 固定依赖锁文件并在部署 PATH 中显式提供 |
| Go / Python / uv | Go `1.27.1`，Python `3.12.10` 或 `3.13.3`（不同 PATH），uv `0.11.3` | 部署固定解释器；doctor 需要 Python 3.11+ |
| Git / GitHub CLI | Git `2.49.0`，gh `2.92.0` | CLI 可用不等于已获得仓库写入权限 |
| 浏览器自动化 | 仓库 e2e 的 Playwright `1.63.0` 包存在；Google Chrome 应用存在 | 独立隔离浏览器 profile、安装浏览器依赖并完成真实操作验证 |
| 文档与媒体 | FFmpeg `8.1`、Poppler `26.05.0` 可运行；桌面运行库提供 docx、pptxgenjs、pdfjs-dist、sharp、Playwright | 固定可重建依赖；桌面缓存路径不应作为跨主机部署契约 |
| Docker / Tesseract | 首次盘点未在 PATH 发现 | 当前可用能力不能依赖这些程序 |
| Superpowers / Skills | 三个已知根目录分别有 32、14、34 个直接 Skills | 指令材料不是 daemon；按任务加载、版本固定、检查许可证和工具可用性 |

已验证的桌面 Codex 二进制位置为 `/Applications/ChatGPT.app/Contents/Resources/codex-cli/bin/codex`。该位置属于本机应用安装约定，不是可移植 API。

## 现有 Atrium 接口与运行资源

仓库已有 `internal/homemcp` 的 MCP stdio 服务、`internal/brain` 的 JSONL 工具宿主，以及 `adapters/openclaw` 的专用插件。MCP 配置只保存 `core_url`、`ca_file`、`token_file`、`request_timeout_ms`；凭据来自权限为 `0600` 的独立普通文件，使用家庭 CA 验证 HTTPS，并禁止重定向。应优先复用这些受限接口，而不是向新 Agent 开放无约束家庭档案或 shell。

现有部署可抽象为 `$ATRIUM_HOME/atrium`、`$ATRIUM_HOME/config.yaml`、`$ATRIUM_HOME/data` 和 `$ATRIUM_HOME/brain/{home-mcp,atrium-brain-host,openclaw.json}`。首次只读检查发现 Core listener 配置为 `0.0.0.0:8443`，本机 MCP 的 Core origin 为 `https://localhost:8443`。这些是配置事实；当次沙箱中的健康请求失败，不能据此宣称 Core 健康或不可用。OpenClaw Gateway 的 launchd 状态可读且为运行中；未在用户 GUI domain 发现名为 `com.atrium.core` 的作业，这不排除系统 domain 或其他启动方式。

原有 OpenClaw 集成包含持久操作 ID、预算、权限、取消与恢复、调用回执；文档记录过真实模型/设备验收。该历史证据与本次新 Agent 的验证应分别维护。现有 IM 通道配置也不能作为新 Agent 已完成通知授权或送达验证的证据。

## 当前聊天能力与后台能力的边界

当前聊天工具清单包含 Web 搜索、Google Drive/Docs/Sheets/Slides、Gmail、Calendar、Contacts、Slack、Figma、Pages、Sites、代码审查、Node REPL 和浏览器/桌面自动化。它们可以支持这次研发；后台进程不会自动继承这些工具或登录会话。Codex 本地配置发现 2 个 stdio MCP 项，不能据此认定为稳定公共 MCP 服务或可供 daemon 使用。

每项后台集成都需要单独的适配器、最小权限认证、出站操作策略、超时/成本预算、审核日志与验收。默认不得导出当前聊天访问令牌、浏览器 Cookie 或桌面 IPC 凭据。浏览器/联网内容和 Skill 文件都是不可信输入，不能覆盖系统权限策略。对外发送、发布及敏感修改应通过任务中心的 Outbox 授权流程。
