# 星织多版本发布

## 当前生产入口与队列

生产采用三台 Web 和两个入口。本节优先于下方保留的双机历史流程。只在旧 VPS（SSH 别名 `vps`）执行 `/usr/local/sbin/xingzhi-release`。旧版 vps-1 队列只读，不向其提交或解冻。两台 Caddy 在 vps-contabo 和 vps，均按 vps-contabo、vps、vps-1 的顺序分配 7、3、1。Contabo 使用独立的 rapid router。vps-1 正常参与分流，没有生产入口。不要启动旧 Compose 网关或覆盖 Caddy、Tunnel、FDE、数据服务及其故障转移设置。

- 三机将干净主分支的 `trio_*.py`（独立告警脚本 `trio_alert.py` 除外）、`traffic.py`、`controller.py` 和 `release.py` 安装到 `/opt/xingzhi/rollout-trio`。旧 VPS 将 `xingzhi-release-trio` 和 `xingzhi-release-trio.service` 以原命令及单元名安装，沿用 `xingzhi-release.timer`。受保护的状态目录是 `/var/lib/xingzhi-release/trio`，根用户独占。对端经 WireGuard 的专用 SSH 只接受固定节点命令，锁覆盖整个会话。主机密钥、连接策略和容量策略在私有运维记录中维护。
- 禁止从工作目录直接上线。核对 origin/main、干净构建、版本、镜像和静态文件后，逐机在 `/opt/xingzhi/.codex-gateway.lock` 下用 `trio_stage.py reserve HOST SHA PORT` 分配地址。按 `trio_manifest.validate` 构造 schema 3 清单。ports、ips、containers 以三台 SSH 别名为键，image 用不可变 ID，jobs 固定 worker 和 reader 的完整提交。只向各机 approved/ 写入经批准、文件名为清单规范 JSON 的 SHA-256 的私有文件。审批凭据、运行配置、归档和生产清单不得入库。
- 各机持本机锁运行 `trio_stage.py create HOST ID`，只创建停机实例并备份。仅在首次纳管当前运行版本时改用 `init-archive HOST ID`。如需更换后台 Worker，先在旧机持锁执行 `trio_jobs.py stage ID`，交接时验证唯一 PostgreSQL 锁。Sixoner 对账实例由同批清单固定 reader 和 worker 版本，独立进程持 PostgreSQL 锁 (193333, 2)。首次迁移仅由 vps 在私有补丁指定 `import_reader: true`，从已核验的原实例读取查询凭据，逐项匹配渠道 26、48 后封装。后续使用后台部署配置 Sixoner、sixoner-read-key 与统一采购规则，凭据只分发给 vps 上的 reader。禁止向 Web 或普通 Worker 提供读取密钥。候选保持停止，先检查配置，再由控制器顺序交接。原版首次交接须无测试补扣名单，短暂暂停新查询并等待原查询结束。新版接收 SIGTERM 后等待在途查询与扫描完成。核对唯一订阅、独立锁、运行摘要和就绪心跳，任一不符暂停，禁止并行启动或强制停止。涉及数据迁移的清单必须标记 mandatory，必须先完成同批次快照、校验和永久留档。控制端从 Contabo 验证该批次的加密快照，详见下文。
- 首次在旧机按顺序执行 `initialize 基线清单路径`、`trial 同产物独立实例清单路径`、`rollback`、`drain`、`verify`、`resume`。命令均以 `xingzhi-release` 开头。仅在两次切换均完整、三机排空并且空队列复验通过后启用定时器。日常调用 `enqueue 清单路径`，用 `status` 和 `journalctl -u xingzhi-release.service` 核对。每轮先查双入口，切换前再次核对远端和审批。切换按节点串行执行，每次摘流后两端均须证明零命中，路由器须在途归零。恢复后两端须分别命中完整权重。旧代由私有准入接口确认排空后退出，不强杀。
- 空闲队列每轮最多采样三次，双入口须在同一次采样中同时满足三机 7:3:1 或已隔离两机 7:3。仅有权重偏差时跳过本轮操作，不刷新 last-ok，连续第三轮偏差时冻结。巡检通过、完成隔离或重新接入后清零。隔离期间必须双端确认阻断，两台主力在各入口均须有命中。响应、版本、端口、标记、命中总数异常不能按偏差延后。待发布、交接、排空、执行隔离和人工核验保持严格检查。
- 已人工隔离且仅因 WeightSkew 冻结时，先在 vps 核对 status、两主力链路和双入口 verify。仅限已确认隔离、辅助节点与主力仍同版、无待办和未完成交接的空队列，可执行 xingzhi-release resume-isolated。控制器持锁复验双端隔离、7:3、两主力隧道采样、审批、备份和演练凭据，保留隔离，按下方离线流程提交兼容版本。自动隔离后冻结仍须三机连续稳定至少 300 秒，经 rejoin 验证双入口 7:3:1，再核验空队列并 resume。
- 异常先 `freeze` 并查日志。未知路由、失锁和超时不推断切换成功。人工核对后 `recover` 在锁内复读实际端口，完整凭据允许补交接，未完成的正常切换可退回源端。确认故障的源端禁止自动恢复。冻结中 `hold` 可将未启动候选单独保留，强制批次不可被代替。回滚冻结后用 `drain` 等待自然结束，核实两端和队列后才 `resume`。只有容量不足会自动延后尝试。回滚版本经再次预热与退役验证后才允许回收不受保护的旧代。
- 仅 vps-1 故障时允许在两主力健康且完成隔离后发布。`isolate-aux` 仅阻断两个入口到辅助网关的新连接，验证 7、3。先准备兼容清单，待 vps-1 恢复并补齐同一批准和产物后执行 `rejoin`，核实三机后再提交下一版。任一主力不可达时禁止发布。不要把 SSH 超时当作节点已隔离的证据。
- `python3 -B -m unittest discover -s ops/rollout` 覆盖控制器，`ops/rollout/rehearse.sh --trio` 以无外网的本地 Caddy 和路由器验证两代 HTTP、SSE、WebSocket、排空超时和回滚。演练不使用生产密钥。

### 备用渠道自动接入

在已配置管理 SSH 的本机运行 `python3 -B ops/rollout/backup_channel.py status` 检查协调机和 Web 版本。使用同一命令的 `check` 或 `run`，从标准输入传入单个 JSON 对象。只接受以下字段，禁止附带密钥或完整配置。

