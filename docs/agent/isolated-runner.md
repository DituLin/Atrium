# 隔离研发执行器

[English](isolated-runner.en.md)

当前阶段：专用 VM、固定 Go 镜像和八项真实合成边界检查已验证。后续守护进程集成完成真实 Codex 候选生成、VM 基线失败/候选通过、报告绑定的模拟人工交付，以及真实进程强杀恢复。见[隔离测试报告](development-testing.md)。原提案清单仍保持静态校验/未验证，不宣称通用 L5 或自动应用到原仓库。

## 固定安装

适用 Apple Silicon、macOS 13.5 以上；本机已确认 macOS 15.2、虚拟化支持。需要已有 Python 3.12+ 和系统 OpenSSH。无需安装 Homebrew formula、修改全局 Docker context 或给予项目目录的新访问权限。操作员在受信任的固定版本源码目录执行：

```sh
python3 deploy/agent/runner.py install --root /absolute/private/agent-runner
python3 deploy/agent/runner.py start --root /absolute/private/agent-runner
python3 deploy/agent/runner.py pull --root /absolute/private/agent-runner
python3 deploy/agent/runner.py inspect --root /absolute/private/agent-runner
python3 scripts/agent/runner-canary.py --root /absolute/private/agent-runner
python3 deploy/agent/runner.py stop --root /absolute/private/agent-runner
```

父目录必须存在。根目录由脚本以 `0700` 创建；已有目录必须有该执行器的归属标记，否则拒绝覆盖。父目录通过不跟随链接的目录文件描述符打开，已有输出目标必须为普通文件。元数据与归档采用私有原子写入，合成主机秘密文件采用随机名称独占创建。Loader 与 canary 在网络或 VM 操作前核验根目录所有者与权限、普通归属标记、与仓库一致的依赖锁及安装文件哈希。这些检查防止误配置或预置链接目标，不声称能对抗已经控制同一主机账户的攻击者。`install` 不启动 VM；`start` 不自动运行任务；`pull` 单独下载固定 Go 镜像。上述命令不安装登录服务、不删除其他 Docker 实例。不要将这些操作员命令暴露为模型可调用的任意 shell。

[runner-lock.json](../../deploy/agent/runner-lock.json) 固定 Colima 0.10.3、Lima 2.2.1、Docker CLI 29.9.3、Ubuntu 24.04 Colima-core 0.10.4 镜像 SHA512 和 Go 1.26.10-bookworm 的 Linux arm64 manifest digest。Colima/Lima 的摘要来自官方发布资产；Docker CLI 的 SHA256 是从官方 HTTPS 首次下载后记录的固定值，没有声称存在独立签名或上游校验清单。Go image digest 是官方 registry 返回并独立计算核对的 manifest 身份。安装时会重新校验下载，记录 `bin`、`share` 与配置的文件哈希；后续命令在执行前校验。Colima 正常启动会重写自身配置，成功后记录新的可信配置哈希。此记录不是防御已控制同一用户账户的攻击者的签名机制。

Lima 压缩包只有一个明确的文档便利链接 `share/doc/lima/templates → ../../lima/templates` 被跳过，其真实模板仍安装在 `share/lima/templates`；其他链接、设备和越界归档条目全部拒绝。安装目录包含上游随包提供的许可材料；Colima 为 MIT、Lima/Docker CLI 为 Apache-2.0，Go 为 BSD-3-Clause，Ubuntu/Debian 镜像各软件包按各自许可分发。不要把整个镜像误称为单一 MIT 许可。


当前固定 VM 镜像的 `/etc/resolv.conf` 指向不存在的 `systemd-resolved` 文件。引导现在明确使用控制平面 DNS `1.1.1.1`，仅在该文件缺失时修复。真实 VM 的 registry TLS 在本机仍超时；已成功执行的备用路径为：

```sh
python3 deploy/agent/runner-fetch-image.py --root /absolute/private/agent-runner
```

该固定用途下载器在主机匿名获取已锁定的官方 Go manifest/config/layers，逐项核对 SHA256 与大小，不解压层文件；生成 OCI archive 后通过专用 Docker socket 导入，要求 `RepoDigests` 与原锁定摘要相符。它不会恢复 VM 的主机代理，也不会给任务容器联网。实际下载为 287,339,888 字节，缓存仅保存在私有根目录；限制最多 32 层、单 blob 512 MiB、总计 2 GiB。Registry 重定向必须保持 HTTPS，且不会继续携带匿名授权头。

## 登录后的自动恢复与监测

在完成安装、首次启动和镜像导入后，可单独安装用户登录服务：

```sh
python3 deploy/agent/install-runner-launchd.py \
  --python /absolute/python3.12 \
  --service /absolute/fixed-release/deploy/agent/runner-service.py \
  --root /absolute/private/agent-runner
```

Python 必须使用解析链接后的绝对可执行文件路径，服务文件使用固定发布目录。安装器以 `0600` 独占创建 `~/Library/LaunchAgents/com.atrium.agent-runner.plist`，已有配置不覆盖；升级时先卸载并备份旧配置，再明确替换。它在当前用户登录后运行，每 60 秒检查一次，不提供 FileVault 解锁前或用户登录前运行的保证。停机维护前须先卸载该登录服务，否则明确停止的 VM 会被下一次检查重新启动。

