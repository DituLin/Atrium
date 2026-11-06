# 隔离研发测试报告

[English](development-testing.en.md)

本次增量增加 `development.test`，交付 L3 中间测试报告。它在专用 VM 中，对登记的基线和经过校验的候选文件执行固定离线 Go 命令。不自动修改原仓库、发布 PR、证明测试覆盖完整或把目标标为 L5。真实验收另行记录，不能用实现和单元测试代替。

## 操作者配置

先安装[隔离执行环境](isolated-runner.md)并启动 VM，再配置固定绝对路径及选定来源：

```json
{
  "runner_root": "/absolute/private/agent-runner",
  "runner_python_path": "/absolute/path/to/python3",
  "runner_adapter_path": "/absolute/release/deploy/agent/runner-job.py",
  "task_timeout_seconds": 360,
  "development_sources": {
    "synthetic-math": {
      "path": "/absolute/private/synthetic-repository",
      "commit": "<full-fixed-Git-commit>",
      "files": ["add.go", "add_test.go"],
      "allowed_creates": [],
      "test_profile": "go-stdlib-v1"
    }
  }
}
```

该配置接受最多 8 个范围内的 Go 文件，每个 8 KiB、合计 32 KiB。基线至少包含一个 `_test.go`；原测试必须逐字节不变，禁止新增测试文件。拒绝含外部域名、相对路径或 cgo 的导入；这不等于完整依赖解析。执行器提供固定模块文件并禁止下载。缺失依赖和编译错误仍是命令失败。构建标签、平台选择以及存在测试文件，都不能证明执行了有效测试。

固定命令为 `go test -json -count=1 -timeout=180s -mod=readonly ./...`。宿主执行器另外限制阶段时长，容器限制为 1 CPU、512 MiB 内存、128 PID，无任务网络、无宿主挂载、根文件系统只读。只把校验后的内存文件打包为受限 tar 流；不会在宿主解压或执行候选 ZIP。每阶段输出上限为 64 KiB。固定镜像与隔离局限见执行环境说明。

## 任务和人工确认流程

开启该配置的来源生成提案后，会自动建立依赖于提案的 `development.test`。也可直接创建输入为 `{"repository_id":"synthetic-math","profile_id":"go-stdlib-v1"}` 的任务，依赖恰好一个成功提案及可选的计划任务。宿主寻找提案的原始快照，检查四项产物哈希，重建候选文件，并把请求绑定到基线与候选的确切字节。任务不能选择命令、可执行文件、镜像、容器参数、路径或凭据。

原提案清单仍保持 `static_validated` / `unverified`。独立报告包含请求、镜像与配置摘要、执行身份、原清单、受限基线/候选输出及其哈希、退出码、终止原因和清理确认。`command_passed` 仅表示固定候选命令以零退出，未发生 OOM/异常终止，并确认清理；它不能证明所有预期行为或输出可信。断言失败、编译错误和缺失依赖都可能表现为 `command_failed`，需要查看日志。超时、OOM 和基础设施故障不算通过。

自动交付确认等待该报告，并与原四项提案产物共同绑定。报告完成可能描述失败或不确定结果，审阅时仍需核对。确认只生成本地回执。生产模型的源码外发仍先经过独立 Outbox 授权。过期来源不能启动新测试，也不会阻止其他交付候选继续处理。

## 持久化归属与恢复

调用控制器前，账本先把唯一执行身份绑定到当前任务运行及有效租约；元数据不保存源码、凭据或日志正文。持久随机安装身份、请求摘要及配置/镜像身份共同绑定容器名称与标签。存在活动任务时保守暂停领取新任务；已运行的任务和心跳可以结束。看板展示活动执行、推进判断、运行关联和可下载报告。

控制器使用私有全局锁和独立进程会话的监管程序。Agent 进程退出后，监管程序仍限制时长并清理所属容器。Docker 创建前先持久化创建意图。清理必须成功查询 Docker 并核对完整身份；Docker 不可达不等于容器不存在。创建请求尚未确定时，不能仅因容器暂不可见就宣布清理成功。

启动时先尝试清理再启动工作线程；周期感知会重试过期任务。截止时间本身不会解除保留。清理未确认时，账本保留活动任务并阻止新领取。清理成功只关闭执行保留，不虚构任务成功；中断运行仍交给已有租约恢复处理。Core 元数据最多保留 512 项，裁剪已过截止时间的关闭历史至 256 项；运行历史继续保留执行 ID。控制器单独限制 512 条旁路记录，最多保留 256 条已过截止时间且确认结束的报告；扫描上限为 4,096 项，每文件 256 KiB。未确认或未过期记录不会裁剪。仅识别并清理中断遗留的特定原子状态临时文件；可能正在写入的取消临时文件保留并计入扫描预算。该独立执行器范围与 VM 健康不在 Agent 状态目录的磁盘准入检查之内。

恢复绑定原执行配置与代码指纹。存在未解决任务时，不能替换执行根目录、控制器或镜像，再用新的空 VM 证明旧任务已清理；应先恢复原可信配置解决任务。迁移或替换版本前确认没有活动任务，避免把同一账本的两个恢复副本同时连接到同一执行器。更换根目录需要重新配置和验收。启动 Agent 本身不会安装或启动 VM。

## 合成资料真实验收

```sh
python3 scripts/agent/development-runner-e2e.py \
  --binary /absolute/release/bin/atrium-agent \
  --model-adapter /absolute/release/adapters/agent/run-codex.mjs \
  --model-env /absolute/private/model-env.json \
  --runner-root /absolute/private/agent-runner \
  --runner-adapter /absolute/release/deploy/agent/runner-job.py
```

该脚本使用虚构算术源码、不变的测试、临时服务、真实模型生成、实际 VM 执行和脚本模拟确认，检查基线失败、候选通过、原仓库不变、输出/产物哈希及报告与本地交付的绑定。不会确认生产 Outbox。它不等于任意项目、真实家庭资料或长期无人值守验收。

2026-11-07 的真实运行通过：交付流程 4 个任务，另加 1 个恢复探针，共 5 个任务/5 次运行。探针在 Docker 确认基线容器运行时强杀临时 Agent，重启后取消探针，再确认两个所属容器均不存在、清理已记录且只尝试一次。见[脱敏证据](evidence/development-runner-2026-11-07.json)。