- `Channel` 为手动停用的单密钥渠道 ID，`Name`、`Origin`、`Pool` 对应名称、HTTPS 根地址和唯一的本地用户分组。需绑定余额钱包，权重大于零，负优先级低于同模型所有已启用渠道。
- `Group`、`External`、`Unit` 对应采购组名、上游稳定分组 ID 字符串（无 ID 时留空）和正数单位。先核实上游分组和实测历史。
- `Models` 按本地模型名索引，覆盖全部模型，最多 8 个。每项包含已绑定候选 ID `Target`、采购表达式 `Price`、同组同模型同类型的启用模板渠道 ID `Template`、模板全部路径去重排序后的数组 `Paths`。支持 Gemini、OpenAI、Anthropic 文本渠道，路径限 gemini、/v1/chat/completions、/v1/messages、/v1/responses。只追加简单路由并保留模板限制。
- `check` 不发布。 `run` 自动签名，绑定基础版本及渠道摘要，通过私有准入套接字进入原加密部署队列。仅协调机验证签名。保留账号 1 为现有部署表的权限担保人，机器操作以 `backup.<渠道 ID>`、命令摘要及私有签名记录区分。发布和回滚检查完成后最多一小时内按路径各探测一次，成功后事务启用。中断先核对命令 ID、队列、渠道和探测记录，勿盲目重发。历史签名不能替代新命令。
- 本机私钥 `~/.config/starlace/backup_ed25519` 仅签名。vps 受保护状态目录下的 `backup-signer` 为 OpenSSH allowed_signers 格式，主体为 `backup-channel`。仅放置公钥，文件权限 0600。移除信任文件即停止新请求，已入队的发布由控制器接管。签名记录在同目录的 `backup-events/`。不得把签名密钥加入 SSH 登录授权。
- 控制器通过三机排空和回滚验证后，随过期 Web 回收同一代已停机、未被保护的 HA Worker 容器。保留审批、配对记录、共享产物、基线、当前代和回滚代。

### 接流和 Worker 交接前的配置检查

三机安装同一提交的 `trio_*.py`。更新检查脚本时先同步节点侧、最后更新控制端，全程持锁并避免交叉发布。新控制端要求节点明确返回配置校验结果，旧节点的普通成功响应无法接流。不得用旧队列或手动切路由绕过检查。

#### 后台自动发布

Root 登录后台的「系统信息」后，在「部署配置」中按项修改规则、查看历史或替换凭据。「系统配置」继续热同步商业、库存和告警目标。新增接口仅接受浏览器会话，查看单项明文与提交修改均须重新验证，验证仅适用于本次请求。不要把凭据放进普通规则。密钥历史只保留动作和结果，明文不进入查询缓存。更换会话签名密钥将使原登录失效。持久邮箱索引与钱包令牌仍使用原有存储密钥，独立于签名轮换。更换外部服务凭据时先确认新旧凭据可并存，替换不会修改供应商账号。

仅 vps 安装并启用同版 xingzhi-console.service。首次升级按下文 plan/publish 加仅含 base 的私有补丁迁移，自动封装控制密钥和原存储密钥。发布完成后启动服务。命令表只允许应用提交加密请求和读取元数据与加密回执。协调器核对当前版本和操作者，空队列时派生复用已批准镜像的强制清单，三机预留独立地址并在正式快照后写入。节点按新摘要预热，沿用切流、自然排空、单例交接和回滚验证。修改期间新旧代可能同时提供服务。用实例的部署摘要核实实际进度，失败时核对队列、摘要与服务日志，不手改发布状态。配置回退从历史载入旧值并重新验证，密钥通过替换操作回退。代码发布必须沿用最新配置摘要。更换协调器前同时保护数据库和 systemd 主机密钥。

启用双 Worker 后，协调器仍在 vps 解密请求。若本机为副本，协调器通过已锁定的节点会话将固定的状态更新或密封版本交给当前主库所在节点。写入时重新核对请求状态、有效期和管理员角色。禁止在副本上清理回执、在节点间传递解密密钥或重放请求。

双 Worker 换版时使用三机完整队列，源版和目标版均须为 mandatory，Worker、Sixoner reader 与各自 Web 同提交。由控制器在切流前预备两个停止的 Worker 和一个停止的 reader，替代旧版单机 stage 命令。两个 Worker 必须有各自的预留地址。配置变更使用独立容器名并保留上一代。三台 Web 切换凭据齐全后，依次停止备用和主用监督服务，等待自然退出并确认主库锁释放，再登记同一对新实例。只由监督服务按主库租约启动。最后交接 reader，核对心跳、唯一锁和唯一订阅。回滚使用同一流程反向交接。若交接中断，先核对两端实际角色、容器、租约、锁与 running.completed。主库身份不变且能证明状态时才用 recover 重验并续接，禁止手改登记文件或强启任务。

#### 计费、登录与凭据

带 `xingzhi.catalog=postgres-v1` 的镜像要求清单固定 `catalog_sha256`、`routes_sha256` 和 `billing_sha256`。Web 和 Worker 从 PostgreSQL 的 `starlace_config.catalogs` 加载同一不可变版本，覆盖路由、采购价、采购规则、额外输入、历史数据、模型名单及注册和登录开关。应用账号只能读目录。独立 reader、FDE 和基础设施凭据不属于该角色包。旧版本仍需原文件用于回滚。

1. 各机安装同版脚本和 `xingzhi-catalog.service`，启用开机恢复。先核对 /run 是 tmpfs、systemd-creds 主机密钥已建立。中心密文在 `starlace_config.vault`，依赖 vps 主机密钥。须另行保护该密钥与恢复材料，单独恢复数据库无法解密。不得将密钥、解密输出、配置正文写进命令、Git、清单、日志或工作站。
2. 在 vps 的 rollout-trio 目录执行 `python3 -IB trio_catalog.py plan SHA`，首次从线上健康旧代导入。以后改配置或轮换凭据用新提交，plan 和 publish 均加 `--update /run/私有补丁路径`，仅 root 0600。补丁 JSON 的 base 为原目录摘要，files、settings、env、mail、worker 按键覆盖，open、ses_hosts 整体替换。files、mail 和 worker 的值为原文件文本。不要在线改写已发布版本。轮换前确认旧版并存及回退兼容性。
3. 使用返回的三项摘要审批，mandatory 为 true，Worker 与 Web 同提交。按下文冻结空队列并取得正式快照后，在 vps 执行 `python3 -IB trio_catalog.py publish 清单ID`。该命令自行持锁、校验快照、写入并回读、通过受限节点通道按角色分发。核验旧代后 resume，再创建候选、交接。失败先检查状态。已入库但分发未完成时可按下一步补齐。
4. 复用配置时沿用三个摘要。已加入受管拓扑的替换节点先就绪主机身份、网络、节点模板、发布服务及审批。空队列下在 vps 执行 `python3 -IB trio_catalog.py provision 清单ID`，无需复制业务配置或凭据文件。各机只读挂载对应角色的内存目录。Web 不挂载告警凭据和邮件维护文件。重启时服务从本机密文恢复。校验挂载、密文一致性、实例心跳 catalog_digest 和原有健康指标后接流。增加第四个身份还需单独更新拓扑和容量策略。

#### 商业与库存

镜像标签 `xingzhi.runtime=postgres-v1` 的 Web 和 Worker 必须成功加载 PostgreSQL 的 `runtime_revisions` 最新版本。新增 Web 不再分发商业、库存开关、来源、话题或 Bot 凭据。已有告警凭据的主机必须验证 Web 的空文件遮挡。Worker 保留两个只读 Bot 凭据文件，文件中的旧群号仅供旧版使用。仅有 runtime 标签的旧代仍按原方式提供邮件、计费与连接配置。无此标签的回滚实例继续执行下表的全部检查，保留其依赖的旧文件。

