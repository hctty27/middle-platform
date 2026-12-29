# 压测与全接口覆盖（k6）

本目录包含两套互相隔离的 k6 测试脚本：**GitHub Runner 本地压测**（默认与 PR / 手动工作流配套）和 **独立 Windows 压测**（面向隔离测试环境手动升压）。两套脚本均不触碰生产地址、密钥与数据，也不进入发布包。

## 1. GitHub Runner 本地压测

所有服务、临时 MySQL、Nginx、Supervisor、签名 Mock 与 k6 运行在同一 GitHub 托管 Ubuntu Runner（目标固定 `127.0.0.1`），通过 **Actions → Runner Load Test → Run workflow** 手动触发；PR 默认仅运行 `compact/cluster` 的 `smoke` 与 `compact traffic-quick`。

### 常用 Profile

| Profile | 用途 |
| --- | --- |
| `api-coverage` | 验证全部已注册 HTTP 路由的合约与业务断言（`test_api_coverage.py` 强制与 Go 路由保持同步） |
| `endpoint-qps` | 逐接口固定 QPS 阶梯探索（支持 `group=quick\|read\|write\|all`、`tiers=basic\|high`、指定单个 `endpoint`） |
| `smoke` / `traffic-quick` | PR 快速回归（基础业务流 + 配置/核验/上报 1:1:2 延迟与故障恢复） |
| `baseline` / `stress` | 中高并发阶梯压测（失败停止升档） |
| `traffic` / `traffic-multi` | 配置:核验:上报 = 1:1:2 真实高频混压与多游戏多渠道对照（支持 `-tags loadtest` 采样） |
| `capacity` | 热点接口对比 Nginx 与直连吞吐，附带 CPU/Heap/Mutex/Block profile |
| `soak` / `soak2h` | 30 分钟 / 2 小时稳定性长测（50 iter/s，`mixed` 场景） |

- **拓扑参数**：`compact`（2/1/1）或 `cluster`（2/4/6），每实例 `GOMEMLIMIT=128MiB`。
- **参考门槛**（非线上 SLA）：常规档位 P95 < 500ms、P99 < 1500ms、HTTP 与业务失败率 < 1%；Runner 同机竞争 CPU，且无公网 TLS，高档位结果仅作趋势参照。

## 2. 独立 Windows 压测（手动）

仅允许指向**自有、隔离且已替换 Mock 回调的测试 HTTPS 入口**（固定 `test` 环境，不发订单、支付和管理请求，但会向配置的核验/上报地址发请求，请提前确认未指向真实发行平台）。

1. 在仓库**外部**准备 256 个测试渠道的 JSON 数组（严禁提交仓库或上传 Artifact），每项包含 `appId`、`gameSecret`、`zoneKey`（测试渠道需开启 `event_report` 并配置 `eventReportChannel: "fangzhou"`）。
2. 安装与 CI 一致的 k6（如 `1.0.0`），在仓库根目录执行逐档升压脚本（400 → 1000 → 2000 → 3000 → 5000 QPS，任一档失败立即停止；加 `-Allow10000` 才额外执行 10000 档）：

```powershell
.\tests\load\run-independent.ps1 `
  -BaseUrl 'https://YOUR-ISOLATED-TEST-HOST' `
  -FixtureFile 'C:\load-private\fixtures.json' `
  -Confirm 'AUTHORIZED-ISOLATED-TEST'
```

如需单独运行某一档位，可通过环境变量 `LOAD_CONFIRM`、`LOAD_BASE_URL`、`LOAD_FIXTURES`、`LOAD_TOTAL_QPS`、`LOAD_SECONDS` 直接调用 `k6 run .\tests\load\independent.js`。报告输出至系统临时目录，测完及时清理。