每次检查核验安装文件摘要，再获取与任务控制器共用的锁。已有运行中的 VM 只接受资源、隔离、Docker 和固定镜像检查；只有 Colima 与 Lima 均明确报告现存 VM 为 `Stopped`、既有磁盘和配置有效时，才执行固定启动命令。缺失、损坏、不一致或未知状态不会触发重建、重置、下载或拉取镜像。启动禁止保存配置，且不重新签认安装清单；启动后再次核验原摘要与隔离条件。

启动意图在调用进程前落盘；独立会话的监督进程持有任务锁，启动 CLI 不继承该锁，避免 Lima 长期进程占住任务队列。前台进程被终止后，监督进程仍完成有界启动与检查。如果监督进程也中断，后续检查即使看到 VM 已运行，也会保留未解决的启动意图并显示 `startup_unknown`；新测试任务被拒绝，已有任务的精确清理仍可执行。操作员须先确认旧启动进程已结束，再修复状态，不能仅凭 VM 已运行而清除意图。每小时最多启动三次，失败退避 60–900 秒，单次启动最多 240 秒，CLI 合计输出最多 64 KiB。状态文件原子写入，权限 `0600`、上限 16 KiB，仅包含固定代码、时间和摘要。LaunchAgent 不积累原始 CLI 日志。

看板从 `service/status.json` 只读展示状态；超过 180 秒显示过期，缺失、无效与未配置分别显示。页面请求不会启动或探测 VM，记录中的程序摘要也不等于持续验证程序未变化。就绪只表示最近一次环境检查通过，不代表业务任务、模型或整个系统健康。

## 边界

专用 VZ VM 为 2 vCPU、4 GiB 内存、4 GiB 根盘加 8 GiB 数据盘（总虚拟容量 12 GiB；下载缓存、日志、稀疏盘实际占用另外统计）。`mounts: null`、禁止 SSH agent、禁止个人 SSH 配置修改、禁止动态 TCP/UDP 端口转发、禁止 Rosetta/binfmt/Kubernetes。独立 `HOME`、`COLIMA_HOME`、`LIMA_HOME`、`DOCKER_CONFIG`、缓存和临时目录位于执行器根目录；只传递明确环境变量，不继承 API key、SSH agent 或 Docker context。Lima 在干净环境下仍会发现 macOS 系统代理，因此 VM 配置与启动参数额外把八个大小写代理变量明确设为空，禁止其自动传播。控制器使用明确的专用 Unix socket；该 socket 不进入任务容器。

安装下载与 VM 拉镜像需要外网访问，Colima 的系统初始化也可能访问发行版软件源；这不等于任务有网络。每个合成任务固定 `--network none`、非 root、只读根文件系统、禁 capabilities、`no-new-privileges`、不挂主机目录、不发布端口。任务限制为 1 CPU、512 MiB 内存且无额外 swap、128 PID、32 MiB `/work` 和 384 MiB `/tmp` tmpfs（`/tmp` 显式 `exec` 才能运行已编译测试程序，仍保留 `nosuid,nodev`），Docker 日志关闭，由主机收集有界输出。临时源码通过标准输入 tar 进入容器，Go `GOPROXY=off`、`GOSUMDB=off`、`GOTOOLCHAIN=local`、`-mod=readonly`。没有预置的依赖应明确失败；不能静默联网下载。

`runner-canary.py` 仅接受专用执行器路径，不接受命令、源码或模型输入。源码全部为仓库内固定合成样例；主机不编译或执行它们。检查非 root、capabilities、禁止主机秘密/认证/socket、只有 loopback、实际 TCP/DNS/IPv6 连接失败、cgroup 限额、只读根和 tmpfs 容量、离线缺依赖、错误样例→手写修复→测试通过、超时子进程和输出上限后的强制删除。证据写入私有 `evidence/canary.json`。手写修复不等于已完成模型生成补丁闭环；本次记录还实际观察到 OOM 杀进程、PID 耗尽和 CPU 节流计数增加；结论仅适用于固定合成 profile，不代表任意仓库或连续健康。

守护进程的受限集成现已要求明确的固定仓库提交与文件集合、固定测试配置、任务归属与恢复扫描及受限输出。自动应用原仓库仍未实现，需要后续独立授权机制。新的目录本身不是沙箱；只有实际验证的 VM/容器边界可支持隔离声明。任务容器共享该专用 VM 内核，不能宣称抵御未知内核/虚拟化逃逸。

## 官方来源

- [Colima v0.10.3 发布及摘要](https://github.com/abiosoft/colima/releases/tag/v0.10.3)、[固定默认配置](https://github.com/abiosoft/colima/blob/v0.10.3/embedded/defaults/colima.yaml)、[固定 VM 镜像摘要](https://github.com/abiosoft/colima/blob/v0.10.3/embedded/images/images.txt)
- [Lima v2.2.1](https://github.com/lima-vm/lima/releases/tag/v2.2.1)、[Lima 挂载语义](https://lima-vm.io/docs/config/mount/)
- [Docker 官方 CLI 目录](https://download.docker.com/mac/static/stable/aarch64/)、[无网络驱动](https://docs.docker.com/engine/network/drivers/none/)、[资源约束](https://docs.docker.com/engine/containers/resource_constraints/)、[容器命令](https://docs.docker.com/reference/cli/docker/container/run/)
- [Go 镜像固定构建来源](https://github.com/docker-library/golang/tree/650cf2f338d22da87df8c773cfc88afa26699502/1.26/bookworm)

- [Colima 固定版本启动参数](https://github.com/abiosoft/colima/blob/v0.10.3/cmd/start.go)
