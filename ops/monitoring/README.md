# 事件可靠性与系统监控上线手册

本目录是手工部署模板。先在测试环境执行，避免把测试消息、机器人或临时密钥放进正式环境。默认不启用 WAL，不对外开放指标采集。数据库脚本、监控组件和生产配置都不会由应用自动发布。

## Linux 监控机快速部署

业务进程继续由 Supervisor 管理。监控机使用 Docker Engine 与 Docker Compose V2，在 Linux host 网络运行。Prometheus、Alertmanager、飞书接收器分别只监听本机 9090、9093、9097。先确认端口空闲，不要同时启动原生版。Prometheus 和 Alertmanager 数据使用独立命名卷，默认保留 15 天，Prometheus 数据块上限 15GB，另给 WAL、临时文件和日志留空间。

### 首次启动

将 `ops/monitoring/` 下的所有文件（含隐藏文件）复制到监控机的 `/data/monitoring/`，确保 Compose 文件路径为 `/data/monitoring/docker-compose.yml`。首次部署时执行以下命令。不要在已有 .env 的目录重新生成令牌。

```bash
cd /data/monitoring
docker compose version
umask 077
if [ ! -e .env ]; then
  sed "s/^MP_METRICS_TOKEN=.*/MP_METRICS_TOKEN=$(openssl rand -hex 32)/" .env.example > .env
fi
chmod 600 .env
vi .env
```

1. 在需要采集的 Go 进程环境中设置相同的 `MP_METRICS_TOKEN`。仅通过受限配置注入，避免打印到终端日志、提交到 Git 或传给前端。每台业务机按分组滚动更新，Supervisor 环境变量变化需要重新读取配置，普通 restart 不会自动加载新配置。
2. 同机部署时，`MP_LOCAL_PORTS` 只保留实际运行的端口。SDK Admin 设置 `MP_PROMETHEUS_URL=http://127.0.0.1:9090`。监控机完全独立时把 `MP_LOCAL_PORTS=` 留空，并按下一节填写远端目标。每个采集实例都要有独立的地址和端口。
3. 飞书可选。填写 `FEISHU_WEBHOOK` 和机器人启用签名时的 `FEISHU_SECRET`。地址留空时告警仍可在后台查看，Alertmanager 使用空接收器，不会实际发送。可选的本机 Node Exporter 按 .env.example 同时启用两个配置项，它使用宿主 PID 和只读根目录，默认关闭。

```bash
docker compose config -q
docker compose up -d
docker compose ps -a
curl -fsS http://127.0.0.1:9090/-/ready
curl -fsS http://127.0.0.1:9093/-/ready
curl -fsS http://127.0.0.1:9097/health
curl -fsSG http://127.0.0.1:9090/api/v1/query --data-urlencode 'query=up{job="middle-platform"}'
```

`configure` 为一次性配置生成任务，退出码 0 表示成功。正常运行的常驻服务应显示 healthy。等两个采集周期后逐项确认 up 为 1，再查看管理后台的系统监控。飞书健康检查仅检查本地进程，实际通知请用测试群验证。

### 方案 A：内网 HTTPS 直采（无需 Nginx 或 SSH）

下例用 10.0.0.11 代表业务机，10.0.0.12 代表同时运行 Prometheus 和 analytics-service 的业务机。将 IP 换成实际内网地址。原业务地址和进程数保持不变。未设置 MP_METRICS_IP 时沿用原采集模式。设置后业务端口关闭 /metrics，每个进程独立监听本机内网 IP，端口为原端口加 10000，只处理 GET /metrics。来源检查使用 TCP 对端地址。使用单独网络命名空间或多网卡时须核实实际出口 IP。

1. 两机先安装含独立监听的新包，保留现网配置，暂不开 WAL。检查 18201、18202、18211、18212、18221–18224、18231，以及分析机 18251、19443 无占用。防火墙仅允许监控机访问采集端口，仅允许业务机访问 19443。Prometheus 9090 保持回环监听。
2. 两机分别执行下方证书脚本，把 IP 换成本机地址。证书有效期 365 天，提前安排轮换。已有内部 CA 时也可提供含本机 IP SAN 的服务端证书链。私钥仅本机进程用户可读。用可信文件传输或手动复制公开的 PEM 证书，独立核对 SHA256 指纹。不要复制私钥。
3. 监控机 /data/monitoring/trust/metrics-ca.pem 按顺序拼接两机公开证书（使用内部 CA 时放根 CA）。业务机 /etc/middle-platform/metrics/dashboard-ca.pem 只放监控机的公开证书或其 CA。证书轮换时先在信任文件加入新证书，重建 Prometheus，再滚动切换服务端证书并移除旧证书。

