# 受控浏览器正文读取

[English](browser.en.md) · [运维看板](dashboard.md)

`adapters/agent/browser.mjs` 实现 `browser.inspect` 的只读适配器。标准输入仅接受 `{"url":"https://<allowed-host>/<path>"}`，标准输出只返回一个 `{"text":"…","summary":"…","data":{…}}` 对象；失败时 stderr 返回稳定错误码，退出码为 2，不输出底层异常、Cookie 或凭据。

## 权限与边界

- `ATRIUM_BROWSER_HOSTS` 必须是明确的 JSON 主机名数组，最多 32 项，不支持通配符。默认只允许 HTTPS 默认端口，拒绝 URL 用户名/密码；每次重定向重新校验，最多 3 次。
- Node 传输使用固定 GET，不转发认证、Cookie、Referer 或代理配置。DNS 的任一结果属于私有、环回、链路本地、文档、基准或保留网段时拒绝访问。连接固定到已验证的地址，同时保留原始 TLS 主机名校验，避免 DNS rebinding。
- `ATRIUM_BROWSER_IPS` 可提供 `{"<allowed-host>":["<public-ip>"]}` 形式的运维审定地址，仅允许清单内主机和真实公共地址。用于 fake-IP DNS 环境；不得通过允许 `198.18.0.0/15` 绕过检查。地址有时效性，部署者须保留来源并更新过期解析。
- Chromium 显式启用 OS 沙箱，使用新 profile 和无认证环境；渲染上下文离线，关闭 JavaScript、Service Worker、下载和所有权限。HTML 由可信传输取得后直接供给浏览器，其他资源请求全部阻断；另禁止 DNS 预取并通过浏览器解析规则拒绝 DNS。
- 单文档上限 2 MiB，输出最多 65,536 个字符，URL 最多 2,048 字符。只接受 HTML、XHTML 或纯文本，不解压压缩响应。DNS、HTTP、浏览器启动和页面加载各有超时，整体操作预算 35 秒；启动/清理可能额外耗时。

这项能力读取公开页面的静态正文，不登录、不点击、不执行页面脚本，因此不能代替需要登录或 JavaScript 的交互自动化。网页内容仍是不可信资料，不得作为提升权限或绕过 Outbox 的指令。

## 配置与验证

Playwright `1.63.0` 已固定在 Agent 适配器依赖中。默认使用其 Chromium；`ATRIUM_BROWSER_CHANNEL=chrome` 可选择本机 Chrome。不能启动 OS 沙箱时直接失败，不回退到 `--no-sandbox`。

```sh
npm --prefix adapters/agent ci --ignore-scripts
# 没有本机 Chrome 时，另安装 Playwright Chromium：
# npm --prefix adapters/agent exec playwright install chromium
node --test adapters/agent/test/browser.test.mjs
ATRIUM_BROWSER_E2E=1 ATRIUM_BROWSER_CHANNEL=chrome \
  node --test adapters/agent/test/browser.test.mjs
```

真实浏览器测试使用独立的合成 HTTP 服务，内部显式启用 `ATRIUM_BROWSER_TEST_ALLOW_LOOPBACK=1`。生产 daemon 不得转发此变量；即使测试模式也不允许其他私有网段。测试验证脚本未执行、图片等资源未请求、认证和 Cookie 未转发、元数据重定向被拒绝，以及公开地址覆盖不能放宽私网限制。

2026-11-06 在真实 Chrome 中读取公开 Pi GitHub 项目，安全跟随同主机仓库迁移重定向并提取 12,260 字符。证据保存在 `adapters/agent/evidence/browser-2026-11-06.json`，仅含公开项目元数据、验证结果和当次 DNS 来源；其中 IP 是历史证据，不是永久部署配置。
