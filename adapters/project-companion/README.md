# 原生有界项目导出器（合成验证切片）

[English](README.en.md)

`APExporter` 是可复用的 Objective-C / Foundation 只读导出器。默认 fixture 模式的 AppKit app **只允许构建脚本生成的合成目录**，用于验证沙箱、只读书签及文件类型边界；没有 daemon 通道、网络权限、模型调用、Git 命令、登录项或真实项目接入。不能把构建或单元测试成功当作 OS 权限验收成功。

## 构建与测试

在 macOS Command Line Tools 环境，从仓库根目录运行：

```sh
deploy/agent/build-project-companion.sh --output /private/tmp/atrium-project-fixture-new
```

输出目录必须不存在。脚本运行原生合成测试，交叉核验规范摘要，生成私有 fixture、app 与构建收据，最后执行 `codesign --sign -` 和严格签名校验。不会启动 app 或修改系统设置；不使用签名证书或私钥。Objective-C 避免当前本机 Swift 工具链模块冲突，不需要第三方依赖。仅使用本地 ad-hoc 签名，**没有稳定升级身份保证**。

手动打开收据中的 app，选择同一输出目录下的 `Fixtures/Selected`。其他选择一律拒绝。完成后应看到：

- `SCOPE_STARTED`、`BOUNDED_EXPORT_HASH_PASS`
- `WRITE_DENIED_PASS`、`SIBLING_READ_DENIED_PASS`
- `SYMLINK_DENIED_PASS`、`FIFO_DENIED_PASS`

退出并经 LaunchServices 重开，核对 `restored_launch` 下的同一组结果。写探针只尝试 `O_WRONLY` 打开，绝不写入或截断。状态与合成导出文件保存在 app 私有容器的 `Application Support/AtriumFixtureExporter`，文件权限 0600；书签不交给其他进程。“Forget bookmark” 仅删除本地书签，保留历史导出，不声称完成 daemon 撤销。app 单次串行工作期间保持退出按钮可用。

此版本的 OS 实测状态以单独验收证据为准。未验收真实项目、后台 daemon 启动、登录/机器重启、崩溃恢复、升级回滚或远端交付。

## 纯导出接口

`Sources/APExporter.h` 提供：

```objc
APSelection *APCreateSelection(NSArray<NSString *> *paths, NSError **error);
NSDictionary *APExportDirectory(NSURL *root, APSelection *selection,
    NSTimeInterval timeoutSeconds, BOOL (^cancelled)(void), NSError **error);
```

调用方必须已合法持有 `root` 的 OS scope；导出器不授予权限。`root` 是受信调用方选定的根目录，后续路径全部相对该根的 descriptor 逐级打开。`APSelection` 拷贝并排序名单，没有默认文件。

固定限制：1–8 文件、每文件 8192 字节、总原始文本 32768 字节、完整 JSON 响应 65536 字节。路径最长 256 ASCII 字节、最多 8 层，每组件最长 128 字节，匹配 `[A-Za-z0-9][A-Za-z0-9._-]*`。不接收空白、Unicode 文件名、隐藏组件、绝对路径、`.`/`..`、重复项、大小写冲突或文件/目录前缀冲突。保守敏感规则拒绝含 `secret`、`credential`、`password`、`token`、私钥名称等组件，以及 `.pem`、`.key`、`.p12`、`.pfx`、`.keystore`、`.sqlite`、`.sqlite3`、`.db`、`.mobileprovision` 后缀；它不是内容敏感性分类器，可能拒绝无害名称，获准名称仍须由用户明确选择。

每层 `openat` 使用 `O_NOFOLLOW`；拒绝软链接、硬链接、跨设备子树、FIFO、socket、设备与目录作为文件，并核对实际大小写。前后核对 inode/device、类型、size、mtime、ctime，再复核全部已读文件与父路径绑定。根目录或路径替换、读中变化、缺失文件和超限均整批失败，不返回部分内容。仅接收无 NUL 的有效 UTF-8，空文件可用；CRLF、无末尾换行及 BOM 按原字节保留。

