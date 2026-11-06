# 隔离研发执行器

[English](isolated-runner.en.md)

当前阶段：已安装并启动专用 VM，固定 Go 镜像已导入并验证，八项真实合成验收和二十项本地单测全部通过。见[脱敏证据](isolated-runner-evidence.json)。它尚未接入 daemon 的任务执行器，也不是通用 L5 能力。现有 `development.propose` 仍交付静态检查的候选补丁，不能因此标记生成代码已经通过测试。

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

父目录必须存在。根目录由脚本以 `0700` 创建；已有目录必须有该执行器的归属标记，否则拒绝覆盖。父目录通过不跟随链接的目录文件描述符打开，已有输出目标必须为普通文件。元数据与归档采用私有原子写入，合成主机秘密文件采用随机名称独占创建。Loader 与 canary 在网络或 VM 操作前核验根目录所有者与权限、普通归属标记、与仓库一致的依赖锁及安装文件哈希。这些检查防止误配置或预置链接目标，不声称能对抗已经控制同一主机账户的攻击者。`install` 不启动 VM；`start` 不自动运行任务；`pull` 单独下载固定 Go 镜像。脚本不安装开机启动、不删除其他 Docker 实例。不要将这些操作员命令暴露为模型可调用的任意 shell。

[runner-lock.json](../../deploy/agent/runner-lock.json) 固定 Colima 0.10.3、Lima 2.2.1、Docker CLI 29.9.3、Ubuntu 24.04 Colima-core 0.10.4 镜像 SHA512 和 Go 1.26.10-bookworm 的 Linux arm64 manifest digest。Colima/Lima 的摘要来自官方发布资产；Docker CLI 的 SHA256 是从官方 HTTPS 首次下载后记录的固定值，没有声称存在独立签名或上游校验清单。Go image digest 是官方 registry 返回并独立计算核对的 manifest 身份。安装时会重新校验下载，记录 `bin`、`share` 与配置的文件哈希；后续命令在执行前校验。Colima 正常启动会重写自身配置，成功后记录新的可信配置哈希。此记录不是防御已控制同一用户账户的攻击者的签名机制。

Lima 压缩包只有一个明确的文档便利链接 `share/doc/lima/templates → ../../lima/templates` 被跳过，其真实模板仍安装在 `share/lima/templates`；其他链接、设备和越界归档条目全部拒绝。安装目录包含上游随包提供的许可材料；Colima 为 MIT、Lima/Docker CLI 为 Apache-2.0，Go 为 BSD-3-Clause，Ubuntu/Debian 镜像各软件包按各自许可分发。不要把整个镜像误称为单一 MIT 许可。


当前固定 VM 镜像的 `/etc/resolv.conf` 指向不存在的 `systemd-resolved` 文件。引导现在明确使用控制平面 DNS `1.1.1.1`，仅在该文件缺失时修复。真实 VM 的 registry TLS 在本机仍超时；已成功执行的备用路径为：

```sh
python3 deploy/agent/runner-fetch-image.py --root /absolute/private/agent-runner
```

该固定用途下载器在主机匿名获取已锁定的官方 Go manifest/config/layers，逐项核对 SHA256 与大小，不解压层文件；生成 OCI archive 后通过专用 Docker socket 导入，要求 `RepoDigests` 与原锁定摘要相符。它不会恢复 VM 的主机代理，也不会给任务容器联网。实际下载为 287,339,888 字节，缓存仅保存在私有根目录；限制最多 32 层、单 blob 512 MiB、总计 2 GiB。Registry 重定向必须保持 HTTPS，且不会继续携带匿名授权头。

## 边界

专用 VZ VM 为 2 vCPU、4 GiB 内存、4 GiB 根盘加 8 GiB 数据盘（总虚拟容量 12 GiB；下载缓存、日志、稀疏盘实际占用另外统计）。`mounts: null`、禁止 SSH agent、禁止个人 SSH 配置修改、禁止动态 TCP/UDP 端口转发、禁止 Rosetta/binfmt/Kubernetes。独立 `HOME`、`COLIMA_HOME`、`LIMA_HOME`、`DOCKER_CONFIG`、缓存和临时目录位于执行器根目录；只传递明确环境变量，不继承 API key、SSH agent 或 Docker context。Lima 在干净环境下仍会发现 macOS 系统代理，因此 VM 配置与启动参数额外把八个大小写代理变量明确设为空，禁止其自动传播。控制器使用明确的专用 Unix socket；该 socket 不进入任务容器。

安装下载与 VM 拉镜像需要外网访问，Colima 的系统初始化也可能访问发行版软件源；这不等于任务有网络。每个合成任务固定 `--network none`、非 root、只读根文件系统、禁 capabilities、`no-new-privileges`、不挂主机目录、不发布端口。任务限制为 1 CPU、512 MiB 内存且无额外 swap、128 PID、32 MiB `/work` 和 384 MiB `/tmp` tmpfs（`/tmp` 显式 `exec` 才能运行已编译测试程序，仍保留 `nosuid,nodev`），Docker 日志关闭，由主机收集有界输出。临时源码通过标准输入 tar 进入容器，Go `GOPROXY=off`、`GOSUMDB=off`、`GOTOOLCHAIN=local`、`-mod=readonly`。没有预置的依赖应明确失败；不能静默联网下载。

`runner-canary.py` 仅接受专用执行器路径，不接受命令、源码或模型输入。源码全部为仓库内固定合成样例；主机不编译或执行它们。检查非 root、capabilities、禁止主机秘密/认证/socket、只有 loopback、实际 TCP/DNS/IPv6 连接失败、cgroup 限额、只读根和 tmpfs 容量、离线缺依赖、错误样例→手写修复→测试通过、超时子进程和输出上限后的强制删除。证据写入私有 `evidence/canary.json`。手写修复不等于已完成模型生成补丁闭环；本次记录还实际观察到 OOM 杀进程、PID 耗尽和 CPU 节流计数增加；结论仅适用于固定合成 profile，不代表任意仓库或连续健康。

生产接入还需明确授权的固定仓库提交与文件集合、测试 profile、任务所有权和恢复扫描、有界输出与文件导出、原仓库应用的独立 Outbox。新的目录本身不是沙箱；只有实际验证的 VM/容器边界可支持隔离声明。任务容器共享该专用 VM 内核，不能宣称抵御未知内核/虚拟化逃逸。

## 官方来源

- [Colima v0.10.3 发布及摘要](https://github.com/abiosoft/colima/releases/tag/v0.10.3)、[固定默认配置](https://github.com/abiosoft/colima/blob/v0.10.3/embedded/defaults/colima.yaml)、[固定 VM 镜像摘要](https://github.com/abiosoft/colima/blob/v0.10.3/embedded/images/images.txt)
- [Lima v2.2.1](https://github.com/lima-vm/lima/releases/tag/v2.2.1)、[Lima 挂载语义](https://lima-vm.io/docs/config/mount/)
- [Docker 官方 CLI 目录](https://download.docker.com/mac/static/stable/aarch64/)、[无网络驱动](https://docs.docker.com/engine/network/drivers/none/)、[资源约束](https://docs.docker.com/engine/containers/resource_constraints/)、[容器命令](https://docs.docker.com/reference/cli/docker/container/run/)
- [Go 镜像固定构建来源](https://github.com/docker-library/golang/tree/650cf2f338d22da87df8c773cfc88afa26699502/1.26/bookworm)
