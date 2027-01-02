# 星织 PostgreSQL 和 Worker 隔离演练

本目录用于本地演练。没有安装到线上。线上 API 仅做只读核验。生产服务单元仅供预审，目前未启用。禁止用 `lab_broker.py` 代替。演练网络不对外发布端口，使用一次性的数据库、信任认证和模拟告警目标，不要接入真实数据、凭据或外部网络。

## 运行

在仓库根目录执行，需要 Docker、Python 3、Go 和构建完成的 web/dist。以下命令构建 Linux amd64 演练镜像和程序。第二次演练的可选参数为已核验的上一发布二进制，用于在新建集群内建立真实的旧版表结构。使用私有临时目录保存二进制，不向 Docker 传入用户配置。

```sh
set -eu
work=$(mktemp -d)
export CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOWORK=off
go build -trimpath -ldflags "-s -w" -o "$work/worker" .
go test -c -trimpath -ldflags "-s -w" -o "$work/probe" .
docker build --platform=linux/amd64 -t xz-ha-rehearsal:pg16 -f ops/ha/Dockerfile.rehearsal ops/ha
python3 -B -m unittest discover -s ops/ha -v
python3 -Bu ops/ha/rehearse.py "$work/worker"
python3 -Bu ops/ha/rehearse.py "$work/worker" --contabo
python3 -Bu ops/ha/rehearse_rollback.py "$work/worker"
if [ -n "${PREVIOUS_BINARY:-}" ]; then
  python3 -Bu ops/ha/rehearse.py "$work/worker" "$PREVIOUS_BINARY"
fi
```

三台临时容器各运行 etcd、Patroni、PostgreSQL 16.16 和 HAProxy。辅助节点另运行隔离 Redis。默认 old、next、aux 对应 vps、vps-contabo、vps-1。加 --contabo 交换前两台的模拟供应商。候选使用严格同步复制，辅助节点可以同步但不参加 PostgreSQL 竞选。Worker 只使用本机主库和专用会话锁。

1. 对照主库和同步备库的数据库系统标识，在唯一初始主库持有租约时初始化 etcd 的 last-writer。只有演练允许这样初始化。生产中记录缺失必须阻止提升。
2. 拔掉旧主容器的演练网络，保留其进程。通过独立的 docker exec 管道查询宿主控制面。旧主运行时，Patroni 必须拒绝提升，两个副本均保持只读，候选 Worker 不得就绪。
3. 演练控制器核对本轮容器 ID、标签和禁用自启策略后，只停止该临时容器。DockerPlane 仅替换凭据和 HTTP 传输，按 Docker 状态生成合成响应，复用供应商身份、权限和状态解析。两次查询都须确认为已退出且不会自启。演练控制器独占重启流程，不向容器挂载 Docker 套接字。
4. pre_promote 每次产生新随机数，验证本机 root 对端。隔离服务验证 PostgreSQL 调用用户。etcd 在同一事务中比较系统标识、选主租约对应的 leader 键修订号、同步状态、动态配置和前任记录的修订号，并检查随机数未用过。成功后写入可能成为写主的候选并消费随机数。响应丢失时保留记录、阻断不确定的提升，必须核实实际主库后再处理。Patroni 在调用钩子前可能已改写 sync，不能直接用其推断前任。
5. 在提升前、提升后各让断网的旧机意外启动一次，确认守卫拒绝提升和 Worker，PostgreSQL 不监听。检查新时间线、同步副本、代理和唯一 Worker。宿主模拟旧机重新上电和网络恢复，保留原时间线，使用 pg_basebackup 和 pg_verifybackup 在独立目录重建并再次核对主库租约后启动 Patroni，核实旧机只读、追平新写入、没有 Worker 锁。切主后与回归后分别重试同一笔测试业务。最后隔离两个投票者，检查少数派降级和 Worker 退出。

## 两家控制面只读核验

