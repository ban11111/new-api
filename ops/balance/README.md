# 库存监控接管

默认关闭。管理端入口为「库存管理」和 `/inventory`。采样不修改渠道状态、路由、计费或充值。数据库迁移按 [发布流程](../rollout/README.md) 执行，发布清单设 `mandatory: true`，先验证快照和两端版本，再启用。旧监控在预览期继续工作。

## 预览

受管生产实例也可在已挂载的只读目录 `/run/starlace-email/` 下使用内容为 `true` 的 `inventory-enabled` 文件启用。启动时读取开关，Worker 从同目录读取 `inventory-sources.json` 和 `inventory-alert.json`。显式环境变量优先。此开关与旧脚本的接管标记分开。

1. 两台网关和独立 Worker 设置 `INVENTORY_ENABLED=true`，共用 PostgreSQL 和 Redis。只有取得单例锁的 `NODE_TYPE=worker` 采样和发信。网关异步发布短时信号，Redis 不可用时仍按时查询。先确认 Worker 能访问上游并读取 `TEXT_BILLING_SHADOW_DIR/procurement.json`。
2. Worker 的 `INVENTORY_SOURCES_FILE` 指向私有 JSON 文件。用经过核实的实际值替换下例，原子替换文件，约一分钟重读。Account 是不含凭据且跨渠道稳定的账户代号。更换真实账户时更换代号。渠道密钥从现有渠道读取。

```json
{
  "https://kumoapi.com": {
    "Channel": 4, "Account": "kumo-main", "Unit": "Credits",
    "Name": "Kumo", "Mode": "shadow", "MinSeconds": 10
  }
}
```

3. 按旧脚本 SOURCES 逐项核对账户、来源、单位、余额新鲜度和查询预算。Kumo 使用 Credits，AiAnd 使用 USD，云趣读取账户额度并取状态接口返回的 CNY 或 USD，未绑定钱包的 Sixoner、磐石、TNT 和创想使用 units，已绑定钱包按采购单位读取，创想以每 10 积分换 1 元后再计采购成本。云趣每轮需要两次 HTTP 调用。共享钱包指定所属渠道，核对原始单位。仅接受单密钥渠道明确的 HTTPS 根地址，同一地址只选一个来源。多个域名共用账户时先核实归属，不重复绑定。缺失绑定不会发起检查。
4. 采购 Unit 必须等于每个原始单位的人民币成本。缺少或冲突时只保留原值、净增及耗尽等无需人民币的判断。核对预览中的余额、估算充值、连续失败、档位、速度和重复间隔。校验同平台多渠道累计信号，额外查询每 60 秒至多一次。MinSeconds 为同平台两次检查的最短间隔，还需计入旧任务和钱包本身的调用量。

## 独立话题和切换

1. Worker 的 `INVENTORY_ALERT_FILE` 使用独立私有文件，内容为两个字符串组成的 JSON 数组，依次为机器人令牌和目标群负 ID。限制文件权限，勿提交到 Git。勿复用运营或系统配置路径。
2. 获得授权并核实星织群尚无同名话题后，执行 `python3 -B ops/balance/inventory_topic.py --create "$INVENTORY_ALERT_FILE"`。脚本核对群 ID、名称和论坛属性，创建「库存告警」并写入同路径加 `.topic` 的文件。已存在话题时直接配置该文件，字段为数字 chat_id 和 message_thread_id。若创建结果不明会留下空文件，先到群中核实，再修复配置，禁止直接重试。Worker 启动时加载目标，缺失配置不会回落其他话题。
3. 确认目标、权限、投递回执和预览结果后，在旧定时器主机部署新版 monitor.py 并创建 `/opt/xingzhi/inventory-enabled` 标记。按平台将 Mode 从 shadow 改为 live。核对新事件的发送状态和对应话题。旧脚本及上游同步仅跳过已接管平台的余额提醒，其他告警继续运行。
4. 核查「告警记录」中的未确认和失败记录。按实际送达情况标记或重发。切换账户或退出 live 前先处理所有未完成投递。回退时先改回 shadow，等数据库和旧监控都确认恢复，再撤销标记及开关。若 Worker 已不可用，优先恢复旧脚本的告警能力并核查滞留记录。

## 数据和容量

按北京时间归日。净增估算充值，净减估算消耗，采样间同时发生的两者会相互抵消。明细按完整自然日保留至少 30 天，小时汇总和已完成事件保留 365 天。每日最高、最低、最后有效余额、消耗、充值汇总和充值记录永久保留。未完成投递保留到核查。

本地 PostgreSQL 16.16 以 7 个平台、每分钟一次的模拟数据测试，302400 条明细和 61320 条小时汇总含索引约 76 MiB。若每分钟都加查一次，明细条数翻倍。实际磁盘还需计入日汇总、事件、充值记录、行版本、WAL 和备份。