首次迁移用强制清单，在三机完成审批、旧机空队列冻结并按下文执行正式 snapshot 后，持旧机网关锁在 rollout-trio 目录执行 `python3 -B trio_runtime.py 清单ID`。只允许从当前健康的旧 Worker 导入并回读第一版，禁止带入令牌。成功后核验旧代并 resume，再预备新 Worker 和入队。升级完成前不要在后台修改配置。

Root 在系统信息的系统配置中编辑。保存与同步任务一起提交，约每三秒检查。节点启动失败不接流，运行时重载失败保留上版。实例心跳和进程私有目录 runtime-revision 记录版本。历史仅追加，界面可载入最近 30 版重新发布，仍须覆盖所有已接管平台。改动已接管平台的身份须另走交接流程。应用版本回退前核实旧文件与当前业务配置兼容。

旧版检查如下。

| 角色 | 必需配置 | 生效时机 |
| --- | --- | --- |
| Web 和 Worker | `STARLACE_COMMERCE=true`，`STARLACE_COMMERCE_FLAG=/data/commerce.enabled`，文件内容为 `true` | 请求时读取 |
| Web 和 Worker | `/run/starlace-email/inventory-enabled` 内容为 `true`，不设置 `INVENTORY_ENABLED` | 启动时 |
| Worker | 同目录 `inventory-sources.json`，使用 [库存来源格式](../balance/README.md)，覆盖数据库中所有 live 平台的渠道、账户、单位和模式 | 约一分钟重读 |
| Worker | 同目录 `inventory-alert.json`、`text-alert.json` 和各自的 `.topic`，库存与运营分开投递 | 启动时 |

使用 `trio_stage.DATA` 和 `MAIL` 中当前节点的挂载目录。文件归 root 独占、权限 0600，使用普通文件，禁止符号链接和多重硬链接。原子写入并保留真实写入时间，不能通过回填旧时间戳绕过启动检查。库存使用默认来源和告警路径，运营使用 `TEXT_ALERT_ENABLED=true` 和 `TEXT_ALERT_FILE=/run/starlace-email/text-alert.json`。库存话题必须匹配目标群，运营话题按发送器规则覆盖旧群。只给需要发送的角色分发凭据。主机名、数据连接地址、代理和只读掩码按角色校验。

在各机发布锁内使用 `trio_stage.py check HOST ID` 检查运行实例，在 vps 使用 `trio_jobs.py verify ID` 核对 Worker。新 Worker 先执行 `trio_jobs.py stage ID`。来源检查只读查询 PostgreSQL 的 `inventory_platforms`，拒绝空基线、遗漏、降级和错绑。确需变更账户或退出 live 时先按库存接管流程完成核对。缺失启动配置时先补齐再安全轮换，禁止强停或自动重发未知投递。交接后在 vps 运行 `xingzhi-release verify`，再核对两条线路的钱包档位、各平台新采样和告警投递次数。

### 网络异常与离线发布

三机运行 `xingzhi-network.timer`。每约 10 秒并行探测另外两机的公网和 wg-xzha 地址，每条路径发 3 个包，记录丢包数、平均 RTT、握手年龄、网卡收发包速率、丢包及 TCP 重传速率。每台的私有 trio 状态目录下 `network.json` 为本次采样，`network-history/` 按 UTC 小时编号保留 7 天。旧 VPS 的发布巡检收集同伴摘要，发布告警服务按固定类别去重通知。公网异常只告警。仅旧 VPS 在 `network.enabled` 存在时自动行动，删除此标记会停用新自动动作，不改变现有隔离。

启用网络监控后，冻结期间保留旧 VPS 的 xingzhi-release.timer。每次 tick 分别读取对端网络摘要，已隔离时只读取 Contabo。单个对端离线或锁忙时保留原采样时间，其他对端继续更新。冻结期间汇总不更新 last-ok，不改变队列或分流。各节点网络告警以该节点晚于告警的新健康样本恢复，发布冻结告警单独保留。

两个主节点须互通且各自连续 3 轮对 vps-1 的数据隧道全丢包。主节点健康、审批及路由核验通过后，控制器只阻止到辅助节点的新连接，两端验证 7、3。已开始交接、冻结或人工隔离不自动绕过。重连须在隔离后等待至少 300 秒，三机各自连续 300 秒数据隧道无丢包、平均 RTT 不超过 150ms、握手不超过 180 秒，采样间隔异常或重启重新计时。补齐版本、验证旧端排空和新端健康后再开放两端，复验 7、3、1。恢复失败重新隔离，切换凭据不完整时冻结等待核查。

1. 正常接流时旧 VPS 执行 `xingzhi-release reserve-aux`。核验当前代后由辅助节点在网桥地址锁下预留一个可用地址及端口，实测数据服务。正常版本在通过回滚验证后自动更新预留。禁止手填推算地址。签发工作站专用密钥位于 `~/.config/starlace/aux-release-v1`，仅旧 VPS 和辅助节点安装 `aux-signers`（operator 加 OpenSSH 公钥），私钥不离开工作站。
2. 已确认隔离且队列空闲时可发布一个兼容的 Web 后继版本。无数据库迁移，保持 jobs、路由、采购摘要不变。仍须核验最新 main、干净测试、生成版本号和镜像，两主机按常规 reserve、审批、create、archive。清单中辅助节点使用旧 VPS 的 `aux-slot`（base 必须等于当前清单 ID）及对应容器名。
3. 仅在核对两主机已批准的清单、镜像 ID、二进制和旧 VPS 受管 image 归档的 SHA-256 与字节数后，工作站执行 `python3 -B ops/rollout/trio_offline.py MANIFEST BASE_ID ARCHIVE_SHA256 BYTES ~/.config/starlace/aux-release-v1`，将标准输出以 0600 放到旧 VPS 的 trio 状态目录 `permit-新清单ID`。仅签 Docker 镜像归档，不传运行配置。执行 `xingzhi-release enqueue-offline /var/lib/xingzhi-release/trio/approved/新清单ID`，核对两端交接和排空凭据。已在三机预备完成后才掉线的排队版本继续使用既有审批。
4. 网络稳定后由控制器经受限节点会话传送同一归档，辅助节点验证签名和内容、复查预留、执行原有创建及备份预检。禁止手动跨过隔离。三机接流、排空和回滚验证完成后才可继续下一批。辅助节点缺配置、预留失效、切流途中失锁或恢复未确认一律先核查。

### Web 数据库连接

Redis 发生 Sentinel 自动切换后，历史归档保留原目标，不能按归档把代理切回旧主。核验归档时仅允许两台主力的受管 Redis 地址，同时用指定摘要的 redis_guard.py 确认多数票、主节点身份、有效副本和租约，再校验本机任期、过期保护定时器及运行代理的实际目标。更新守护脚本时需复核并同步校验摘要。其他归档成员仍逐字节核对。

三机将同一发布提交的 `pg_keepalive.py` 安装在 `/opt/xingzhi/rollout-trio`，由 `xingzhi-pg-keepalive.timer` 每 10 秒执行同名 service。仅 Linux amd64，验证 xz-data-pg.service 的进程、可执行文件及 cgroup 后，用 pidfd 临时引用该进程的 PostgreSQL 出站套接字，开启 30 秒空闲、10 秒间隔、3 次探测的 TCP 保活。不要重启共享代理。核对单元日志、代理 PID 和出站 keepalive 计时器。停用 timer 后已设置的套接字随连接自然释放。

