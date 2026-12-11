# 合成 readings CLI 验证 / Synthetic readings CLI verification

此工具只创建独立临时 Core、TLS Home Assistant 模拟源和 `iot.read` 身份，不使用生产配置、不设置全局 assistant profile、默认不配置控制，始终不配置模型。所有状态保留在输出中的独立临时目录；父目录为 `0700`，凭据及 profile 为 `0600`。

```sh
go build -o /private/tmp/atrium-synthetic-cli ./cmd/atrium
go run ./scripts/fixtures/muse-readings --atrium /private/tmp/atrium-synthetic-cli
```

它通过实际 CLI 初始化 Core、签发身份、检索目录和读取缓存，并验证真实 WebSocket 事件使气温从 `27.431` 变为 `28.619`。还验证湿度 `0`、电源 `false`、水温 `31.927`，以及房间气温筛选不返回水温。Home Assistant 没有提供采样时刻，所以 `sampled_at` 必须为 `null`；源更新时间和确认时间分别保留。

需要在安全桌面测试中调用时，增加 `--hold 30m`（上限一小时），等待 `state: ready`，把输出的绝对 `profile` 路径明确传给 CLI：

```sh
/private/tmp/atrium-synthetic-cli readings list --profile /temporary-fixture/assistant.yaml --room 'Fixture bedroom' --metric air_temperature
/private/tmp/atrium-synthetic-cli readings get synthetic-climate.temperature --profile /temporary-fixture/assistant.yaml
```

第二段路径是占位符，必须使用本次运行输出。程序不操作 UI。到期或 Ctrl-C 后关闭模拟源和 Core 子进程，保留临时文件供核验。`self_test_trace_baseline` 是桌面测试前认证读请求数；最终 `authenticated_read_trace_count` 可对比新增请求，不代表用户或模型正确理解了结果。详细日志仅在私有目录。此工具不安装服务、登录项或默认配置。

完整 CLI 闭环可增加 `--all-surfaces`：在 Core 离线初始化后用实际 repository 写入合成成员、两条喂养记录和档案投影；启动后通过另一份独立 profile 验证 `members list`、`feedings list/summary`、`archives search/evidence`、`actions list/run/status` 以及管理员 `iot-actions show/approve`。两笔奶量 `80.1` 和 `20.2` 汇总为 `100.3 ml`，仅代表记录量。动作只针对 TLS 模拟源；使用另一份独立控制凭据，审批前 0 次服务调用，审批后 1 次，重复请求与审批不重发。输出给 Muse 的 `profile` 和 `permissions` 仍仅为 `iot.read`，程序另行验证它不能调用成员或动作接口。

```sh
go run ./scripts/fixtures/muse-readings --atrium /private/tmp/atrium-synthetic-cli --all-surfaces
```

## English

This fixture creates an isolated temporary Core, a TLS Home Assistant simulator and a readings-only integration identity. It uses no production configuration, changes no default assistant profile, and configures no controls by default and never configures models. The parent directory is `0700`; credentials and the explicit profile are `0600`.

Use the first command block above to build the real CLI and run the fixture. It invokes the actual CLI to initialize Core, issue credentials, discover readings and read observations. A real WebSocket event changes air temperature from `27.431` to `28.619`. It also checks humidity `0`, power `false`, separate water temperature `31.927`, and that an air-temperature filter does not substitute water temperature. Since the simulator supplies no measurement time, `sampled_at` must remain `null`; source update and confirmation clocks remain independent.

For a supervised desktop test, add `--hold 30m` (maximum one hour), wait for `state: ready`, and explicitly pass the returned absolute `profile` path to each CLI command. The second command block uses a placeholder path; replace it with this run's output. The fixture performs no UI automation. Expiry or Ctrl-C shuts down the simulator and Core child while preserving private temporary files for review.

`self_test_trace_baseline` counts authenticated read requests before desktop testing. The final `authenticated_read_trace_count` can establish additional requests, but does not prove that a user or model interpreted the output correctly. Detailed logs remain private. Nothing installs a service, login item, or default configuration.

Add `--all-surfaces` for the complete CLI check. After initialization, while Core is still offline, the fixture uses the actual repositories to seed synthetic members, two feeding records and archive projections. A separate profile then verifies `members list`, `feedings list/summary`, `archives search/evidence`, `actions list/run/status`, and administrator `iot-actions show/approve`. Recorded milk amounts `80.1` and `20.2` total `100.3 ml`; this does not verify actual intake. Actions target only the TLS simulator, using a separate control credential: zero service requests before approval, one after approval, and no additional request on either replay. The reported Muse `profile` and `permissions` remain strictly `iot.read`; the fixture also verifies that this profile cannot access members or actions.
