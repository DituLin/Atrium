# 通过原生助手读取选定项目文件

中文 | [English](project-access.en.md)

当前分支已实现 `project.snapshot` L1：本机原生助手持有只读目录授权，按操作员登记的文件名单导出，Agent 核验字节、SHA-256、任务租约与授权代次后保存私有成果。它是有时间范围的工作树观察，不是 Git 固定提交或跨文件原子快照；不会执行项目代码、改写项目或调用外部模型。生产 `c15ff64` 尚不包含此功能；实际原生联调与部署结果以[验收记录](acceptance.md)为准。

## 范围与授权

首版只登记一个项目，选择 1–8 个明确普通文本文件；每文件最多 8 KiB，总正文最多 32 KiB。文件路径、敏感名称、符号链接、硬链接、FIFO、UTF-8 和一致性检查见[原生导出器说明](../../adapters/project-companion/README.md)。名单没有默认值；目录选择、文件名单同意、本地读取、向外部模型披露分别处理。

原生助手保存目录书签；daemon 只保存项目 ID、名单摘要、配对身份及授权状态，不拿到根目录或书签。模型规划器不开放此任务类型。专用 256-bit token 仅能调用固定项目的 companion 通道，不能访问看板、创建通用任务或批准 Outbox。普通看板 token 也不能代替 companion token。companion 使用独立 `https://127.0.0.1:<port>` 通道，TLS 1.3，配对文件绑定服务端叶证书 DER 的 SHA-256；原生客户端在握手阶段核对证书、有效期与 IP，之后才发送专用凭据或内容。禁代理和重定向；普通 HTTP 看板不提供 companion 通道。

## 配置与配对

以下为合成配置片段，合并到已有私有 Agent 配置，路径须替换为本机绝对路径：

```json
{
  "project_listen": "127.0.0.1:8791",
  "project_sources": [{"id": "example-project", "paths": ["Makefile", "go.mod"]}],
  "project_companion_file": "/path/to/private/agent/project-peer.json"
}
```

`project-peer.json` 是独立的 0600 文件，父目录 0700，结构为 `{ "companion_id": "local-project-reader", "project_id": "example-project", "token": "<64 lowercase hex characters from 32 random bytes>" }`。该占位符不能直接使用；token 必须随机生成，且与 `dashboard.token` 不同。凭据、配对文件与书签不提交 Git，不放在模型输入、命令行参数或日志。项目 ID 使用 `[a-z][a-z0-9_-]{0,47}`。

`project_listen` 必须与看板 `listen` 不同。首次启动在私有状态目录的 `project-tls` 中创建独立 `server-cert.pem` 与 `server-key.pem`（0600），有效期 90 天。重启复用相同身份；证书过期、损坏或材料不完整时停止启动，不会静默换证。证书维修或轮换需要重新核对并导入配对文件。

先重新启动配置后的 daemon，再导出现有配对。导出工具只读查询私有 SQLite 账本中的现有绑定，不访问网络、不读取看板令牌、不创建身份、不修改授权、不重启服务。查询包含实时 WAL；WAL 模式缺少既有 WAL/SHM 文件时拒绝导出。SQLite 会在既有 SHM 中协调读取锁，并发 sidecar 变化会使结果被拒绝；这里保证业务数据库只读，不承诺文件系统元数据完全不变。配对导出本身不证明服务可连接，实际连接仍须通过固定证书与授权代次校验。所有输入文件与输出父目录必须私有，路径不得经过符号链接，输出不得存在：

```sh
python3 -I -B scripts/agent/project-pairing.py export \
  --config /path/to/private/agent/config.json \
  --output /path/to/private/new-project-pairing.json

deploy/agent/build-project-companion.sh --mode client \
  --output /path/to/new-project-companion-build
```

打开生成的 `Atrium Project Companion.app`，通过原生选择器导入配对文件，核对显示的项目与文件名单，再选择项目目录。只读 OS 授权由 app 保存；不要替换成全盘访问。配置发生变化后须重启 daemon 并重新导出、导入当前配对，核对新名单。

构建使用本机 Command Line Tools、Objective-C/Foundation/AppKit 和 ad-hoc 签名，不需要下载第三方运行库或读取签名私钥。尚无稳定升级签名保证；新构建、权限恢复与登录启动需要独立验收。当前 app 不注册登录项，退出后连接在最多 30 秒内过期。

## 运行与撤销

看板“工具能力”显示项目授权、连接有效期与代次。“读取已选文件”会填入当前代次的任务创建表单，确认创建后才排队。任务产物保存在 Agent 的私有目录，可通过鉴权看板下载；其中包含选定源码，不属于公开报告。

助手每次请求都绑定进程实例、随机请求 ID、任务、运行、项目、代次、名单摘要与期限。单项目最多一次在途观察，broker 最多等待 15 秒；原生文件操作只有协作式期限，无法强制中断卡住的单次内核读取。过期或迟到响应不能完成任务。离线时排队等待不消耗尝试次数，也不阻塞其他类型任务。

暂停和撤销在原生助手执行。界面区分“本地已停止”和“daemon 已确认”；服务离线时不会假称已完成远端确认。授权代次持久递增；领取、心跳及完成事务都核对当前授权。取消、撤销、范围变化、租约过期后的响应不能让旧任务成功。服务重启会清除连接有效期，必须由原生助手重新连接。撤销不会自动删除已经保存在本地的历史成果。

备份保留任务和授权历史，不复制专用凭据、TLS 身份或 app 书签；恢复配置默认没有项目范围。历史 `active` 记录不能替代新机的目录授权与连接验证。完整个人管家、自动理解项目、应用补丁与对外发布仍是其他能力，不能由一次文件读取验收推出。