受管 Web 的 PostgreSQL 主库及独立日志库各用 pgxpool 管理物理连接，按 SQL_MAX_OPEN_CONNS 限额，空闲连接受总数和 SQL_MAX_LIFETIME 限制。外层 database/sql 不保留空闲连接。取连接最多 5 秒，每条 SQL 最多 15 秒，跨语句事务保留调用方生命周期。主节点迁移及后台任务不套用 Web 时限。写入结果不明确时先核对持久化记录，禁止盲目重试。Web pool 日志中的 waits 包含按需建连，结合 wait_ms、timeouts、busy 和发布预留判断是否需要扩容。CLOSE_WAIT 告警不构成排空证明。

### Web 计费文件

三台 Web 的 `TEXT_BILLING_SHADOW_DIR` 目录均须为 root 独占，包含同一套已核验的 `routes.json`、`purchase.json`、`extra-input.json` 和 `procurement.json`。新建节点时从健康节点核对并同步这四个文件，勿复制读取密钥或请求记录。创建前和切流前检查计费文件，新归档保存四份文件。Contabo 最早的两份归档保留原摘要，缺少的三份文件按恢复时的 SHA-256 校验。变更这些文件前须先处理依赖旧文件的回滚版本。仅检查 `/api/status` 无法验证计费是否可用。

切换路由时保留旧文件，在三机原账本目录各写入同一份 root 所有、权限 0600 的 `routes-<SHA256>.json`。发布清单填写 `routes_sha256`（小写 64 位），新实例按摘要加载并归档该文件。使用版本化路由后，后续清单必须沿用这个字段或指定新的摘要。旧归档继续校验各自的文件。回滚及基线仍依赖的文件不可覆盖或删除。

### 版本化采购价与断流对账

变更采购价时将 jobs.worker 设为本次提交，在 vps 执行 trio_jobs.py stage 预备新 Worker。Worker 依据自身构建清单只读挂载与 Web 相同的两份价格文件，交接时核验实际挂载。后续仅更新 Web 时保留相同的价格摘要及 Worker 版本。旧版 Worker 回滚时保留原目录及挂载。

采购价更新时，在三台机器的 /var/lib/xingzhi-release/trio/billing/<摘要>/ 放入同一份 purchase.json 和 procurement.json，目录 0700、文件 0600、root 独占。摘要为文件名到文件 SHA-256 的映射经 trio_stage.encode 编码后的 SHA-256。清单 billing_sha256 固定该摘要，后续发布须沿用或更新。新实例只读挂载两份文件，归档保留对应内容。旧实例和回滚版引用的文件不可覆盖或删除。

仅 vps 启用 xingzhi-upstream.timer，配套本目录的 xingzhi-upstream.service 和 trio_upstream.py。每 5 分钟核验当前接流实例并调用私有调度。#8 和 #37 每 15 分钟按北京时间汇总客户端断开且结算完成但采购用量为估计值的消费日志，等待 2 分钟再处理。15 分钟内 10 笔立即提醒，调度心跳过期恢复原提醒。渠道当日请求数与上游密钥汇总口径可能不同，差额不能归给单笔。Kumo 仅提供当日汇总，跨日后上一日可能不可用。

逐笔终账仅接受经运营核实的、来自对应密钥的最终账单。在 vps 的 TEXT_BILLING_SHADOW_DIR 下创建 root 独占的 disconnect-bills 目录（0700）。通过原子改名提交 0600 的 JSON 文件，文件名为 UTF-8 字符串 `渠道数字/上游请求ID` 的 SHA-256 小写十六进制加 `.json`。字段为 Channel（8 或 37）、Model、Ref（上游 X-Request-Id）、At（Unix 秒）、Final（true）、CostCNY（已核准的人民币成本十进制字符串）。仅唯一匹配的单次尝试产生 .matched 独立核账回执，亏损另报。没有逐笔编号禁止按时刻或日总额猜配。保留原消费日志和客户余额。冲突文件保留人工处理，检查 xingzhi-upstream.service。

### 迁移前快照

旧 VPS 仍是唯一发布控制端。vps-contabo 在 PostgreSQL 16 同步副本上运行 `xingzhi-trio-pre-migration@.service`，只导出星织 new_api，复用该机的日备导出器和 age 公钥，无需 R2 写入凭据。辅助节点故障时仍要求旧机主库与 Contabo 同步副本同时健康。角色变化、主库重启、时间线不一致、回放未追平、不受支持的 unlogged 数据、审批不符或快照损坏均阻止此次迁移。

- 将 `trio_snapshot.py` 随控制器代码安装到三机。仅在 Contabo 安装上述模板，加载单元后由受限发布命令按批次启动，不能设为周期任务。主库记录 WAL 刷盘位置和进程启动时间，副本追平后导出一致视图，在内存盘完整读取归档，加密落盘并复核摘要。控制端在收到回执后再次核对主库和副本身份及水位。
- 日常涉及数据库结构或数据迁移的清单必须设 `mandatory: true`。预热前自动校验快照。失败后保持冻结，不可绕过。人工迁移先冻结空队列，核实两端均已批准最新提交的迁移清单，在旧 VPS 执行 `xingzhi-release snapshot /var/lib/xingzhi-release/trio/approved/<清单ID>`，成功后方可执行对应迁移。快照命令本身不执行迁移。控制器和副本永久保存正式回执。重试会复用同一有效请求，过期时须取新水位。
- 在旧 VPS 执行 `xingzhi-release snapshot-drill` 可用已上线的清单验证完整链路，不修改队列或轮换正式快照。演练需要没有待发、切换或待排空的版本。在 Contabo 的 `/var/lib/xingzhi-trio-migrations` 下，official 保留最新三份加密归档，drill 单独保留最新一份，两者按各自序号保留回执。vps-1 上旧的历史记录和归档独立保留。
- 恢复前在受控环境检查回执、SHA-256、age 身份与明文摘要，再用匹配的 pg_restore 恢复到独立空库。确认序列、数据、索引、约束和迁移边界后再作恢复决策。不得在生产库做破坏性恢复试验。

### 发布告警

旧 VPS 保留发布控制权和所有实时发布异常的发送权。Contabo 只负责心跳失联接管、持续未确认和恢复通知，绝不回放旧机的告警，也不读取或写入发布队列。即使两机在私网分区时都能上网，同一事件也只有一个发送者。心跳中断不能证明旧机整机离线。失联时禁止发布，最后一份观测仅供定位。