在本机运行 `python3 -IB ops/ha/providers.py`。私有目录 `~/.config/starlace/fencing` 权限 0700，配置文件 0600。instances.json 以节点名为键，值包含 provider（orange 或 contabo）、number（数字实例 ID）、name、ip。凭据分别为 orange_token、contabo_username、contabo_client_id、contabo_client_secret、contabo_password。不要将这些文件放入仓库、镜像或演练容器。

OrangeVPS 校验账户权限、项目归属、实例 ID、名称、IP、处理状态及两个电源状态字段。Contabo 使用 OAuth 登录，核对已启用的所有者、租户、客户及资源身份。后者的操作权限由所有者身份推断。此核验命令只读。只有单独启用的隔离服务能发出断电请求。没有生产防重启凭证时，核验命令始终拒绝给出隔离许可，且不接触生产 etcd。不可把运行中查询成功当成已验证断电响应、缓存时效或防重启保证。

独立验证 Linux 软件看门狗，不传入宿主设备，也不需要特权容器。虚拟机内核输出应依次包含 WATCHDOG_DISARM_OK、WATCHDOG_STOP_FEEDING 和 softdog 的重启消息。若出现 WATCHDOG_RESET_FAILED 则失败。QEMU 使用 -no-reboot，在来宾触发复位时退出。

```sh
docker build -t xz-ha-rehearsal:watchdog -f ops/ha/Dockerfile.watchdog ops/ha
docker run --rm --network none --cap-drop ALL --read-only xz-ha-rehearsal:watchdog
```

## 生产接管前检查

在三台机器上以 root 只读运行 `python3 -IB legacy_guard.py`。只要存在旧的单机授权、可重启的旧 Worker、可启动的旧数据库服务或原先写死目标的代理，禁止登记。这个检查只能排除已知旧路径。还须独立验证新代理在主库掉线、恢复、Docker 和数据网络重启后的实际路由。保留旧保护直至首次受控维护，不能为通过检查提前移除。

`candidate_hba.py` 的两个参数依次是另一主力节点和辅助节点的私网地址，输出仅供审核。现有重启授权要求备用节点拒绝网络连接。在撤销旧授权之前，不能覆盖或重载生产 HBA。以下命令使用一次性 PostgreSQL 16.16、测试凭据和独立回环网络，验证本机角色的允许及拒绝规则。跨主机复制和真实客户端连接须单独核验。

```sh
docker run --rm --network none --user postgres --tmpfs /tmp --mount type=bind,src="$PWD/ops/ha",dst=/lab,readonly --entrypoint /bin/bash xz-ha-rehearsal:pg16 /lab/lab_hba.sh 192.168.10.1 192.168.10.3
```

## 受控启动与隔离服务

使用 `python3 -B ops/ha/unit_profiles.py 节点名 新建目录` 生成节点专属单元，先用 systemd-analyze verify 检查。生成不会安装或启用服务。仅用于已经完成初次迁移和登记的三节点集群。不得从空集群自动选出首主。只把受管脚本和单元部署到对应角色，严禁分发演练 broker、测试证书、测试认证配置或演练的初始化代码。

