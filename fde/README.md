# Arcbridge FDE · 栈桥 FDE

从仓库根目录运行 `python3 -m http.server 8723 --bind 127.0.0.1 -d fde`。浏览器打开 http://127.0.0.1:8723/ 。部署时将静态资源放入 site/，无需构建。将 fde-checkout 部署在 site/ 同级的 checkout/ 下，仅运行 checkout/compose.yaml。Cloudflare Tunnel 为 arcbridgefde.win 配置一条路径留空的 HTTP 路由，指向 127.0.0.1:8723。公开资源由 site.go 列出，修改资源后重启容器。页面通过 HTTP 加载 catalog.json，使用本地 i18next 26.5.3。默认英文和 SGD，语言与币种分别保存在浏览器中。

## 编辑和发布

访问 [本机编辑模式](http://127.0.0.1:8723/?edit=1) 或在站点根地址后添加 `?edit=1`。点击编辑目录，在下拉框选择网站信息、服务或 Stripe。按当前页面语言修改文案，保存到本机后可切换语言继续编辑。两种语言共用联系邮箱和两套独立价格。每次编辑完成后先保存，再打开编辑目录导出 JSON。

任何人都可以进入本机预览，无账号、无远程写入接口。普通页面始终读取发布的 catalog.json。将导出的文件替换 fde/catalog.json 并重新部署才会对外生效。编辑模式的草稿保存在本浏览器的 fde.catalog.v1 中，清除该项可重新读取已发布版本。

## 咨询与付款

购物车的 Stripe 沙盒仅测试目录服务，不扣款、不预约、不充值。部署 fde-checkout 时使用独立的 STRIPE_SECRET_KEY（受限测试密钥）和 STRIPE_WEBHOOK_SECRET，只读挂载 site/。Go 直接处理 POST /api/checkout 和 /api/webhook。

在与 site/ 同级的 db.env 中配置 FDE_DATABASE_DSN，权限设为 0600。默认数据库为 PostgreSQL。首次部署用独立迁移身份运行 checkout --migrate，确认 stripe_events 表可用后撤掉迁移权限。常驻服务只需连接专用库、使用 public 模式，以及对 stripe_events 表的 SELECT 和 INSERT 权限。Compose 中的固定地址须匹配 xingzhi_default 子网与 PostgreSQL 访问规则。

本地回调验签、过滤后按环境、账户与事件 ID 去重，未指定 Connect 账户时使用本沙盒的稳定标识 arcbridge-sandbox。created 为事件发生的 Unix 秒，received_at 为收到时的 Unix 毫秒，amount_minor 为货币最小单位。仅相同事件或已提交的新事件确认成功，冲突或数据库错误返回 503。旧文件不导入，服务不再挂载 receipts/。

定制项目保留 id 为 custom 和 price 为 null。仅支持通过邮件咨询，不加入购物车。购物车和需求仅在本页内存中保留。邮件咨询打开本机邮件应用，访客自行确认发送。

Stripe 配置按币种和整元合计金额匹配。填写与实际服务、金额和币种一致的 https://buy.stripe.com/ 支付链接，应用链接后保存并导出。相同币种和总价的清单共享链接，不向 Stripe 传递清单明细。上线前核对托管收款页的品名、金额及币种。没有匹配项或处于编辑模式时不会跳转。当前未配置实际链接。静态页不验证到账、不自动履约，也不与其他站点的账户或余额联动。不要写入任何密钥。

## 独立充值页

xingzhi-topup.html 与首页同域部署，首页和服务目录不提供入口。页面声明 noindex，知道地址的访客仍可直接访问。直接访问会跳转到 https://starlace-ai.com/wallet，由主站根据账号决定可选金额，旧链接的金额参数不会转发。embed=1 仅保留给旧版钱包兼容。启用 STARLACE_COMMERCE=true 后，新版钱包直接向主站请求 Stripe Checkout，单笔上限 FDE_MAX_TOPUP_CNY 需设为 5000 才能覆盖全部档位。咨询付款链接与充值订单分开。

FDE Go 服务 将 POST /api/stripe/webhook 原样转给同一 Docker 网络的 gateway:3000/api/stripe/fde-webhook。Stripe 订阅 checkout.session.completed、checkout.session.async_payment_succeeded、checkout.session.async_payment_failed 和 checkout.session.expired。主站验证签名、环境、会话、金额、币种和付款状态。请勿在静态文件中保存任何密钥。

主站服务端需配置 FDE_STRIPE_SECRET_KEY 和 FDE_STRIPE_WEBHOOK_SECRET，且开启人民币线路定价。测试密钥向所有登录用户开放沙盒，测试订单不增加余额。正式收款另需正式密钥、正式端点签名密钥和 FDE_STRIPE_LIVE=true。

## 星织充值自动核对

主节点启动时和此后每 5 分钟，主站扫描已创建至少 2 分钟的待处理充值订单，按私有订单快照中的 Checkout Session 编号向 Stripe 查单。每批 50 单，单次请求最多 10 秒，每轮预算 4 分钟。超时和状态不明保留待处理，异步付款未结清时等待后续通知。查单与同步回调使用同一数据库事务和待处理状态条件，重复投递不会再次充值。固定档位正式订单补查须能读取 Stripe Events 来核实支付成功时间；缺失权限或无对应事件时保留待处理并告警，可重发原付款回调。旧订单若没有原始会话编号，无法直接查单，需重发对应 Stripe 事件。

仅在星织服务端使用专用测试密钥，需有 Checkout Sessions 读写权限。咨询服务的密钥及 /api/webhook 与此流程隔离。正式环境定时对账还需显式开启 FDE_STRIPE_RECONCILE_LIVE=true，沙盒验证期间保持关闭。

## 星织沙盒退款、争议与告警

星织独立端点 `/api/stripe/webhook` 的新增订阅清单为 `refund.created`、`refund.updated`、`refund.failed`、`charge.dispute.created`、`charge.dispute.updated`、`charge.dispute.closed`、`charge.dispute.funds_withdrawn`、`charge.dispute.funds_reinstated`。仅修改代码不会改变 Stripe 控制台订阅。咨询端点 `/api/webhook` 不参与。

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