```bash
bash private-cert.sh 10.0.0.12
# 在监控机，假定已核对并保存业务机公开证书为 /root/app.crt
cd /data/monitoring
install -d -m 755 trust
cat /root/app.crt /etc/middle-platform/metrics/host.crt > trust/metrics-ca.pem
chmod 644 trust/metrics-ca.pem
```

将以下环境变量追加到各 program 的同一行 environment，保留原有地址、INSTANCE_ID 和 MP_METRICS_TOKEN。监控机将 MP_METRICS_IP 改为 10.0.0.12。两边 MP_METRICS_ALLOW_IP 都填监控机 IP。证书、来源、令牌或端口不符合要求会阻止启用独立监听的进程启动。Supervisor 配置含令牌，应限制到 0600，避免输出配置内容。

```ini
MP_METRICS_IP="10.0.0.11",MP_METRICS_ALLOW_IP="10.0.0.12",MP_TLS_CERT="/etc/middle-platform/metrics/host.crt",MP_TLS_KEY="/etc/middle-platform/metrics/host.key"
```

仅两个 sdk-admin 追加下列对应配置。用 openssl rand -hex 32 单独生成一个看板令牌，在两机安全配置相同值，不得复用采集令牌。远端后台仍通过已有签名接口访问，只转发 now、trend、alerts 三种视图。19443 仅提供 GET /internal/dashboard，监控机 sdk-admin 下线期间远端看板也会暂时不可用。

```ini
# 监控机 sdk-admin
MP_PROMETHEUS_URL="http://127.0.0.1:9090",MP_DASHBOARD_LISTEN="10.0.0.12:19443",MP_DASHBOARD_ALLOW_IP="10.0.0.11",MP_DASHBOARD_TOKEN="<独立看板令牌>"
# 业务机 sdk-admin
MP_DASHBOARD_REMOTE="10.0.0.12:19443",MP_DASHBOARD_CA="/etc/middle-platform/metrics/dashboard-ca.pem",MP_DASHBOARD_TOKEN="<同一看板令牌>"
```

Supervisor 的 reread 只检查变更。先将一台机器摘流，再按变更组 update，验证健康检查后恢复流量，再处理下一台。单实例分析服务单独安排更新，观察消费积压。不要两机同时更新全部进程。回退前先移除独立监听和看板相关变量，恢复之前的采集配置。仅 restart 不会载入更新后的 Supervisor 配置。

更新监控目录中的 configure.py 和 docker-compose.yml（替换此前本机手工补丁），保留 .env、原令牌和命名卷。修改 .env 的三个字段，填写原业务端口，保持每实例标签为 IP:业务端口。此例共 19 个目标，8251 对应 18251。若分阶段过渡，同机未切换实例可暂列在 MP_LOCAL_PORTS。同一实例只配一次。

```dotenv
MP_LOCAL_PORTS=
MP_REMOTE_TARGETS=
MP_DIRECT_TARGETS="10.0.0.11=8201,8202,8211,8212,8221,8222,8223,8224,8231 10.0.0.12=8201,8202,8211,8212,8221,8222,8223,8224,8231,8251"
```

```bash
docker compose config -q && docker compose up -d --force-recreate
docker compose logs configure
# 等待至少 30 秒，预期 count 和 sum 均为 19
for op in count sum; do
  curl -fsSG http://127.0.0.1:9090/api/v1/query --data-urlencode "query=$op(up{job=\"middle-platform\"})"
done
```

两台后台分别检查系统监控的当前指标、趋势和告警。若失败，核实 CA 文件权限、IP SAN、令牌一致性和监控机 sdk-admin 状态。

### 方案 B：两台业务机和独立监控机（Nginx）

例如监控机部署了单实例 analytics-service，两台业务机各有 2 / 2 / 4 / 1 个主服务实例。每台业务机按 [采集代理模板](metrics-nginx.conf.example) 配置 Nginx，替换内网 IP、域名、证书及来源白名单。只允许监控机访问 9443，使用证书与主机名匹配、容器信任的 HTTPS 域名。Go 服务仍只监听回环。按实际安装的服务收窄模板端口白名单。

```dotenv
MP_LOCAL_PORTS=8241
MP_REMOTE_TARGETS="app1.example.com:9443=8201,8202,8211,8212,8221,8222,8223,8224,8231 app2.example.com:9443=8201,8202,8211,8212,8221,8222,8223,8224,8231"
```