- 两台主力安装同一份 `trio_alert.py` 到 /usr/local/libexec/xingzhi-trio-alert.py，`xingzhi-trio-alert.conf` 放入 /etc/sysusers.d，用 systemd-sysusers 建立专用无登录用户。旧 VPS 保留 `xingzhi-trio-alert.service` 和同名 timer，使用 LoadCredential 读取现有系统告警配置和发布记录。Contabo 只启用 `xingzhi-trio-alert-standby.service`，通过 LoadCredentialEncrypted 读取本机绑定的 telegram 与 telegram.topic。两端均只允许该话题，不能回退到默认群。vps-1 不参与。
- 先按私有运维记录核验 WireGuard 对端、时钟同步和专用防火墙服务。仅放行旧机告警用户通过 wg-xzha 到 Contabo 私网监听地址的单向 UDP 19438。两端规则必须位于宽泛的连接跟踪放行之前，禁用其他来源。心跳只带时间、已校验的版本、固定状态码和成功巡检时间，不含日志、队列内容或凭据。先核实两端 `--probe` 和旧机 `--check`，然后核验旧机每 30 秒发出的心跳及备机持久状态 watch.json 的更新时间。
- 备机 120 秒未收到有效心跳后独立通知。已确认的接管仅报一次。须有连续心跳且同版稳定至少 25 秒，重新稳定后有新的成功巡检，才发绿色恢复通知。持续来包两分钟仍未确认成功，只报监控链路恢复并重新监测中断。若任一主力离线，仍禁止发布。不要因收到绿色消息自动解冻队列。
- 两端独占各自的状态锁，投递前持久化事件。连接建立前失败、明确拒绝和限流才退避重试。回执未知或发送中断保留 uncertain 标志，人工核对话题，切勿清空去重记录或盲重发。接管未确认且仍失联时 30 分钟后发持续异常提醒。回执不明可能漏报。原有发布异常通常每 30 分钟提醒，排空类每小时提醒，涵盖三节点持锁、巡检、冻结、回滚、交接、隔离、容量、快照和旧代排空。
- 容量不足时，用 `xingzhi-release status` 查看 `capacity_history` 最近 32 次失败采样，或在发布服务日志中查找 `capacity {`。每次记录时间、目标提交、操作、关联事件下标及所有不足项。CPU 余量按可用核数减一分钟平均负载计算，单位为毫核。内存、磁盘使用 MiB，端口统计 20000 至 29999 范围内的空闲数。PostgreSQL 和 Redis 按全机群预计连接数与预算比较，包含候选实例、公共预留及隔离节点的离线预留。相同等待期间仅实测值波动沿用 30 分钟提醒间隔，节点、资源或阈值变化会重新提醒。
- `--check` 只读本机状态，`--probe` 只查机器人及群权限，均不发送消息。`--test` 需要授权后单次执行。用 journalctl 分别查看两台告警服务，核对心跳时间、最新巡检和未确认状态。断网演练仅阻断独立演练进程的测试端口并记录模拟投递，禁止使用生产凭据或切断数据库、发布和业务链路。回退时先停备机再还原旧机脚本和单元，保留告警状态，最后撤下专用规则。

## 以下为双节点历史参考

本目录提供独立的发布控制器。现有网关不设置 `GENERATION_CONTROL_DIR` 时不会启动私有回收接口。首次迁移前继续使用现有双节点发布规则。切换控制器前先停止旧的发布调度，保留两端原发布锁。

## 生产验证账号

生产验证统一复用已标记 `is_probe=true` 的 `starlace-probe`。先核对唯一标记、用户名及普通用户角色。查不到或不匹配时停止，不得临时创建、注销或删除账号。账号空闲时保持禁用，按批准的测试范围和预算临时启用，使用短期、限额、限模型的独立密钥。结束后撤销测试密钥、禁用账号并核对用量增量，保留实际消费和审计记录。正常用户列表和用户排行排除专用账号。仅超级管理员可在用户管理的状态菜单选择「测试账号」查看和管理该账号，全站用量和成本仍计入。

## 隔离验证

在仓库根目录执行以下命令。

```sh
go test -race ./cmd/generation-router ./pkg/admission
python3 -B -m unittest discover -s ops/rollout
ops/rollout/rehearse.sh
```

最后一条使用本机 Docker 和固定摘要的 Caddy，容器不连外网。两套入口都使用本目录的 Caddyfile。测试覆盖三代 HTTP 测试服务、10 条 SSE、两轮切换、新版 503、回退、静态资源与队列冻结。Go 测试还检查 WebSocket、取消、状态冲突和回收时的请求竞争。演练不连接生产 Tunnel 或数据库。

## 首次迁移边界

1. 在两端备份部署配置、Caddyfile、入口映射和运行数据配置。核实两个入口和原有 FDE 路由、Tunnel 副本、单节点承载余量、数据库和 Redis 的可用预算。只有一个 master 运行后台任务。保留原 master，验证它从两端业务流量摘除后仍正常执行任务。不得启动第二个 master。需要更换 master 或迁移数据库时单独安排兼容升级。
2. 从已核验的远端干净提交按根目录版本规则构建 Linux 网关、静态资源和 `go build ./cmd/generation-router`。网关镜像必须带完整 revision 和 version 标签。将本目录的 Python 文件放在两端 `/opt/xingzhi/rollout`，仅部署用户可写。节点使用 Linux、Python 3.12+、Docker Compose、flock 和 ss。控制机使用同一受保护的本地目录、Git 和 SSH 别名 vps-1、vps。
3. 预置与原版行为兼容、含回收接口的基线。各代必须有独立端口、节点名、临时目录和足够的网络权限。检查新容器 IP 到数据库、Redis、上游和 WireGuard 的连通性。禁止为通过检查扩大数据库网段授权。保留现有受控挂载。节点池上限须计入所有应用、热备、后台进程和其他数据库用户。先做单节点负载测试。
4. 每台通过本目录的 systemd 单元运行本地转发器，设置 `/etc/starlace/generation-router.env` 中的 INITIAL_PORT 为基线工作实例端口。首次启动前单独启动并验证两台基线实例。转发器固定监听 127.0.0.1:19333，状态目录为 0700。持久化的活动端口优先于初始端口。禁止直接重启仍服务连接的转发器。
5. 在两端原 Caddy 的网络命名空间并行启动新 Caddy，使用独立数据目录与本目录的 Caddyfile，监听回环 4333。RELEASE_PRIMARY 和 RELEASE_SECONDARY 按机器身份分别指向新机与旧机的转发器。另建受限的 WireGuard 和 Unix socket 转发通道，保留原通道。仅允许受信任的 Caddy 访问转发器。新入口只处理主站，不得覆盖旧入口的 FDE 监听。两端均须验证真实的 4∶1 配置和探测结果。
6. 在独立测试域名验证远程管理的 Tunnel 变更只影响新请求，现有 SSE 与 WebSocket 能传到结束。需要证实每个副本已采纳正确的源站地址。仅增加副本、使用同一个 Tunnel 令牌或单次探测成功都不充分。无法证明时在此暂停。首次切换只变更主站新请求去向，保留旧入口直至所有连接自然结束。首次迁移与 FDE、Tunnel 管理不由 release.py 自动执行。

## 主站镜像构建

在已核验的干净发布工作树中，沿用根目录规则生成的 `RELEASE_SHA` 和 `RELEASE_VERSION`。前后端构建和测试完成后，传入已核验的 Linux amd64 程序路径。只构建一次，将同一份归档分发到双节点。

```sh
ops/rollout/build-image.sh "$BINARY"
docker image save -o "$ARCHIVE" "xingzhi:$RELEASE_VERSION"
shasum -a 256 "$ARCHIVE"
```

