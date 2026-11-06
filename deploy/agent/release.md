# Agent 固定提交发布包

[English](release.en.md)

从干净的 Git 检出构建新目录；必须显式指定提交。未提交修改和未跟踪文件都会被拒绝，忽略的本地缓存不会进入发布包。脚本只通过 `git archive` 读取提交，临时目录构建 Go 服务，按提交中的 `package-lock.json` 执行 `npm ci --ignore-scripts --include=optional`。不会复制工作区的 `node_modules`。

```sh
sh deploy/agent/build-release.sh /absolute/releases/agent-COMMIT COMMIT
```

运行前需要 Git、tar、Python 3.9+、项目 `go.mod` 所要求的 Go、Node 22.19+ 和 npm，以及依赖下载网络或完整缓存。默认使用 PATH 的 Node；可以显式设置 `ATRIUM_RELEASE_NODE=/absolute/bin/node`，并用 `ATRIUM_RELEASE_NPM_CACHE=/absolute/cache/npm` 指定缓存。只支持当前 macOS/Linux 主机的架构，Go 禁用 CGO；不支持交叉编译。构建使用隔离 HOME，不读取用户 npm 配置。失败目录保留 `.atrium-agent-release-incomplete`，不可部署；排查后自行移除或改用新的输出目录。

输出包含 `bin/atrium-agent`、独立的 `adapters/agent/` 及其锁定依赖、公共配置示例、服务安装脚本、双语说明、`dependency-verification.json` 和 `manifest.json`。清单记录提交、适配器版本、依赖版本、构建工具版本、平台和文件 SHA-256（符号链接记录目标且必须位于包内）；不记录主机路径、环境变量、认证或配置。它不是数字签名，不能代替可信分发渠道。验证会实际加载 Pi SDK、Photon WASM、Pi TUI 当前平台原生模块、安全 SDK 和 Playwright；不会调用模型或打开浏览器。Linux 需具备原生模块所需的系统共享库。

如需固定提交构建 macOS PDF/归档解析器，在 Darwin arm64 上设置 `ATRIUM_RELEASE_NATIVE=1`；需要 Xcode Command Line Tools。产物位于 `tools/archive-parser/helper`，同目录包含 `lib/` 动态库及许可证，全部纳入清单。默认不构建该可选模块。任何提交中的符号链接都会在解包前被拒绝，避免读取包外文件。

运行时仍需外部 Node，Codex 备用适配器还需受支持的 Codex CLI；浏览器功能需安装并明确配置兼容 Chromium。这些程序和认证不会从主机复制。私有配置中的 `adapter_path`、`browser_adapter_path` 指向本发布目录，`node_path` 指向运行主机 Node。认证引用、数据目录和已审核的来源白名单在包外单独配置。服务不依赖源 worktree 路径；移动发布目录后更新私有配置的绝对路径。脚本不启动服务，配置完成后才按 [Agent 部署文档](../../docs/agent/README.md)运行或安装服务。

发布前检查：

```sh
python3 -m unittest discover -s deploy/agent -p 'test_release.py'
node deploy/agent/verify-dependencies.mjs adapters/agent
```

上述测试分别验证拒绝条件、复制边界及清单，以及当前安装的依赖；真实发布构建仍必须在提交后单独运行。完整集成测试、模型连通性和浏览器验证不由打包脚本代替。