- `xz-fencing.service` 使用 root 身份，受保护的程序目录为 `/opt/xz-ha`。配置 `/etc/xz-ha/broker.json` 包含 node、scope、system（数据库系统标识字符串）、cluster_id（etcd 十进制字符串）、members（与私有 instances.json 同格式）、candidates（仅两个可写候选名）。客户端使用 systemd 凭据目录中的 etcd-ca.pem、broker.pem、broker.key、dcs_password 访问本机 127.0.0.1:2379 的 HTTPS v3 网关。服务证书需覆盖回环地址，网关自身回连须可认证。只允许可信客户端，投产前验证实际授权边界，不能靠证书存在推断键级权限。通过 LoadCredentialEncrypted 加载对侧供应商的凭据，辅助节点不接收电源凭据。
- 三个访问仲裁的单元由 unit_profiles.py 写入节点专属的凭据引用。使用 LoadCredentialEncrypted=dcs_password:/etc/credstore.encrypted/xz-quorum/xz-角色-节点，角色分别是 broker、watch、patroni。使用不含 CN 的独立客户端证书和受限账号。客户端只连接本机 HTTPS 网关。保护管理 CA 和离线管理员证书，并在证书到期前轮换。
- 断电要求 allow_power 布尔开关、人工授权、boot-policy 和 power-enabled 同时有效。两个不同的 xz-witness 账号各自仅能写自己的投票，必须同时观测旧主两个端口持续失联至少 45 秒、10 次以上，证据不超过 8 秒。连接被拒绝也视为主机可达。维护时提前设置 maintenance，核实没有未决断电请求，再开始操作。旧主成员键、failover 或 maintenance 存在均阻止断电与提升。
- 发送电源操作前先以 last-writer 修订号登记一次性 power-attempt。响应丢失不重发，不放行当轮提升。后续选举必须重新查询两次已停止状态并验证重启保护。若状态始终不明，保持停写，人工向供应商核实。演练覆盖一次假断电后回执超时。禁止把生产凭据带进演练。
- 独立登记流程须先核实三台机器磁盘和系统启动链路。禁用并屏蔽原 PostgreSQL 和 Patroni 自启入口，撤销旧 Docker Worker 重启策略和发布脚本的旁路启动，演练从断网冷启动到恢复的全过程。检查镜像还原、救援模式、快照回退等不会恢复旧的可写启动路径。全部通过后才能在 `/service/<scope>/` 受保护地登记 last-writer 和 boot-policy，结构分别对应 Election.record 和 Election.policy。权限应分离，登记方独占 boot-policy 写入，可写候选 broker 仅可写 last-writer、power-attempt/ 和 fence-nonces/，普通 Patroni 不得改写这些保护键。任何启动路径或映射变化前先撤销登记。登记是一项运维信任前提，无法远程证明磁盘未被替换、虚拟机不会恢复内存快照或管理员无法绕过。
- `xz-patroni.service` 使用对应节点的数据库系统账号及 xz-fencing 附加组。只读源为完整的 `/etc/xz-ha-replication/patroni.json`，使用和 broker 相同的 scope、etcd 集群和 /service 命名空间。每次启动都读取 pg_controldata，校验集群、远端写主、成员租约和登记。失败每两秒重试，不启动数据库。运行时在 /run/xz-patroni 重新生成禁用提升、无初始化段的副本配置，不继承候选资格。禁止配置回调、恢复脚本或环境覆盖来绕过该限制。
- 只有首次接管允许一次性凭据 /run/xz-fencing/adopt-once。root 签发并绑定当前启动标识、数据库标识、进程及启动时间。60 秒内消费一次。撤销旧的自启动授权之前禁止激活候选。先验证原服务退出时不会带走已接管进程或删除运行目录。
- `xz-writer.service` 使用受限账号和凭据目录内的 route.json。仅允许两个候选地址。网关和 FDE 的代理均须使用本机 25435 端口，核对进程实际参数。租约丢失后拒绝新连接并断开失效后端会话。
- `xz-worker.service` 仅用于候选。由宿主守卫控制禁用自动重启的容器，使用已批准的 Worker 角色目录和本机专属套接字。容器不得访问 Docker 或仲裁凭据。通过 trio_stage.reserve 单独预留地址，核对配置、镜像、同步复制和咨询锁。授权消失时自然退出，未确认停止前禁止接管。演练中的 worker_guard.py 用于直接运行测试二进制，不能作为生产容器验收依据。
- 隔离服务仅在内存中保存本次人工授予的候选资格。仅允许本机 root 在计划内接管、身份和同步状态核验后发送 arm 请求。接口为 pre_promote.authorize(scope, node, "arm")。首次受管候选须已单独通过计划内的 Patroni 配置和实际 pre_promote 钩子审核。arm 本身不改变 PostgreSQL 角色，也不会取消冷启动的 nofailover 或 /bin/false。冷启动后要恢复竞选需另行审批运行时配置、受控重载并重新授权。禁止把 arm 放入开机脚本。服务重启或异常冷启动都会取消原授权。若所有节点冷启动或没有可核实的新主，集群停写，须人工仲裁。
- 演练使用相同的 Broker、受控启动、凭据身份和状态解析、双向 TLS 客户端。演练中的普通 Patroni 与 etcd 对等链路仍在隔离内网使用明文，PostgreSQL 和 Worker 共用测试系统用户，生产必须分离。测试未运行真实 systemd 启动、云主机关机、物理看门狗或实际云端自动重启。生产默认关闭断电权限。