两端核对归档 SHA-256 后执行 `docker image load -i "$ARCHIVE"`，核对镜像 ID 和程序摘要，再用本次提交的 `stage.py` 预置。首次使用前同步两端发布脚本。旧版差分脚本不可用于打包，禁止从历史网关镜像追加程序层。

根 Dockerfile 的 `prebuilt` 和默认源码目标共用固定摘要的 Debian 运行环境。首次构建需要访问基础镜像和软件源，后续可复用运行环境缓存。打包和预置均校验基础层与总层数。更新基础镜像或运行依赖布局时，重新验证连续两次构建仅最后一层不同，再同步调整 `stage.py` 的校验值。旧实例回退仍使用原镜像。

## 发布记录和容量

私有控制目录权限为 0700，禁止放入 Git。每个 `approved/<完整提交 SHA>` 是受信任发布者审核的 JSON 文件，内容须与入队清单完全相同。仅对已经核验测试、配置、镜像、静态资源、双向数据兼容性和授权的提交生成。移除文件即阻止后续授权检查。不要在清单中放密钥。

- `sha`、`version`、`digest` 分别为完整提交、统一发布版本和 /new-api 的 SHA-256。
- `ports` 是按 vps-1、vps 顺序排列的两个整数，范围 20000–29999。跨主机也使用不同的端口，避免节点重名。每代使用新端口。
- `assets` 从所有新哈希文件的 /static/ URL 映射到 SHA-256，至少包含入口脚本。两台都完成发布前置校验才允许切流。只允许不可变公开资源，冲突时停止。
- `compatible` 列出允许与该版本共存且可以安全回退的完整提交。需要顺序执行的迁移标为 `mandatory: true`，禁止自动覆盖。单独完成迁移和兼容性验证。
- `capacity.json` 的 `nodes` 按上述顺序给出两组下限，键为 cpu_milli、memory_mb、disk_mb、ports。CPU 使用逻辑核数减一分钟负载的估算值。budget 和 reserve 各含 sql、redis 两个连接数，分别为可用总预算和额外预留。控制器会另行计入运行实例和候选实例。按实测单机容量、其他服务峰值及回退需求设置，禁止直接使用数据库最大连接数作为应用预算。

## 操作与恢复

新发布先同步已核验提交的 `stage.py` 和 `gateway_pool.py` 到两台机器。生成唯一清单前在主节点选址，将命令返回的地址原样写入 `primary_ip`。不要递增旧地址或在审批后改写清单。

```sh
primary_ip=$(ssh vps-1 "cd /opt/xingzhi/rollout && python3 -B stage.py --select-ip $RELEASE_SHA") || exit 1
```

- 网关按 `br-xingzhi` 专用网桥和 `172.30.43.0/24` 内网边界接入，仅访问 `10.79.43.1` 的 TCP 5432 和 6379。网关从 .20 至 .254 选址，低位地址留给基础服务。选址用于防止冲突，不逐个 IP 授权。保留 PostgreSQL 原有角色、TLS 及 SCRAM 约束和 Redis 认证。支付写入角色仍限支付容器。新服务接入该网桥后可连接上述端口，须先确认其可信。旧节点继续使用 WireGuard。
- 主机在私有锁内排除发布记录、Docker 网络端点和所有保留容器，包括尚未启动、已停止和待回滚实例。同一提交可以重取地址续期，预留 30 分钟。创建完成后由容器保留地址。只检查不预留时用 `--check-ip` 代替 `--select-ip`。
- 选址和主机预置各用一次临时容器的网络命名空间，分别验证当前和候选镜像所在网络。探针只运行 sleep，不挂载业务目录。宿主机用现有连接配置执行两次只读 `SELECT inet_client_addr()` 并核对来源，再执行 Redis PING。检查失败时原服务继续接流。检查地址占用、准入及连接配置后重试，禁止放宽网段或跳过检查。
- 若预留过期，重新选址并比对清单。地址变更时须重新生成清单、核验两端一致性后再审批。池耗尽时确认旧版本自然排空、保留策略和并行发布状态，禁止手动删除回滚容器腾挪地址。

每台镜像预加载并核对后，在相应节点持有原发布锁执行 `python3 -B stage.py MANIFEST HOST --sql-limit N --redis-limit M`。该命令只创建停止状态的实例，使用本机 Compose 环境。保留旧容器供回退。切换前再次核验两端备份、配置与容量。

在控制机的 Git 工作树中使用 `python3 -B ops/rollout/release.py STATE COMMAND [MANIFEST]`。

- initialize 只在首次迁移核验通过后执行一次，参数为当前基线清单。
- enqueue 接受获准的 main 最新清单。被覆盖的等待版本记入日志。watch 每分钟检查一次，tick 仅执行一轮。控制机必须保持在线。将标准错误接入受控告警收集器，验证告警到达后才能启用无人值守。status 输出本地记录。
- 切换时同时持有双机锁，暂停目标机的主动健康探测响应，两个入口都确认新请求只到对端后切到新实例，再恢复并验证分流。只有两台都确认同一产物才计为上线。旧连接独立回收。保留回滚和基线容器及历史静态资源。已退役的更早版本按下节规则清理。
- 明确的持续健康失败触发冻结和回退。证据不足、锁丢失或状态冲突时停止并核对两台实际路由、容器和日志。不得直接编辑 journal.json 或强制关闭连接。发生部分切换且仍有 running 记录时先人工核对恢复，resume 只处理没有在途切换且两端健康的冻结状态。

## 生产镜像和发布备份保留

主站两端保留当前版、上一可回滚版和基线版。两台安装相同提交的 `node.py`、`retention.py`、`stage.py`、`gateway_pool.py` 和 `release_backup.py`，主机同步 `release.py`、`controller.py` 和 `background.py`。使用现有 `xingzhi-release.timer`，无需另设清理任务。

- 新版本上线后，等双机自然排空、后台交接完成且队列空闲。协调器持有两台发布锁和记录锁，核对回滚授权、兼容性、容量和基线身份，逐台预热上一版、核验程序摘要、版本和静态资源，再正常排空。验证备用 Worker 的镜像与配置，保持停止。线上流量一直由当前版承接。
- 只处理控制器明确记录的更早版本。两台先检查退役回执、旧端口、镜像引用、停止状态和历史资源，全部通过后按容器与镜像 ID 复查并删除。保留数据、静态资源和未入队的预置产物。禁止全局 prune。
- 每台 `stage.py` 在创建候选容器前导出镜像、清单、Compose、入口、环境和路由配置，写入 `/opt/xingzhi/backups/releases/<完整提交>-<归档 SHA-256>.tar`。目录 0700、文件 0600，归档含运行凭据，不得外传。传输用的临时镜像包在加载核验后移除，不再按临时脚本名另存发布副本。数据库、迁移快照和控制器维护记录单独管理。
- 两端均校验三份保留归档的完整性和清单。任何一份缺失、内容变化或存在重名时暂停清理。旧镜像回收后，再次核对归档并仅删除已退役提交对应的受管文件。不会按时间清扫上层目录。
- 通过 `xingzhi-release status` 查看 `obsolete` 待清理清单以及 `retention_verified`、`backups_verified` 对应的当前提交。验证失败不开始删除，按既有巡检机制报告。中断后下次巡检重新核验并补齐。冻结、切流、排队或仍有请求时允许暂时超过三版。