15 秒是**协作检查期限**：打开/读取前后检查单调时钟与取消回调，无法强制中断单次内核系统调用。外部 broker 必须独立拒绝过期或迟到响应。导出表示有观察时间范围的逐文件工作树读取，不是跨文件原子快照或 Git commit 证明。

成功对象固定为 `{schema:1,profile:"selected-text-v1",selection_digest,observed_at,completed_at,files:[{path,bytes,sha256,text}],coverage_complete:true}`。SHA-256 对应 `text` 的精确 UTF-8 字节。错误通过 `APErrorCode` 返回固定 code，不包含根路径、文件正文或原始 OS 错误。当前 code：`project_input_invalid`、`project_access_unavailable`、`project_path_unsafe`、`project_changed_during_read`、`project_output_limit`、`project_invalid_utf8`、`project_request_cancelled`、`project_deadline_exceeded`。

## 跨语言名单摘要

摘要输入为 UTF-8 JSON：所有对象键字典序、无空白、不转义 `/`、排序后的 ASCII 路径；固定对象含 `schema:1`、`profile:"selected-text-v1"`、`paths`、`limits`，限制键为 `max_files:8`、`max_file_bytes:8192`、`max_total_bytes:32768`、`max_response_bytes:65536`。SHA-256 使用小写十六进制。共享规范字节与摘要位于 [selection-golden.json](Tests/selection-golden.json)。请求方不得借摘要或请求参数扩大 app 已同意的名单；项目、grant generation、request/run 身份由 client 协议单独封装。


## 历史 OS 验证

2026-11-07，主协调者通过原生 UI 验证 v1 合成 app：首次明确选择目录和退出重开后的 `restored_launch` 均得到上述六项 PASS，2 个文件完整导出，最后退出已确认。fixture 不含 BOM；v2 的 BOM 原值回归及同样六项 OS 复核随后通过；初始旧 v1 书签在 v2 被预期拒绝，重新明确选择 v2 合成目录后恢复。证据中的每个 hash 只对应其测试构建，不代表后来新增的 client 或真实项目/后台服务。[脱敏证据](../../docs/agent/evidence/project-exporter-fixture-2026-11-07.json) 固定 v1/v2 二进制、导出器及 entitlement 摘要，不包含路径或正文。


## 独立项目 client（合成 OS→TLS daemon 闭环已验收）

```sh
deploy/agent/build-project-companion.sh --mode client --output /private/tmp/atrium-project-client-new
```

生成 `Atrium Project Companion.app`，身份 `com.atrium.project-companion`；默认不启动、不安装、不注册登录项。该模式使用同一导出器，增加 `network.client` entitlement 和显式原生配对文件导入。原生层只向导入文件固定的 `https://127.0.0.1:PORT` 发送四种专用 POST，禁 DNS、代理、重定向、cookie、凭据提示和其他 URL；entitlement 本身并不限制目的地。

先导入安装器生成的 0600 配对文件，再由用户选一个项目目录；选择器展示不可扩大的相对文件名单。配对对象仅含 `schema:1,endpoint,server_cert_sha256,companion_id,project_id,token,paths,selection_digest,grant_generation,sequence`。token 必须是专用项目 token，绝不是 dashboard token；不进入 CLI、环境变量或日志。严格解析拒绝重复/未知/缺失字段、null、整数类型混淆和不匹配的名单摘要。

状态和只读 bookmark 保存在 app 私有容器 `Application Support/AtriumProjectCompanion/{state.json,bookmark.bin}`（目录0700、文件0600）；状态包含凭据与待重放 grant，不得收录到调试证据。grant 的 sequence 在发送前落盘；结果未知时重放完全相同的 grant。已确认 generation、sequence 与本地期望状态分开显示。客户端每 2 秒至多一个 tick、每 10 秒 renew；服务端连接有效期为 30 秒。暂停/撤销先停止本地读取；撤销删除本地 bookmark，收到服务端 ack 才显示 daemon 撤销确认。关闭或隐藏窗口不会退出，Exit 会退出；当前不提供登录项或崩溃自动拉起保证。