## 生产接入前

- `patroni-policy.yml` 只是策略片段。三台 etcd 投票者须独立持久化，使用双向 TLS、独立的集群身份和最小权限。DCS 已存在时核验实际生效配置。旧主和 Contabo 为可写候选，辅助机参与投票和同步复制。只允许同步候选竞选，禁止手工绕过。失去多数票时不允许继续写入。失去唯一同步副本时严格同步模式会阻塞提交。要额外评估两台同运营商节点同时断网的影响。
- 看门狗设为 required。生产策略的租约为 60 秒，safety_margin 为 -1，设备超时应为 30 秒。确认设备真实身份、独占、支持正常解除及复位。软件看门狗和虚拟机可能同时暂停。线上看门狗复位必须先在允许独立重启的环境实测。集群实验使用 20 秒租约和外部 Docker 隔离，软件看门狗是单独的来宾测试。
- 每个候选在 pre_promote 中使用实际集群名和节点名。由受保护的本机 root 服务独占 /run/xz-fencing/broker.sock，限制调用方。服务须从多数派读取当前任期和候选、持久化并串行核对前任写主的不可变资源 ID，经独立控制面隔离旧主及 Worker，并防止自行重新启动。重新核对任期、候选、隔离和数据时间线后才可对本次随机请求作肯定回复。超时、身份不明、过期、重复或状态不确定均拒绝。部署后仍需在维护窗口验证隔离和受控启动的真实效果。心跳中断、SSH 超时、租约过期和关机指令已提交都不能代替确认。
- 生产 Worker 要求本机专属数据库连接和受保护的本地 Patroni 接口。演练用的明文回环连接只能在隔离命名空间使用。切换时必须撤销原 PostgreSQL 自启、旧重启授权和 Docker Worker 自动重启，避免绕过仲裁。保留发布队列在 vps，改造其单机 Worker 假设、配置检查、快照、备份及回滚校验后再切换。逐机核对数据代理、FDE、只读账单、库存和告警文件、启动时间和挂载，避免把 Worker 配置复制到全部 Web。仅凭本机锁或 /primary 不足以排除旧主。
- 本次包含数据库结构变更，发布清单必须设置 `mandatory: true`。按三机流程执行迁移前快照，复核可恢复性。首次切换须在维护窗口停写并自然排空，取得数据库及外部扣费方的对账依据。只允许一个受控启动路径。节点重新加入前验证时间线并保全旧主独有记录，禁止直接覆盖未核对的分叉数据。重入后追随当前主库，不自动抢回。
- HTTP POST 在 PreConsumeBilling 首次预扣前按账户和 Idempotency-Key 争用数据库唯一记录，保留首个请求号。键长度为 1 至 255 字节。重复标识返回 409，不重新扣款或重放结果。同一会话切换渠道沿用原预扣。记录不表示已支付，失败或结果未知也保留，需按首个请求号对账。客户端必须为不同操作使用不同标识，重试保持原标识。无稳定标识的重试、绕开此入口的扣款、外部支付回执和跨系统结算仍要单独核对。没有自动清除这些记录的任务，需评估容量和保留策略。

