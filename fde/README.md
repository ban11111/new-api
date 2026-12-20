# Arcbridge FDE · 栈桥 FDE

从仓库根目录运行 `python3 -m http.server 8723 --bind 127.0.0.1 -d fde`。浏览器打开 http://127.0.0.1:8723/ 。部署时将静态资源放入 site/，无需构建。将 fde-checkout 部署在 site/ 同级的 checkout/ 下，默认运行 checkout/compose.yaml。Cloudflare Tunnel 为 arcbridgefde.win 配置一条路径留空的 HTTP 路由，指向 127.0.0.1:8723。公开资源由 site.go 列出，修改资源后重启容器。页面通过 HTTP 加载 catalog.json，使用本地 i18next 26.5.3。默认英文和 SGD，语言与币种分别保存在浏览器中。

## 编辑和发布

访问 [本机编辑模式](http://127.0.0.1:8723/?edit=1) 或在站点根地址后添加 `?edit=1`。点击编辑目录，在下拉框选择网站信息、服务或 Stripe。按当前页面语言修改文案，保存到本机后可切换语言继续编辑。两种语言共用联系邮箱和两套独立价格。每次编辑完成后先保存，再打开编辑目录导出 JSON。

任何人都可以进入本机预览，无账号、无远程写入接口。普通页面始终读取发布的 catalog.json。将导出的文件替换 fde/catalog.json 并重新部署才会对外生效。编辑模式的草稿保存在本浏览器的 fde.catalog.v1 中，清除该项可重新读取已发布版本。

## 咨询与付款

默认使用沙盒，读取 STRIPE_SECRET_KEY（受限测试密钥）与 STRIPE_WEBHOOK_SECRET。静态预览无法下单。编辑模式只做预览，旧版按总价匹配的付款链接不再参与购物车支付。定制项目保留 custom 和空价格，只能邮件询价。

### 正式收款前

1. 仅在专用 FDE PostgreSQL 库操作。用迁移身份设置 FDE_DATABASE_DSN 并运行 checkout --migrate。常驻服务使用权限为 0600 的 ../db.env，仅需连接专用库、使用 public 模式、对 stripe_events 执行 SELECT 和 INSERT、对 catalog_orders 执行 SELECT、INSERT 和 UPDATE。不能访问星织钱包表。保持现有 Docker 网络及数据库访问规则。
2. 复用星织的受限正式 API 密钥 FDE_STRIPE_SECRET_KEY，核实 Checkout Sessions 写权限及出口 IP。沿用 https://arcbridgefde.win/api/stripe/webhook，核对现有正式端点已订阅 checkout.session.completed、checkout.session.async_payment_succeeded、checkout.session.async_payment_failed 和 checkout.session.expired。复用该端点的 FDE_STRIPE_WEBHOOK_SECRET。正式模式关闭沙盒 /api/webhook。购物车不依赖 Events 读取权限。
3. 发布工具仅向 Compose 注入上述两个变量。不要导入钱包整份配置、打印解析后的环境或向静态目录写凭据。使用支持 !override 的 Compose，先执行 docker compose -f compose.yaml -f compose.live.yaml config -q 校验。正式覆盖文件显式启用 FDE_CATALOG_MODE=live。上线前核对 /api/stripe/webhook 转发仍可用。切回沙盒前先处理未结订单，保留正式回调接收能力或安排补投。
4. GET /api/checkout/config 返回当前模式。POST /api/checkout 根据发布目录重算 CNY 或 SGD 金额，核对浏览器预期总价，保存商品快照后发起 Checkout。相同请求标识只允许在 23 小时内重试同一份待支付订单。浏览器标签页临时保存购物车和随机请求标识，持订单号与原请求标识可在创建后七天内通过 GET /api/checkout/orders/{id} 查看状态和金额。不要记录 Idempotency-Key。
5. 仅验签通过且匹配 arcbridge_catalog_v1、订单、会话、金额、币种的付款事件能确认到账。异步付款等待成功通知。回跳或关闭页面不代表结算成功。收到失败、过期或重复事件不会覆盖已付款。回执与订单在同一事务内入库。提交成功或确认同一事件已处理时返回 HTTP 200，验签失败、订单不匹配和数据库错误分别返回 400、409 和 503。仅授权履约人员可查看已付款订单的联系邮箱与明细。履约与退款由人工核对，Stripe 后台退款不会自动更新购物车状态。若通知异常，在 Stripe 按订单号核对后重发原事件，避免让顾客再次支付。

## 星织管理后台的 FDE 订单

在独立的 FDE PostgreSQL 库完成迁移后，由数据库管理员预建无登录组角色 `fde_reporter`，以 FDE 表所有者执行 `fde-checkout/reporting.sql`。只向专门的只读登录角色授予该角色和 FDE 库的 CONNECT 权限。登录角色不能继承表所有者、钱包或购物车写入权限。使用只读事务和短连接超时，限制来源为两台主站后端。通过受保护的运行配置把这个连接串作为 `FDE_REPORT_DSN` 注入两台主站。禁止把钱包或 FDE 写入凭据当作查询凭据。未配置或连接失败时，报表接口返回 503，钱包无需等待报表连接。

网页登录管理员可在 `/fde-orders` 查账。列表视图隐藏邮箱本地部分，详情单独显示联系邮箱、商品快照、Checkout、PaymentIntent 和验签回执。只读角色不授予底表权限，报表不含浏览器查单凭证。新加坡时间按付款成功日统计两种币种的收款总额，不扣手续费或外部退款。待处理统计未付款和支付处理中的订单。筛选按订单创建日期，含首尾两天，不影响全局统计。

正式环境可单独启用 `FDE_CATALOG_RECONCILE=true`，默认关闭。复用现有密钥，每五分钟最多查询 20 笔尚未核对的已付款订单。需要能读 Checkout Session 及其展开的 `payment_intent.latest_charge.balance_transaction`。仅在流水可用且对象、币种、金额校验通过后记录实际手续费和 Stripe 余额净额，可能与付款币种不同。未授权、未完成或无数据时保留空值，页面显示待核对。结算金额不表示款项已经汇到银行。回调不等待结算核对，核对任务不更新星织余额和推广奖励。

## 独立充值页

xingzhi-topup.html 与首页同域部署，首页和服务目录不提供入口。页面声明 noindex，知道地址的访客仍可直接访问。直接访问会跳转到 https://starlace-ai.com/wallet，由主站根据账号决定可选金额，旧链接的金额参数不会转发。embed=1 仅保留给旧版钱包兼容。启用 STARLACE_COMMERCE=true 后，新版钱包直接向主站请求 Stripe Checkout，单笔上限 FDE_MAX_TOPUP_CNY 需设为 5000 才能覆盖全部档位。咨询付款链接与充值订单分开。

FDE Go 服务对 POST /api/stripe/webhook 仅按通知类型和用途分流。购物车 Checkout 通知在本地验签，其余通知原样转给同一 Docker 网络的 gateway:3000/api/stripe/fde-webhook。Stripe 订阅 checkout.session.completed、checkout.session.async_payment_succeeded、checkout.session.async_payment_failed 和 checkout.session.expired。主站验证签名、环境、会话、金额、币种和付款状态。请勿在静态文件中保存任何密钥。

主站服务端需配置 FDE_STRIPE_SECRET_KEY 和 FDE_STRIPE_WEBHOOK_SECRET，且开启人民币线路定价。测试密钥向所有登录用户开放沙盒，测试订单不增加余额。正式收款另需正式密钥、正式端点签名密钥和 FDE_STRIPE_LIVE=true。

## 星织充值自动核对

主节点启动时和此后每 5 分钟，主站扫描已创建至少 2 分钟的待处理充值订单，按私有订单快照中的 Checkout Session 编号向 Stripe 查单。每批 50 单，单次请求最多 10 秒，每轮预算 4 分钟。超时和状态不明保留待处理，异步付款未结清时等待后续通知。查单与同步回调使用同一数据库事务和待处理状态条件，重复投递不会再次充值。固定档位正式订单补查须能读取 Stripe Events 来核实支付成功时间；缺失权限或无对应事件时保留待处理并告警，可重发原付款回调。旧订单若没有原始会话编号，无法直接查单，需重发对应 Stripe 事件。

星织钱包需要 Checkout Sessions 读写权限。正式 API 密钥、回调地址与签名密钥共用，订单和账本隔离。正式环境定时对账还需显式开启 FDE_STRIPE_RECONCILE_LIVE=true，沙盒验证期间保持关闭。

## 星织沙盒退款、争议与告警

两站共用端点 `/api/stripe/webhook` 的新增订阅清单为 `refund.created`、`refund.updated`、`refund.failed`、`charge.dispute.created`、`charge.dispute.updated`、`charge.dispute.closed`、`charge.dispute.funds_withdrawn`、`charge.dispute.funds_reinstated`。仅修改代码不会改变 Stripe 控制台订阅。沙盒端点 `/api/webhook` 不参与。

验签后按 PaymentIntent 查询 Checkout，核对星织用途和绑定订单。退款成功按比例冲回本金与赠额，退款转失败时恢复。争议处理中冻结对应额度，胜诉释放，败诉转为冲回。每笔订单按退款或争议对象记录状态，合计扣留不超过订单额度。沙盒只更新订单快照，不会主动退款或写入真实余额。自动查单只覆盖待支付订单，处理失败的退款或争议通知需由 Stripe 重试或手动重发。

以下为本地代码默认值，按用户、环境分别统计，金额单位是人民币元。

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| FDE_MAX_TOPUP_CNY | 500 | 可收紧现有充值档位的单笔上限 |
| FDE_MAX_24H_CNY | 0 | 0 关闭累计硬上限 |
| FDE_ALERT_24H_CNY | 1000 | 首次跨过阈值时告警，允许继续下单，0 关闭 |
| FDE_MAX_PENDING | 5 | 同时待支付订单数上限，0 关闭 |
| FDE_ALERT_LOCAL_PORT | 未设置 | 默认只记日志，设置后另向同一网络命名空间的 127.0.0.1 对应端口 POST /stripe-wallet |

累计统计包括最近 24 小时的成功订单和全部未结清的待付款订单。退款不抵减累计金额。订单确认失败或过期后释放预留。告警只携带环境、原因、本地订单编号和时间。接收失败记日志，不阻塞订单提交后的账务结果，也不保证重投。