导出的请求身份、grant generation、摘要和期限必须精确匹配；scope 恢复检查 bookmark stale 与根目录身份，所有路径平衡结束 OS scope。变化/取消/超时不提交成功；daemon 仍负责独立租约与期限校验。原生单元、私有 IO、持久未知 grant 重放和真实合成 loopback 负测已通过；单元测试与真实 app→daemon OS 集成证据分开记录，后者的范围如下。


旧 token 被轮换或服务配置变化后，旧 grant 可能永远得到 401/409，无法确认远端撤销。此时“Forget local pairing”通过显式本地确认停止读取，原子保存不含凭据的 tombstone，并清除 bookmark；它**不声称 daemon 已撤销**，旧连接依赖服务端最后一次心跳后的 30 秒有效期或运营者撤销。新导入必须重新选择目录。合成测试验证了未知 grant 重启重放、401 后恢复及迟到旧 ack 不会恢复已忘记的配对。


## 固定 TLS 服务端身份

配对要求 `server_cert_sha256` 为 leaf 证书 DER 的 64 位小写 SHA-256，endpoint 只能是固定 `https://127.0.0.1:PORT`。最低 TLS 1.3。URLSession 在发送 HTTP bearer 或正文前验证证书摘要、当前有效期、真正的 IP SAN `127.0.0.1`（DNS 字面量和仅 CN 不接受）。随后用独立的 Apple Security SSL IP policy，只把已匹配的 leaf 设为 anchor，关闭网络证书获取并执行 trust evaluation；不使用 trust exceptions、不修改系统 keychain。

实现依据 Apple [SecTrustEvaluateWithError](https://developer.apple.com/documentation/security/sectrustevaluatewitherror(_:_:))、[SecTrustSetPolicies](https://developer.apple.com/documentation/security/sectrustsetpolicies(_:_:)) 和 [SecCertificateCopyValues](https://developer.apple.com/documentation/security/seccertificatecopyvalues(_:_:_:))。证书字段使用非 localized label；不识别的表示一律拒绝。pin 是导入文件携带的信任根，配对文件应由受信本地安装器产生；证书更新必须显式重新配对，没有静默降级到 HTTP 或自动接受新证书。

真实合成 TLS 测试验证有效证书成功，错误 pin、错误 IP、DNS 字面量、仅 CN、过期/未来证书均失败且 HTTP 请求计数为 0；同进程前次成功不能绕过下一次错误 pin。代理与重定向 sink 请求也为 0。运行 `Tests/client_transport_test.py --binary <compiled-client-transport-test>`；测试只需 Python 标准库、OpenSSL 与编译好的原生 helper，生成临时合成证书，不使用真实凭据。构建脚本运行原生单元测试；TLS 集成测试单独运行。

旧 HTTP 或损坏的本地状态进入停读状态，不会自动迁移/导入或发请求。显式“Forget local pairing”可清除该状态；随后必须导入 TLS 配对并重新选择目录。固定 TLS 的真实 app→daemon OS 验收范围见下节；其他运行保证仍需分别验证。


## v3 原生 TLS 集成验收范围

2026-11-07，主协调者实际操作 AppKit 选择器，在临时私有 daemon 与明确选定的合成目录间完成 v3 验收：首次读取、daemon 重启后再次读取、Pause/Resume 后再次读取，共 3 个成功任务、3 次执行、0 次模型调用；逐文件 SHA-256 与 fixture 相符。Revoke 后旧 grant generation 请求得到 409。另完成 Exit、应用清单确认退出、重开后恢复 generation 5 / sequence 3 并重新续期；**此重开步骤只证明配对恢复与连接续期，没有额外的重开后文件读取**。最终 UI 确认撤销 generation 6 / sequence 4，再显式 Forget 并确认退出。

本次原生二进制 SHA-256 为 `b99eb4cd121035d4e7845a84e6be8210b3d147821f4088127fe221aa26b3b52a`。[脱敏集成证据](../../docs/agent/evidence/project-companion-live-2026-11-07.json) 区分构建、真实 OS 操作与测试结果；它不自动覆盖随后变更的 daemon 代码。上述过程仅使用合成资料，不包含真实项目授权、生产安装、持续隐藏运行、睡眠/唤醒、登录启动、崩溃拉起或稳定签名升级验收。