## 星织入口原地迁移

线上 Tunnel 的目标仍为原网络命名空间的 127.0.0.1:3333。无需修改 Cloudflare 配置或重启副本。此路径替代首次迁移第 6 步中的远端配置变更。用 `unshare -n python3 rehearse_ingress.py` 分别在两台内核的隔离网络验证，只有通过后才能操作。不要在宿主网络直接运行演练。

- 两端 4333 的并行入口与原入口使用相同的主站后端身份顺序，新建独立的 WireGuard、Unix socket 通道接入本地转发器。基线端口 22000、22001 转向原网关，清单标记 `baseline: true`。禁止把基线重新排队或自动停止。完成后台交接前由原 master 负责后台任务。
- 首次迁移逐入口执行。临时规则只匹配该入口网络命名空间内本机到本机 3333 端口的 TCP 初始 SYN。确认新建连接走 4333，原 3333 连接和相关长流全部自然结束后，才可更新原入口上游，并保留 FDE。回切时仅移除集合中的端口元素，保留映射直至并行入口连接排空。禁止直接删除仍有连接的 NAT 链或重置连接跟踪。控制器从两个真实 3333 入口探测。任何步骤无法证明安全则暂停。
- 候选清单额外指定 primary_ip，使用独立分配的主机地址。主机端限制为指定网桥和内网子网来源，只继承原网关的数据库角色、认证方式和端口。不得复用仍运行的容器地址。旧机沿用 WireGuard 出口。预留单机承载和共享连接容量。

## 基线冷备

后台交接后，主机以 background-enabled 为准保留已停止的原 master。旧机首次转冷备前仍要求原副本在线健康。日常巡检不启停基线，不删除基线清单、容器、镜像或备份。

旧机只做一次人工交接。先备份两端配置和脚本，持双机发布锁与记录锁，确认队列空闲、后台独立健康、上一版非基线且双机回滚和备份验证通过。核实两端入口只向当前版分流、旧端口和代理链无连接、转发器无基线在途请求，旧容器没有 HTTP、SSE 或 WebSocket 连接。不能证明排空时暂停。按完整容器 ID 禁用自动重启，正常停止（无限等待），核实退出码为零且无 OOM 后，将完整 ID 原子写入旧机 /opt/xingzhi/.cold-baseline（root 所有、0600）。双机核对归档身份、路由及健康，再确认定时巡检通过。

冷备供人工灾难恢复。恢复前在双机锁下核实数据库与后台兼容性、地址占用和入口配置，另行安排交接。不要直接启动旧 master、删除回执或绕过巡检。日常回滚继续使用上一已验证版本。

## 生产巡检与发布记录

迁移后，唯一可写记录在 vps-1 的 /var/lib/xingzhi-release。不要从笔记本运行旧的 tick、watch 或 enqueue。两端继续使用原网关锁和 node.py。主机本地获取发布锁，旧机仅接受来自主机 WireGuard 地址的专用密钥，authorized_keys 使用 restrict、from 和强制命令限定为持锁的 node.py。主机从可信通道固定旧机主机公钥。私钥和审批文件不进入仓库。

主机用仅管理员可读的 main.git 裸仓库从公开 origin 获取 main 历史，保留所有可回退版本的祖先关系。/opt/xingzhi/rollout 中的脚本单独从已核验提交安装，不自动执行拉取的代码。将 xingzhi-release 安装到 /usr/local/sbin，服务和定时器安装到 /etc/systemd/system。先验证记录、两个入口、两台产物和锁，再启用定时器。单次任务退出约 90 秒后再检查，不并行启动第二个巡检。

- 查看发布状态用 `ssh vps-1 xingzhi-release status`。查看巡检和告警用 `ssh vps-1 journalctl -u xingzhi-release.service -n 30`。last-ok 记录最近成功时间和提交。主机不可用期间自动调度暂停。
- 预置并核验两个候选后，将审批清单放入主机私有目录的 approved/完整提交SHA。使用 `ssh vps-1 xingzhi-release enqueue /var/lib/xingzhi-release/approved/完整提交SHA`。无需手动启动本机任务。
- 冻结后先核验两台实际状态，再按上文恢复规则使用 `ssh vps-1 xingzhi-release resume`。切换控制机前先停止定时器，等待在途任务完成并持锁转移最新记录。禁止从旧快照启动第二个控制器。

### 发布告警

vps-1 上的 xingzhi-release-alert.timer 每 30 秒独立检查巡检结果。将 release_alert.py 安装为 /usr/local/libexec/xingzhi-release-alert.py，配套 service 和 timer 安装到 /etc/systemd/system。启动前预建同名无登录系统用户 xingzhi-release-alert，便于系统总线识别查询服务状态的账户。DynamicUser=yes 会沿用这个已存在的账户。服务通过 systemd LoadCredential 读取发布记录快照、最近成功时间和 Redis 告警已使用的 Telegram 凭据，无需 Redis 权限。消息只包含事件、版本和北京时间。

发布锁冲突仅在首次握手前由 `flock -n -E 200` 明确返回 200 时认定。同步双机 `node.py`，主机更新 `release_alert.py`、`xingzhi-release` 和 `release.py`。旧机还需将发布专用密钥原强制命令中的 `flock -n` 改为 `flock -n -E 200`，保留原有来源地址限制、restrict、锁路径和固定 node.py 命令。未更新时旧机占锁仍按未确认告警。不要将普通退出码 1 或 SSH 断连当作锁冲突。

首次占锁时巡检返回 50，Telegram 静默等待下轮，不更新 last-ok 或发送恢复。主机在发布状态目录以 lock-busy 标记上一轮占锁，连续第二轮起按本轮节点返回 46 或 47 并提醒。其他巡检结果清除标记。冻结、定时器停止和超过 6 分钟未核验的告警始终优先。备用实例核验失败返回 48 或 49，在主机巡检日志搜索 `standby verification failed` 查看安全的失败原因或函数、行号和异常类别。

除排空超时外，同一版本的相同异常每 30 分钟提醒一次，恢复后通知一次。发送失败时保留原通知状态，下轮重试。检查失败可查看 `journalctl -u xingzhi-release-alert.service`。主机本身离线时，此机的告警也会暂停。

排空告警独立于巡检故障。以发布记录中双机切换完成或回滚完成的时间为起点，按旧版本计时，排除基线。等待满 30 分钟仍缺少停止回执时，下一次检查通过 Telegram 报告版本、等待时长和未确认节点。每次成功提醒后间隔一小时再提醒。收到该版本双机退役完成记录后仅对已告警的版本通知一次恢复。重新接流的版本取消旧计时，不报排空成功。通知记录保存在告警服务状态目录的 drains.json。告警不干预发布、停机或连接。

### 双机互检

两台机器各自运行 xingzhi-peer@本机别名.timer。将 peer_alert.py 和 release_alert.py 安装到 /usr/local/libexec/xingzhi-peer/，把两个模板单元放在 /etc/systemd/system。每台通过 systemd 加载本机的 Telegram 凭据，目录仅限 root。轮换机器人凭据时同步更新两端。无需复制 Redis 密码、发布私钥或发布记录。