远端采集 URL 如 `https://app1.example.com:9443/metrics/8221`，实例标签为 `app1.example.com:8221`。不要使用负载均衡域名轮询多个实例，避免不同进程计数混在一起。

当 SDK Admin 在远端时，在监控机按 [查询代理模板](query-nginx.conf.example) 单独配置 HTTPS 9444，替换模板中的占位令牌，只放行业务机内网来源。各 SDK Admin 配置 `MP_PROMETHEUS_URL=https://monitor.example.com:9444` 和单独的 `MP_PROMETHEUS_TOKEN`。查询令牌不要复用采集令牌。仅授权可信管理服务访问查询代理，不能开放到公网。两套 Nginx 配置均需先 nginx -t 再平滑 reload。

### 升级和排障

Compose 由 configure.py 生成 Prometheus 配置，独立安装使用的 prometheus.yml 不参与生成。告警规则与独立安装共用 middle-platform.rules.yml。修改 .env、规则或镜像后按下列步骤更新，保留命名卷。普通 restart 不会重新加载 .env。

```bash
docker compose config -q
docker compose up -d --build --force-recreate
docker compose logs --tail=80 configure prometheus alertmanager feishu
docker compose exec -T prometheus promtool check config /generated/prometheus.yml
docker compose exec -T alertmanager amtool check-config /generated/alertmanager.yml
```

恢复旧配置和镜像版本后重新创建即可回退。停止服务使用 `docker compose down`，不要加 `-v`，否则会删除历史监控数据。不要在正式服运行 compose-smoke.sh，它只供一次性 GitHub Runner 使用。

## 1. 先看数据口径

- 采集范围仍由 shared/opsanalytics 定义。区服上报在分发给各渠道之前采集一次。发送重试仅向分析主题发布，不能调用发行平台，也不改变订单发货。
- 同一次中台受理生成的 ID 随 WAL 和 Nats-Msg-Id 复用。投递语义为至少一次。客户端重新发起一次 HTTP 请求仍可能生成新 ID，不能把两次相同参数视作同一次业务事件。
- 本地队列使用 Linux 本地持久化文件系统，单目录单进程。进程退出时只回收已确认段，最后一段保留到下一次轮换。检查点约每秒更新，异常退出可能重放最近已确认记录。落盘文件包含聊天正文，要求专用 0700 目录、受控磁盘和受限备份。
- 平台转发优先。磁盘写满、损坏、队列满或等待超过 250ms 时，记录异常并继续原业务。超时的写入可能稍后成功。已损坏的完整记录会阻止恢复，先备份目录再介入，不能直接清目录。进程重启时仍要求 NATS 和 Stream 检查通过。主机或磁盘永久丢失时，尚未投递的本地事件无法自动恢复。
- 新增的抓取令牌、SDK 管理密钥、Prometheus 查询令牌三者独立。指标无原始请求、AppID、聊天内容或角色标签。系统监控统计所有游戏。

## 2. 预发布检查与灰度顺序

1. 记录现网同流量下的接口 P99、5xx、磁盘 fsync 延迟、事件接收率和入库速率。先仅启用指标，不开启 WAL。每台机器预留四个实例的完整磁盘预算、文件系统及日志空间。按峰值事件率 × 平均帧长度 × 预期故障秒数估算容量，默认每实例 5 GiB。
2. 备份现有 SHOW CREATE TABLE ops_analytics.v_daily_activity 输出，核对 dwd_role_event 历史覆盖和时区。以原视图定义账号执行 db/clickhouse/ops_analytics_replay_safe.sql，使用 db/clickhouse/check_event_replay.sql 对账。新库已经在全量建表脚本中包含相同定义。登录次数、在线时长从去重明细实时重算，不删除旧物化表。原汇总底表仍可能多计，外部报表也应改读 v_daily_activity。若历史明细不完整，先补齐再切换。对有代表性的大盘、跨月留存和在线时长查询测试耗时、峰值内存与扫描行数。
3. 记录 JetStream 的 ConsumerInfo、配置和积压。升级 analytics-service 时，它会校验过滤主题和显式 ACK，并将该 durable 的 broker MaxDeliver 更新为 -1。需 ConsumerInfo 和更新权限。应用仍按 nats.maxDeliver 转死信，只有 DLQ 写入确认后才 ACK 原消息，死信流满时会继续重试。检查消费和 DLQ 速率，按异常类别修复并人工核对后补发，禁止直接清空流。补发保留原事件 ID，检查去重窗口和重复统计。
4. 发布各服务及 admin 前端。先在一台 sdk-service 启用 WAL，观察后再逐实例摘流、重启、验证 Ready。已有配置文件采用严格字段校验，先上支持 WAL 的二进制，再启用新字段。仓库 Supervisor 模板已设置 INSTANCE_ID，开启 WAL 后默认使用 `/data/middle-platform/data/<INSTANCE_ID>/wal`，如 /data/middle-platform/data/sdk-service-1/wal。进程需有目录创建权限。显式 SDK_ANALYTICS_WAL_DIR 优先于 YAML directory，两者都优先于自动目录。每个实例必须保持 ID 稳定、唯一，已有积压时不要改目录，不允许跨实例共用，禁止放到翻版时替换的发布目录。保留原有 analytics.url、stream、replicas 等。下列项合入原 analytics 段，发布超时仍在 analytics.publishTimeout。

