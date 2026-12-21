# 星织日志留存预演

只适用于主库与日志库共用同一 PostgreSQL 的部署。在数据库主机单点运行。工具没有删除、迁移或修改应用配置的入口。现有应用的手动清理和性能指标清理独立运行，不要把这里的天数同步到应用清理设置。

## 单次核对

在配置好 libpq 连接的只读账号下执行 `PGDATABASE=new_api python3 preview.py`。用 `--audit-days 180` 等参数比较不同窗口，或用 `--sql` 生成供 `psql -XqAtw -v ON_ERROR_STOP=1` 执行的只读事务。优先级为命令行、环境变量、默认值。天数必须为 1 至 36500 的整数。

- USAGE_DAYS 默认 90，AUDIT_DAYS 默认 365，METRICS_DAYS 默认 90。每一天按 86400 秒算。等于截止秒的记录保留，空值和非正时间不计入超期。
- 报告只包含汇总。logs 按类型显示总数、早于使用窗口的数量、原始额度和输入输出 Token。没有记录的类型省略。充值、退款及未明确分类的日志即使早于窗口也受保护。其他财务表完全不访问。
- 消费明细直接用于历史统计。older_quota、older_input、older_output 表示直接清理会影响的历史量。即使这些合计为零，仍可能丢失请求明细和分组统计。没有验证替代统计、账务凭证与恢复能力前，不能从本报告推断可安全删除。
- audit 和 metrics 的 older 分别按审计事件时间和指标桶起点计算。全表聚合限制为单进程、锁等待 500 毫秒、语句 10 秒。失败时本次没有有效报告。

## 可选定时运行

仅在数据库主机安装。预演服务使用独立同名系统与数据库账号 xingzhi_preview，通过本地 peer 认证，仅需 CONNECT、public 的 USAGE 和三张表相关列的 SELECT 权限。先核对 PG_VOLUME 对应实际数据库所在文件系统且监控账号可访问。

将 preview.py 和 capacity.py 分别安装为 /usr/local/libexec/xingzhi-log-preview.py 和 /usr/local/libexec/xingzhi-db-capacity/capacity.py，同目录放置同一提交的 ops/rollout/release_alert.py，四个 unit 放在 /etc/systemd/system。可在 /etc/xingzhi-log-preview.conf 按行设置 USAGE_DAYS、AUDIT_DAYS、METRICS_DAYS、PG_VOLUME。预演每天北京时间 04:00 执行。容量每小时采样，保留最近七天的本地样本，至少跨三天且可用空间净减少才预测剩余天数。预测覆盖整个文件系统。

| 级别 | 已用比例至少 | 可用空间至多 | 预计耗尽剩余天数至多 |
|---|---:|---:|---:|
| 警告 | 70% | 10 GiB | 14 |
| 错误 | 85% | 5 GiB | 7 |
| 紧急 | 95% | 2 GiB | 2 |

任一条件命中取最严重级别。级别变化和恢复写入 systemd journal，并通过 systemd LoadCredential 复用星织系统告警 Telegram 通道。只在确认送达后更新通知级别，失败时五分钟后重查当前状态。状态保存在 /var/lib/xingzhi-db-capacity/capacity.json。安装后可用 systemctl daemon-reload 和 systemctl enable --now xingzhi-log-preview.timer xingzhi-db-capacity.timer 启用，使用 journalctl -u xingzhi-log-preview -u xingzhi-db-capacity 查阅。

## 回归验证

在本目录运行 `python3 -B -m unittest -v test_preview`。集成测试需设置 PREVIEW_TEST_CONTAINER 为一次性、隔离的 PostgreSQL 16 Docker 容器名。仅在测试容器内创建独立数据库和只读角色，比较重复预演前后所有样本记录。