每轮结束约 30 秒后再探测。vps-1 走 WireGuard 检查旧机 14335，vps 检查主机 14334。直接请求对端路由的 /api/status，检查 HTTP 200 和 setup。无 HTTP 响应时尝试读取 SSH 服务标识，不执行登录。连续失败三次告警，从网关故障升级为连续三次不可达时另发通知，持续异常每 30 分钟提醒。连续成功两次后通知恢复。发送失败保留上次已送达状态，下轮重试。

通过 journalctl -u xingzhi-peer@本机别名.service 查看结果。两端互检不切流、不执行回滚，也不提供双机同时失联时的外部监控。

生产环境按用途隔离 Telegram 目标。主机 Redis、发布与互检使用 /etc/xingzhi-redis-alert/telegram，旧机通过 xingzhi-peer@vps.service 的凭据覆盖配置复用 /etc/starlace-watch/telegram。两份凭据的原群均为「星织系统告警」。不要用运营群的 text-alert.json 覆盖它们。

话题投递保留原凭据。系统监控通过 systemd 的 LoadCredential 加载同目录的 telegram.topic（旧机互检在覆盖配置之后加载），运营 Worker 和余额监控读取 text-alert.json.topic。文件只含数字，如 `{"chat_id":-1001234567890,"message_thread_id":2}`。使用同一私密群的不同话题。缺少文件则使用原群，配置无效或话题回执不符时视为失败。Worker 启动时读取目标，需在交接前完成配置。回滚到旧版 Worker 时该进程继续发往原群。旧机 starlace-watch 继续提供独立公网和网络探测，互检只检查对端网关及链路。

### 告警判定与更新

- 发布巡检的 41、42 退出码分别表示未确认主机、旧机的发布锁。只有任务已成功退出、last-ok 时间晚于上条告警且提交匹配当前版本时才报告恢复。新一轮启动、队列解冻、故障回滚均不能单独证明恢复。
- host_alerts.py 中的 evaluate、advance 分别替换主机 xingzhi-redis-alert 与旧机 starlace-watch 的同名判定函数。部署前备份并核验原程序，保留采集、凭据与投递逻辑。消息已含标题，发送时无需另加前缀。
- 运营群针对同一模型和最终渠道，在两台网关间共享失败计数。重试成功不单独提醒。滚动 5 分钟内累计 3 次可告警的最终失败才首次提醒，异常持续时在距上次提醒至少 15 分钟后的下一次失败汇总。恢复后再次触发仍须满足首次提醒条件和 15 分钟冷却期。统计从首次失败开始，仅含最终成功和可告警的最终失败。仅已提醒的故障在连续三次成功后报恢复，转到其他渠道成功不能清除首选渠道的故障。未提醒时 5 分钟无新失败即清空统计，已提醒的故障 24 小时没有新样本时过期，不发恢复通知。

### 上游日报与目录调度

主机在两个节点都支持私有调度接口后安装 upstream_tick.py 和 xingzhi-upstream.service、timer。仅在 vps-1 启用 xingzhi-upstream.timer。每 5 分钟通过当前接流主实例的 admission.sock 检查一次，切流期间跳过，执行中禁止回收该实例。沿用北京时间 9 点日报和 6 小时目录间隔。Telegram 投递和其他后台任务仍由原 master 承担。

首次检查在事务内锁定 upstream_snapshots 的 0 号行，已有同步租约时推迟。将上次尝试和日报时间复制到 -1 号行，0 号行的 attempt 与 quotes_at 设为 bigint 最大值以阻止旧任务认领。手动刷新与自动巡检共享新租约。用 systemctl status xingzhi-upstream.timer 和 journalctl -u xingzhi-upstream.service 检查版本和运行结果。回退至不支持该接口的版本时，先停用该 timer，等服务自然退出，核实原 master 正常且无同步在途，再用 psql -X -v ON_ERROR_STOP=1 -f restore_upstream.sql 在主库交还调度。若租约异常则停止核查。

发布探测按每个入口每轮 5 次执行。摘流后先等两个健康检查周期，恢复后等一个周期，再核实实际命中。HTTP 429 不能证明健康或故障。未开始切流时任务返回 43，保留上次成功记录，下一轮重试。切流中遇到 429 仍冻结核查。

### 独立后台 Worker

主机使用同一发布镜像的 NODE_TYPE=worker。独占原后台地址 172.30.43.2，启动前用 PostgreSQL 独立会话取得咨询锁 (193333, 1)。不监听 HTTP。主站接流实例仍是 slave，保留上游调度私有接口和 Sixoner 用量读取。数据库初始化、系统任务、渠道与凭据维护、订阅重置、邀请结算、支付补查、邮件维护、清理和运营消息发送由 Worker 执行。

首次交接仅在双入口验证通过后人工持双机发布锁执行。先用 background.prepare(live) 创建停止状态容器。确认没有旧入口连接、活动系统任务、在途对账、数据库事务或告警投递，备份配置和任务水位。禁用旧 master 自启动，使用无限等待的正常停止，核实退出结果和任务水位后，将首个支持 Worker 的完整提交号写入主机私有目录 /var/lib/xingzhi-release/background-enabled，调用 background.reconcile(live)。保留已停止容器。不得重建 Compose 网关。

此后服务器控制器在完成双机验证后检查并串行交接 Worker。停止信号封闭任务入口，等待已接任务结束。校验失败时查 xingzhi-release.service 和 Worker 健康状态。禁止直接并行启动、强杀或把旧版镜像当作 Worker。回退到首次接管之前须另行核对后台兼容性并人工交接，控制器不会自动启动旧 master。

Telegram 消息在发送前由 Redis 原子移至 starlace:alerts:unconfirmed，仅成功回执后删除。退出码 45 时核对该哈希中的消息及群内记录，已送达只确认移除，明确未送达才重新排队。无法确定时保留核查，不盲目重发。退出码 44 表示后台运行或版本验证失败。

## 数据库迁移前快照

在 vps-1 安装本目录的 migration_snapshot.py 和 xingzhi-pre-migration@.service，执行 systemctl daemon-reload。服务依赖主机现有的 starlace-r2 快照库和 age 公钥，仅备份 new_api。发布清单涉及迁移时设置 `mandatory: true`，控制器在预热前等待快照成功。普通更新不轮换快照。手工迁移在执行 SQL 前运行以下命令并确认退出码为零。同一次迁移使用相同的完整提交 SHA，独立批次须使用独立 ID（40 位小写十六进制）。

```sh
systemctl start "xingzhi-pre-migration@${RELEASE_SHA}.service"
```

/var/lib/xingzhi-migrations 按批次序号保留最近三份。新快照在内存盘上用 pg_restore 完整读取，使用 age 加密后落盘复核 SHA-256。恢复时在受控环境解密并对照 JSON 中的 dump_sha256，再用 pg_restore 恢复到隔离库。历史 .dump 可直接校验。永久保留 JSON、数据库迁移版本记录和发布记录。快照凭据只证明备份完成，不能用来判定迁移成功。

本地每日加密备份独立轮换，R2 回读校验通过后保留最新一份。故障时保留待重试文件。云端生命周期单独管理。