```yaml
analytics:
  enabled: true
  publishTimeout: 500ms
  wal:
    enabled: true
    maxBytes: 5368709120
    segmentBytes: 67108864
    syncInterval: 5ms
    batchSize: 256
  publisher:
    workers: 4
    retryInitial: 1s
    retryMax: 30s
```

## 3. 非 Compose 部署的采集、展示、通知

1. 各 Go 服务配置 MP_METRICS_TOKEN，随机令牌至少 32 字节。Prometheus 对应 credentials_file 中只放令牌正文，限制文件权限。通过内网 GET /metrics 携带 Bearer 认证，公网 Nginx 不开放此路径。跨机采集使用受保护的网络和 TLS。按实际安装情况填写 prometheus.yml 的地址和服务标签，对未部署的实例移除目标。
2. 将本目录 prometheus.yml 和 middle-platform.rules.yml 合并到监控机配置，确认相对路径和凭据文件可读。将 alertmanager.yml 合入 Alertmanager，启动前分别运行 promtool check config、promtool check rules 和 amtool check-config。仅在对应服务正常采集后启用通知。可选的主机和数据库 exporter 目标已放在注释中，未启用时页面展示应用连接池和消费端指标。
3. SDK Admin 设置 MP_PROMETHEUS_URL（如 http://127.0.0.1:9090）以及可选的 MP_PROMETHEUS_TOKEN。管理页使用既有签名访问 GET /api/sdk/admin/system/monitor，view 仅允许 now、trend、alerts。页面展示近 1 小时趋势和过去 24 小时告警的最近触发采样。数据点缺失显示空值，进程累计数会随重启归零。不要将不同阶段计数直接相减当作丢失量。
4. 飞书接收器使用 Python 3.9+，配置 FEISHU_WEBHOOK，机器人启用签名时增加 FEISHU_SECRET。在 Alertmanager 同机用独立低权限用户执行 python3 feishu.py，监听 127.0.0.1:9097，仅接收本机 /alerts。密钥放在服务管理器读取的私有环境文件中。接收器失败返回 503 供重试。不要将测试消息发到正式群。

## 4. 验收与回滚

- 在仓库根目录运行 go test -race ./sdk-service/internal/opsanalytics ./sdk-service/internal/settings ./shared/logging ./sdk-admin/internal/api ./analytics-service/internal/ingest。用 go test -run '^$' -bench BenchmarkWAL -benchtime=10s ./sdk-service/internal/opsanalytics 在目标磁盘实测。前端在 admin 目录执行 npm ci 和 npm run build。
- 在隔离测试流中断开 NATS，确认本地积压增长、平台请求仍能完成。强制终止测试进程，恢复 NATS 后重启，按原 ID 核对补发并确认积压归零。用隔离目录的小容量上限测试拒绝与告警，禁止写满宿主磁盘。
- 停止测试 ClickHouse，验证延迟重投、DLQ 及报警。重复写入一条登录和一条离线记录，核对指定日期的重算值。先在隔离环境执行 test_replay.sql。核对 5xx、WAL 压力、Token 不正确及恢复告警，确认日志和指标无正文。
- 回退时先摘流、等待 WAL 待确认数为零并正常停止，保留原目录及配置；积压未清时保持新版本排空。旧版本启动前移除新增的 wal、publisher 配置。若需恢复旧的 broker 上限，在停止新消费者后按变更前保存的 ConsumerInfo 处理。回滚查询代码后再还原旧视图。指标可通过移除采集目标和令牌单独关闭。
