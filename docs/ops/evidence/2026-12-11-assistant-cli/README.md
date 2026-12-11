# Atrium CLI 本机验收

[English](README.en.md) · [CLI 指南与 Muse 使用卡](../../assistant-cli.md)

2026-12-11 在 Mac mini 上，用隔离 Core 和真实 CLI 二进制执行合成验收。`--all-surfaces` 共执行 25 次 CLI 调用，覆盖动态读数、成员定位、喂养列表与日汇总、成员档案的搜索与证据，以及设备动作的请求、预览、审批和状态查询。模拟 Home Assistant 在批准前接到 0 次控制请求，批准后接到 1 次，目标回读匹配，重放未增加控制调用。

另启独立 Core，以原有 Home Assistant 读取凭据读取真实状态。13 项读数全部可用，卧室两项默认正确，客厅空气温度和鱼缸水温分开。查询返回 Core 请求编号，撤销隔离身份后下一次查询失败。该实例使用独立数据库，控制关闭。

已登录的 Muse 15.1 在测试旁聊收到 CLI 帮助与合成水温两次请求。第二次回复称 Mac 电脑操作会跳过 Terminal。合成 Core 的认证读取计数在测试前后均为 6，来自测试程序自身。桌面未成功调用，手机新对话和锁屏未验证。生产 Core 未切换。

合成复现方式、权限与使用卡见 [CLI 指南](../../assistant-cli.md)。

## Muse Custom Connector 测试

Mac mini 上的独立 MCP 适配器只提供合成鱼缸水温。环回测试返回 `31.927 °C`，请求 `req_231d8fa86f4d5eb4` 与隔离 Core 日志中的 `integration.request`、`iot.read` 和 HTTP 200 匹配。

另一次测试建立了临时 HTTPS 隧道。公网认证复验在发送测试凭据前被自动审批拦截，认证读数计数前后均为 6，来自该实例的自测。隧道和合成 Core 已关闭，适配器的临时凭据已移除。Muse 配置和手机新旁聊调用尚未验证。复现见 [合成验证程序](../../../../scripts/fixtures/muse-readings/README.md)。

## Muse 局域网 REST 探测

在 Mac mini 的局域网地址上启动临时 HTTP 服务，提供 OpenAPI 描述和一项合成鱼缸水温查询。服务通过独立只读身份调用隔离 Core。Mac mini 自测返回 `31.927 °C`，回执匹配 Core 中的 `iot.read` 和 HTTP 200。

Muse 15.1 报告其出口代理无法直连私有地址，错误为 `curl (52) Empty reply from server`。隔离 Core 的认证读取计数保持为 7，全部来自自测。本轮仅验证了普通 Custom Connector 的局域网 HTTP 路径。手机新旁聊与私有 HTTPS 路径未测。临时服务已关闭，没有启用公网入口或加入 Tailscale，也没有开放真实家庭数据或设备控制。
