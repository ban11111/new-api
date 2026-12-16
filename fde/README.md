# Arcbridge FDE · 栈桥 FDE

从仓库根目录运行 `python3 -m http.server 8723 --bind 127.0.0.1 -d fde`。浏览器打开 http://127.0.0.1:8723/ 。部署时将静态资源放入 site/，无需构建。compose.yaml 和 Caddyfile 放在 site/ 外层，不发布说明文件和配置。页面通过 HTTP 加载 catalog.json，使用本地 i18next 26.5.3。默认英文和 SGD，语言与币种分别保存在浏览器中。

## 编辑和发布

访问 [本机编辑模式](http://127.0.0.1:8723/?edit=1) 或在站点根地址后添加 `?edit=1`。点击编辑目录，在下拉框选择网站信息、服务或 Stripe。按当前页面语言修改文案，保存到本机后可切换语言继续编辑。两种语言共用联系邮箱和两套独立价格。每次编辑完成后先保存，再打开编辑目录导出 JSON。

任何人都可以进入本机预览，无账号、无远程写入接口。普通页面始终读取发布的 catalog.json。将导出的文件替换 fde/catalog.json 并重新部署才会对外生效。编辑模式的草稿保存在本浏览器的 fde.catalog.v1 中，清除该项可重新读取已发布版本。

## 咨询与付款

定制项目保留 id 为 custom 和 price 为 null。仅支持通过邮件咨询，不加入购物车。购物车和需求仅在本页内存中保留。邮件咨询打开本机邮件应用，访客自行确认发送。

Stripe 配置按币种和整元合计金额匹配。填写与实际服务、金额和币种一致的 https://buy.stripe.com/ 支付链接，应用链接后保存并导出。相同币种和总价的清单共享链接，不向 Stripe 传递清单明细。上线前核对托管收款页的品名、金额及币种。没有匹配项或处于编辑模式时不会跳转。当前未配置实际链接。静态页不验证到账、不自动履约，也不与其他站点的账户或余额联动。不要写入任何密钥。

## 独立充值页

xingzhi-topup.html 与首页同域部署，首页和服务目录不提供入口。页面声明 noindex，知道地址的访客仍可直接访问。沿用星织 AI 标志及人民币常用金额。嵌入时由星织钱包校验消息来源、窗口和金额，使用已登录账号创建 Checkout。独立访问时通过主站 /stripe-checkout 关联账号，必要时先登录。咨询付款链接与充值订单分开。

FDE 的 Caddy 仅将 POST /api/stripe/webhook 原样转给同一 Docker 网络的 gateway:3000/api/stripe/fde-webhook。Stripe 订阅 checkout.session.completed、checkout.session.async_payment_succeeded、checkout.session.async_payment_failed 和 checkout.session.expired。主站验证签名、环境、会话、金额、币种和付款状态。请勿在静态文件中保存任何密钥。

主站服务端需配置 FDE_STRIPE_SECRET_KEY 和 FDE_STRIPE_WEBHOOK_SECRET，且开启人民币线路定价。测试密钥仅向管理员开放沙盒，测试订单不增加余额。正式收款另需正式密钥、正式端点签名密钥和 FDE_STRIPE_LIVE=true。

## 星织充值自动核对

主节点启动时和此后每 5 分钟，主站扫描已创建至少 2 分钟的待处理充值订单，按私有订单快照中的 Checkout Session 编号向 Stripe 查单。每批 50 单，单次请求最多 10 秒，每轮预算 4 分钟。超时和状态不明保留待处理，异步付款未结清时等待后续通知。查单与同步回调使用同一数据库事务和待处理状态条件，重复投递不会再次充值。旧订单若没有原始会话编号，无法直接查单，需重发对应 Stripe 事件。

仅在星织服务端使用专用测试密钥，需有 Checkout Sessions 读写权限。咨询服务的密钥及 /api/webhook 与此流程隔离。正式环境定时对账还需显式开启 FDE_STRIPE_RECONCILE_LIVE=true，沙盒验证期间保持关闭。