## 接管前的验收边界

- 现有 postmaster 由旧 systemd 服务托管。演练中的 pg_ctl 不验证原生产服务的 cgroup 交接。旧服务仍能重启进程、删除套接字目录或重新签发授权时，不允许启用登记。禁止直接停止托管着现役数据库的旧单元。
- 外置 PostgreSQL 配置由 root 持有，只在隔离环境验证了通过显式 include 引用受管配置。不要将生产目录所有权交给数据库进程。候选服务需要 xz-watchdog 组对专用设备具备访问权限。静态单元校验不会验证喂狗能力。
- 部署 route.json 时须同步安装 backup_guard.py 和适配后的 daily.py，验证主库身份、同步副本、任期及导出前后的实际数据库标识。迁移快照仍要求由 vps 记录水位、Contabo 导出。角色变化后禁止按原拓扑发布。
- 受控 Worker 仅能复验当前相同的程序和配置。旧交接路径、涉及更换 Worker 的发布及控制台配置替换会提前拒绝，须在启用前完成双机候选创建、交接和恢复演练。

## 首次维护与退回条件

- Web 的临时停接使用私有 admission.sock。先锁定三机与发布队列，固定进程身份和维护会话，逐个核对受管配置。仅在全站维护窗口对三台路由器执行 withdraw。双入口的独立标记请求须同时满足 HTTP 503 和各路由器零命中。不得把此判断用于正常滚动更新。
- 在三机各自的受保护发布目录生成仅 root 可读的 maintenance.json，绑定本次 session、node、container、started、pid、port、sha。维护期间禁用这三个容器的自动重启。pause 和 paused 返回 202 表示仍有请求，204 才表示应用处理结束。还要验证三台路由器所有在途为零且 idle 为真。应用重启、会话不一致或证据丢失时禁止继续。取消前先验证原有数据库与任务可用，由同一会话 resume，恢复容器重启策略后再恢复路由，复验双入口权重。禁止使用永久退役替代临时停接。
- 数据库交接前另行排空两端 FDE、Worker 和独立 reader，持久化生产快照与回滚依据。关闭断电与提升，保持原写主身份，旧服务停止后才可屏蔽旧启动路径。反向复制实测在窗口内进行，要求两台对端都以 verify-full 和复制协议核对 Contabo 的系统标识。失败时保留停写，先核实没有新任期、写入、断电尝试或其他运行中的 postmaster，再按原拓扑恢复，禁止直接恢复旧授权。
- legacy_units.restore_set 是本机文件恢复步骤。其输入必须来自同一批次停写前固定的原件记录。它不负责判定集群任期、写入水位、外部支付状态或电源状态，不能单独作为集群回滚命令使用。
- 三机 lab_systemd.py 仅使用临时 PG16 数据、模拟授权和独立网络。旧授权残留、重复启动、损坏及缺失的回滚文件均须拒绝。生产机上的设备权限检查不能代替喂狗和解除测试，不在现役服务器上测试超时复位。

### 旧主回滚启动检查

仅在 vps 的原写主授权仍有效时使用同目录的 40-xz-commissioned-writer.conf。原单元来自备库，要求 standby.signal 存在，后续写主确认又拒绝存在该文件。安装前核对原单元、30-xz-cascade.conf、确认程序和实际加载的全部检查。新配置只适用于这组文件。缺失授权、已登记新路由或新 Worker 时，systemd 不运行旧单元。启动前仍需核对数据版本、无备库信号、数据网络以及 Contabo 返回的授权、时间线和 WAL 前缀。禁止为恢复启动而补建 standby.signal 或跳过独立确认。

停写前复核实际加载的检查、数据库进程和独立确认通道。屏蔽旧单元时保留已验证的回滚配置，禁止重新授予已失效的写入资格。切主后不得用该路径启动旧主。
