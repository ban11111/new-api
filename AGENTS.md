# AGENTS.md — Project Conventions for new-api

Keep replies to what the task needs; leave out unrequested asides and suggestions.

## 星织与 Arcbridge FDE 发布规则

- 星织现网使用三台 Web、两个入口。以 `ops/rollout/README.md` 的现行三机流程和私有发布记录为准。仅在 `vps` 操作发布队列。两个入口均按 `vps-contabo`、`vps`、`vps-1` 的顺序分配 7:3:1。辅助节点隔离时须在两端证明 7:3，禁止使用旧双机脚本、旧队列或直接重建 Compose 网关。
- 从核验过的干净提交构建，使用 `ops/rollout/build-image.sh` 打包 Linux amd64 程序，禁止基于历史网关镜像追加程序层。三机安装同一提交的受管脚本，持各机发布锁使用 `trio_stage.py reserve` 预留独立地址，禁止递增猜测、复用保留地址或跨网桥放行。三机加载同一镜像，使用本次提交的脚本验证。切流前逐机备份，保留审批、容量、迁移快照和回滚校验。
- 首台切流前核对最新 main，之后锁定同一产物，逐台核验授权、兼容性和提交仍在 main 历史中。新实例预热后，两端同时摘除同一节点，实际验证新请求零命中。路由器在途、SSE、WebSocket 和应用处理均须自然排空才可停旧实例。逐台验证版本、校验值、静态资源、健康和双入口权重，再处理下一台。无法证明排空或等待超时就暂停，禁止强制断流。由控制器验证回滚后再清理旧产物，保留当前版、回滚版、基线版及受保护备份。不要另存重复发布包，核验后清理传输临时文件。
- 接流或恢复分流前执行下方配置检查。仅合并已授权且能安全覆盖的等待版本。容量不足可自动延后，明确故障且回退安全时回滚并冻结队列，其他不确定状态暂停核查。冻结后先核实链路、实际路由和队列，禁止手改状态或放宽权重检查。自动隔离过的辅助节点须三机连续稳定至少 300 秒，经 `rejoin` 验证双入口 7:3:1 后，才可对已核验的空队列执行 `resume`。
- FDE 仅部署到 vps-1，允许短暂停机，保留旧节点定时健康检查。预先备份并校验新版本、镜像与配置，持有发布锁时在现有 checkout 目录执行 ./stop-for-release.sh。收到 SIGTERM 后停止接收新连接，关闭空闲连接，等待已接收的 Checkout、Webhook 和其他请求完成，取消并等候后台对账退出。只在脚本成功后替换并启动新版本。异常或等待过长时暂停核查，不强杀、不直接重建运行中的容器，不按端口或包长推断排空，不等待客户在 Stripe 页面完成付款。
- FDE 启动后核对运行版本、产物、公开目录、支付模式、共享回调与旧入口探测恢复。禁止拿真实扣款做发布探测。仅发布 FDE 时不重启星织。
- 两站均从已核验的 origin/main 干净提交测试构建，切换前再核对远端，保留运行密钥与数据在 Git 之外。

凡涉及星织数据库结构或数据迁移，发布清单必须设置 `mandatory: true`。手动迁移前按 `ops/rollout/README.md` 在主机运行同一快照服务，成功后才可执行。数据库迁移版本记录永久保留。

### 星织新增节点、回滚和 Worker 迁移

2026-12-28 排查发现，同版本镜像可因挂载文件缺失而表现不同。缺少 `commerce.enabled` 的 Web 会回退到旧充值档位，国内域名嵌入旧充值页还会被浏览器拒绝。Worker 缺少来源和话题文件时，即使健康检查正常、平台仍标记为 live，也可能停止采样和发信。

- 必须先按角色安全同步配置，再预热、接流或交接。核对宿主文件、实际容器挂载和进程启动时间。缺失、关闭、路径覆盖、错误绑定、无权读取或无法证明已加载时阻止接流和交接。不得把健康检查、相同镜像或环境变量清单当作配置一致的证据。
- 后台「部署配置」由 vps 的 xingzhi-console.service 串行处理。仅限已验证的当前镜像派生配置版本，必须保留快照与三机审批、版本摘要、单例交接、旧代排空和回滚校验。不得通过直接改数据库、覆盖密文、打印敏感回执或重放用户授权来代替后台操作。
- 标有 `xingzhi.catalog=postgres-v1` 的镜像还须核对三项摘要、角色密文、只读内存挂载和心跳。按 `ops/rollout/README.md` 在 vps 执行 `trio_catalog.py provision` 分发，禁止手工复制凭据。旧版依赖保留供回滚。
- 对标有 `xingzhi.runtime=postgres-v1` 的受管镜像，按 `ops/rollout/README.md` 验证 PostgreSQL 配置版本、节点同步、来源、Worker 凭据和 Web 遮挡。禁止向新增 Web 分发业务文件或 Bot 凭据。首次迁移必须先取得正式快照，旧版依赖文件保留供回滚。
- 旧版 Web 和 Worker 要求 `STARLACE_COMMERCE=true`、`STARLACE_COMMERCE_FLAG=/data/commerce.enabled`，该文件和 `/run/starlace-email/inventory-enabled` 内容均为 `true`。不得用环境变量覆盖库存标记。库存标记只在启动时读取，运行后补文件必须安全滚动重启并复验。
- 旧版 Worker 另需 `inventory-sources.json`、`inventory-alert.json`、`text-alert.json` 和两个告警文件各自的 `.topic`。逐项核对数据库已接管平台的来源、渠道、账户和单位。目标配置在启动时加载，按角色分发，禁止向所有 Web 复制整套 Worker 凭据。邮件维护和 SES 备用通道按启用情况单独核对。密钥和配置正文不得进入 Git、发布清单或日志。
- 首次切流和停旧 Worker 前均须检查候选配置。交接时保留 PostgreSQL 单例锁和自然排空规则，验证新采样和投递状态。保留 `unknown` 告警的原始回执与次数，不得自动重发或推定已送达。新增节点后分别只读验证两条线路的钱包档位和库存采样，禁止真实扣款探测。

### 星织主站生产版本号

每次发布新版本时，发布代理必须在已核验的干净发布工作树中、构建前自动执行以下命令。格式为 `v主版本.次版本.修订号-北京时间发布日期-提交 SHA 前 8 位`，例如 `v1.0.0-20261220-113e0c67`。基础版本从 `v1.0.0` 开始，未指定升版时沿用当前基础版本。

```sh
BASE_VERSION=${BASE_VERSION:-v1.0.0}
RELEASE_SHA=$(git rev-parse --verify 'HEAD^{commit}') || exit 1
RELEASE_DATE=$(TZ=Asia/Shanghai date +%Y%m%d) || exit 1
RELEASE_VERSION="$BASE_VERSION-$RELEASE_DATE-$(printf '%.8s' "$RELEASE_SHA")"
export RELEASE_SHA RELEASE_VERSION
```

- 同一次发布只生成一次，前端 `VITE_REACT_APP_VERSION`、后端 `common.Version`、镜像版本标签和三台 Web 共用 `RELEASE_VERSION`。使用仓库 Dockerfile 时，在临时构建上下文中执行 `printf '%s\n' "$RELEASE_VERSION" > VERSION`，不要提交生成值。
- 发布后逐台核对 `/api/status` 的 `data.version` 与 `RELEASE_VERSION` 完全一致。发布记录保留版本号、完整 `RELEASE_SHA` 和产物 SHA-256。复用原产物做配置变更或回滚时保留原版本号。

## 钱包 Invoice

- 支付金额和币种以已核实的渠道付款数据为准。旧单缺少依据时走人工补核，禁止按当前汇率倒算。补核和票面调整不回写余额或充值账本。
- 历史 Invoice 依赖版本化模板和字体。变更版式或开具方信息时保留旧版资源和渲染路径。数据库迁移按主站规则标记为 mandatory。

## 星织备用渠道

新增文本备用渠道按 `ops/rollout/README.md` 的签名流程执行。用管理 API 建立停用渠道、关联钱包与实测候选，核对分组、价格、最低优先级和路由模板。使用 `python3 -B ops/rollout/backup_channel.py run` 通过标准输入一次提交计划，自动等待发布和回滚验证、逐模型探测、启用与回读。不要要求用户在浏览器逐项验证，不读取其他渠道密钥。若中断先核对命令和渠道状态，不重复提交或重试付费探测。

## 星织上游实测记录

- 调研和实测前通过管理 API 查询 `GET /api/upstream/candidates` 和 `GET /api/upstream/candidates/history?target=<目标 ID>&offset=0`。对照上游、采购分组、原始模型、协议和流式模式。公开目录、生产日志、人工评级和上次测试分别核对。未找到测试记录不能断定从未调用。
- 候选补录通过 `POST /api/upstream/candidates`，传入 `Action=add`、HTTPS 的 `Origin`、分组 `Name`、原始 `Model` 和可选的稳定分组 ID `External`。不确定的同名或改名分组交给管理员确认。默认复测间隔由 `UPSTREAM_RETEST_DAYS` 设置，默认为 30 天。提醒不自动发起请求。
- 按用户指定范围实测。未接入时使用上游专用临时密钥，测试结束停用并核实。已接入的可向 `POST /api/upstream/candidates/test` 提交 `TargetID`、`Protocol` 和 `Stream` 发起单次测试。不能仅凭 HTTP 200 或产生扣费认定通过。
- 直测结果用 `POST /api/upstream/candidates/import` 逐批提交 JSON 数组，每批最多 200 条。每条提供 `TargetID`（或无稳定 ID 时提供 `Origin`、`Group`、`Model`）、`Revision`（测试时目标版本）、`Protocol`（chat、messages、responses 等）、`Stream`、毫秒时间戳 `TestedAt`、`LatencyMS`、`RequestID`、`FormatOK`、`AnswerOK`、`Complete`、`Proof`、`Reason` 和可选 `Remark`。仅在确认单组无跨组回退时使用 exclusive，有请求级分组依据用 request，错组用 mismatch，缺乏证据留空。切勿写入密钥、认证头、请求或响应原文。
- 每次实际请求分配一个唯一编号，重传结果沿用原编号。逐项检查 created、duplicate、conflict、invalid 或 error，回读历史。禁止把写入失败当成请求失败重新扣费。

## Overview

This is an AI API gateway/proxy built with Go. It aggregates 40+ upstream AI providers (OpenAI, Claude, Gemini, Azure, AWS Bedrock, etc.) behind a unified API, with user management, billing, rate limiting, and an admin dashboard.

## Tech Stack

- Check each module’s `go.mod` and `web/package.json` for dependencies and versions.
- **Databases**: 星织 uses PostgreSQL as its only primary database. Keep the existing SQLite and MySQL drivers and adapters. A separately configured log database also supports ClickHouse.
- **Cache**: Redis (go-redis) + in-memory cache
- **Auth**: Browser sessions, API tokens and personal access tokens, JWT, WebAuthn/Passkeys, TOTP, OAuth/OIDC; Casbin authorization in `service/authz/`
- **Extensions**: JavaScript task plugins executed by moejs; Electron desktop wrapper

## Architecture

- The Go gateway handles management APIs, upstream relay, billing, and background tasks across `router/`, `middleware/`, `controller/`, `service/`, `model/`, and `relay/`.
- `relaykit/` is an independent Go module for protocol DTOs and conversions; transport, authentication, database access, and billing stay in the host.
- `tokenkit/` is an independent Go module for text and image token counting and estimation; request parsing, file loading, and billing stay in the host.
- `pluginkit/` is an independent Go module for the plugin API v1 contract, its documents, the plugin utilities and the moejs execution layer; `pkg/jsplugin/` keeps the registry, routing and CLI and re-exports pluginkit's names.
- JavaScript task plugins live in `plugins/tasks/`, run through `pluginkit/` and `pkg/jsplugin/`, and integrate with host task polling and settlement.
- `web/` is the React frontend (see `web/AGENTS.md`); `electron/` is the desktop wrapper.

## Internationalization (i18n)

### Backend (`i18n/`)
- Library: `nicksnyder/go-i18n/v2`
- Languages: en, zh-CN, zh-TW
- Scope: text with no web console in between (errors returned to AI clients, emails, notifications), translated with `i18n.T` / `i18n.Translate`
- Web console API messages are English source text built with `common.NewMessage` / `common.ApiErrorT` / `common.ApiSuccessT`; the frontend translates them, so add each key to all four frontend locale files
- Stored log content is `[]*common.Message`; a fail reason written by the gateway is a fixed English sentence that is also a key in the frontend locale files
- Server log lines are English text passed through `common.LogText`; `DEFAULT_LANGUAGE=zh-CN` prints the Chinese text of the lines that have one in `common/log_text.zh-CN.json`, and is the language of backend messages for a reader who states none

### Frontend (`web/src/i18n/`)
- See `web/src/i18n/config.ts` for supported languages and fallback.
- CLI tools: `bun run i18n:sync` (from `web/`)

## Rules

### Common Code Quality

- New code should stay direct and readable. Prefer early returns, clear branches, and well-named local variables to deep nesting or layered control flow.
- Minimize nested function definitions. Use them only when required by a callback API or when keeping the closure local is clearly simpler than adding another symbol.
- Avoid adding package-level or module-level helper functions that have only one caller and do not express a stable business concept. Inline that logic at the call site instead.
- A separate function is appropriate when it represents reusable behavior, a required interface/framework callback, an exported API, a test fixture, or complex business logic that deserves direct tests.
- If a single-use helper is kept, its name must describe a durable domain concept rather than a mechanical step extracted only to shorten the caller.

### Authentication Security (OWASP Mandatory)

- Any implementation, modification, or review involving authentication-related flows MUST comply with the applicable requirements of the latest stable [OWASP Application Security Verification Standard (ASVS)](https://owasp.org/www-project-application-security-verification-standard/) and the relevant [OWASP Cheat Sheet Series](https://cheatsheetseries.owasp.org/). This applies to both backend and frontend changes, including registration, login/logout, password changes and recovery, email verification, MFA, WebAuthn/Passkeys, OAuth/OIDC, account linking/unlinking, sessions, JWTs, API credentials, and re-authentication for sensitive actions.
- Before changing these flows, read the applicable OWASP guidance, starting with the [Authentication Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html) and [Session Management Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html). Consult the password storage, forgot password, MFA, OAuth, and CSRF guidance when those mechanisms are involved. Identify the applicable controls before implementation; existing code is not a justification for retaining or introducing an insecure pattern.
- Enforce security controls on the server. Apply the relevant requirements for credential storage and transport, resistance to account enumeration and brute force, CSRF and replay protection, token/challenge expiry and single use where required, protocol-specific verification, session rotation and invalidation, and re-authentication for sensitive account changes. Frontend checks MUST NOT substitute for server-side enforcement, and recovery or alternative login paths MUST NOT bypass the required authentication assurance.
- Authentication audit events MUST exclude passwords, verification codes, recovery codes, private keys, and usable session or authentication tokens. Record enough non-secret context to investigate authentication failures and sensitive account changes.
- Verify affected security controls with focused regression tests, including applicable failure, expiry, replay, and bypass cases, following the existing backend/frontend test conventions. Record the OWASP references (including the ASVS version and requirement IDs when used), validation performed, and any unresolved gaps in the change summary or PR description. Do not claim compliance or completion while an applicable security requirement remains unmet or unverified.

### Backend Rules

**Modern Go conventions:** Apply these conventions to new or modified Go code, including tests and `relaykit/`, when they preserve behavior and improve readability. Use the Go version declared in the relevant module's `go.mod` as the compatibility baseline.

- Use `any` instead of `interface{}`, including map values, slice elements, parameters, and return types.
- For fixed-count loops, prefer `for i := range n`, or `for range n` when the index is unused. For slice indices, prefer `for i := range items`. Keep conventional loops when the bound changes during iteration or the loop needs a different start or step.
- When split results are only traversed once without indexing or reuse, prefer `strings.SplitSeq` or `bytes.SplitSeq` over allocating a slice with `Split`.
- Use `strings.Cut` when splitting at the first separator, and `strings.CutPrefix` / `strings.CutSuffix` when checking and removing a prefix or suffix. Avoid separate searches and manual slicing for the same operation.
- Use `slices.Contains` / `slices.ContainsFunc` for membership checks and `slices.Sort` for natural ordering of ordered element types instead of equivalent hand-written loops or sort callbacks.
- Use `maps.Copy` for shallow map copies and merges. Initialize the destination as needed, and preserve nil-versus-empty behavior and the order in which later values overwrite earlier ones. It does not replace a deep copy.
- Use built-in `min` / `max` for simple bounds instead of equivalent conditional assignments. Preserve numeric semantics; these functions do not prevent overflow in their arguments or replace billing validation and safe quota conversion.
- Use `strings.Builder` for repeated string concatenation in loops; retain direct concatenation for simple fixed expressions.
- Use `reflect.TypeFor[T]()` when the type is known statically, and `reflect.Pointer` instead of `reflect.Ptr`. Keep `reflect.TypeOf` when the dynamic type of a value is required.
- Prefer `sync.WaitGroup.Go` for the standard `Add(1)` / goroutine / deferred `Done()` pattern when its lifecycle and panic contract apply. Preserve existing recovery behavior; the function passed to `Go` must not panic.
- Remove redundant loop-variable copies such as `tc := tc` when they exist only for pre-Go-1.22 closure capture. Retain copies needed for actual snapshot semantics or variables assigned outside the loop.
- Remove ineffective `omitempty` tags on non-pointer struct fields only after confirming the active JSON encoder preserves the same output. Do not change field types or omission behavior as part of a style cleanup; optional relay scalar fields must still follow the pointer rules below.
- Format modified Go files with `gofmt` and remove unused imports after these changes.

**relaykit, tokenkit and pluginkit module independence:** The `relaykit/`, `tokenkit/` and `pluginkit/` Go modules MUST remain independently buildable.

- Code under `relaykit/`, `tokenkit/` or `pluginkit/` MUST NOT import or depend on packages from the root `new-api` module, or rely on root-only configuration, generated files, or workspace wiring. `tokenkit/` also MUST NOT depend on `relaykit/`; `pluginkit/` may. Host settings reach `pluginkit/` through `pluginkit.Configure`.
- Verify affected kits independently with `GOWORK=off go build ./...` in each kit.

**JSON package:** In the root Go module, use the wrappers in `common/json.go` for all JSON marshaling and unmarshaling.
Do NOT directly import or call `encoding/json` in business code. `json.RawMessage`, `json.Number`, and other type definitions from `encoding/json` may still be referenced as types, but actual marshal/unmarshal calls must go through `common.*`.

Inside `relaykit/`, use `kitutil.*` from `relaykit/relayconvert/kitutil/json.go`, never host `common`. Inside `pluginkit/`, use the functions in `pluginkit/json.go`. Direct encoder calls belong only in codec implementations.

**Database verification for 星织** — PostgreSQL is the only required primary database for development and release verification.

- Any change that can affect database behavior MUST be verified before the work is considered complete. This includes ORM/database-driver dependency changes, connection/DSN/protocol or prepared-statement configuration, models and GORM tags, migrations and `AutoMigrate`, constraints and indexes, `Scanner`/`Valuer`/serializer behavior, raw SQL, transactions, and row locking.
- Run affected paths against a real, isolated PostgreSQL instance. Match the deployed major version for production work and cover any version-specific behavior the change relies on. Mocks, code inspection, a successful build, and in-memory tests alone are insufficient.
- Keep the existing SQLite and MySQL drivers, configuration paths, and tests. Routine changes do not require separate SQLite or MySQL instances or a three-engine test matrix. Existing tests may still use SQLite as a fixture. Do not claim verification for engines that were not exercised.
- Check upstream compatibility when changing GORM or database drivers and verify the resulting dependency set against PostgreSQL.
- Test schema and migration changes on a fresh PostgreSQL database and an upgrade from a representative database created by the latest released version. Run startup/migration at least twice and verify data, indexes, constraints, and uniqueness. Cover the separately configured log database when the affected path uses it.
- Record the PostgreSQL version, commands, and results in the final handoff or pull request. If PostgreSQL verification is blocked, report the gap and leave database verification open.
- Prefer GORM methods (`Create`, `Find`, `Where`, `Updates`, etc.) over raw SQL.
- Let GORM handle primary key generation; do not use `AUTO_INCREMENT` or `SERIAL` directly.
- For standard `SELECT ... FOR UPDATE` row locks in `model/`, use `lockForUpdate(tx)`. The legacy GORM v1 query option is ignored by GORM v2. Use explicit dialect branches for different locking semantics.
- When raw SQL is unavoidable, account for dialect differences:
  - PostgreSQL uses `"column"` quoting, while MySQL/SQLite use `` `column` ``.
  - Use `commonGroupCol`, `commonKeyCol` from `model/main.go` for reserved-word columns like `group` and `key`.
  - Use `commonTrueVal`/`commonFalseVal` for boolean values.
  - Use `common.UsingMainDatabase(...)` for primary database branches and `common.UsingLogDatabase(...)` for log database branches.
- Prefer portable GORM operations when equally suitable. Keep existing dialect branches intact and isolate PostgreSQL-specific SQL from other drivers.
- Preserve existing migrations and dialect-specific behavior when updating shared code.
- Prefer request or model normalization, hooks, constructors, or service logic for boolean defaults. Check PostgreSQL startup idempotency when changing GORM default tags.

**Relay and provider behavior:**

- When implementing a new channel, confirm whether the provider supports `StreamOptions`; if supported, add the channel to `streamSupportedChannels`.
- For request structs parsed from client JSON and re-marshaled to upstream providers, optional scalar fields MUST use pointer types with `omitempty` (for example, `*int`, `*uint`, `*float64`, `*bool`).
- Preserve explicit zero values in upstream relay request DTOs: absent client JSON fields must become `nil` and be omitted, while explicit `0`, `0.0`, or `false` values must remain non-`nil` and be sent upstream.
- Avoid non-pointer scalars with `omitempty` for optional request parameters, because zero values will be silently dropped during marshal.

**JavaScript task plugins (mandatory):**

- Before implementing, modifying, or reviewing JavaScript task plugins or their host API/runtime, MUST read [Task Plugin API v1](pluginkit/v1.md), including its description writing and translation conventions. When changing the plugin contract, also check `pluginkit/v1.schema.json` and `pluginkit/v1.d.ts` for consistency.
- For numeric billing fields in `usageSchema` and `usageProfiles[].schema`, `description` MUST name the **billing subject + unit price**, because it labels the price input in the UI. For example, `image_count` uses `Image generation unit price` / `图片生成单价`, not `Generated image count` / `生成图片张数`; `seconds` uses `Video generation unit price` / `视频生成单价`. The field value remains a usage quantity, not a price.
- Put units in `unit`. Keep protocol limits, usage sources, defaults, estimation, and settlement details in code comments or technical documentation. Descriptions must be short, equivalent across languages, and free of numeric prices and trailing punctuation. Follow the API document's separate wording rules for actions, booleans, and other enum conditions.
- Review metadata wording explicitly before completing plugin work. These are authoring requirements; successful compilation, schema validation, or tests do not verify that descriptions follow them.

**Billing rules (mandatory read gate):** `.agents/rules/billing.md` holds the billing conventions (expression system, built-in pricing, safety invariants, deriving billable quantities from upstream responses). If a task touches billing as defined below, you MUST read that file in full with your file-read tool — not a grep, a partial skim, memory, or a summary — before planning, coding, or reviewing, and then follow every rule in it. A task touches billing when it meets any of these:

- Edits `pkg/billingexpr/`, `setting/billing_setting/`, `common/quota_math.go`, `types/price_data.go`, `relay/request_billing.go`, `relay/image_handler.go`, `relay/relay_task.go`, `relay/helper/price.go`, `relay/helper/billing_expr_request.go`, `relay/helper/valid_request.go`, `service/quota.go`, `service/text_quota.go`, `service/image_billing.go`, `service/tiered_settle.go`, `service/task_billing.go`, `service/responses_usage.go`, the billing part of `service/log_info_generate.go`, the `model/pricing*.go` / `model/model_pricing*.go` files, or the billing fields and methods of `relay/common/relay_info.go` (`PriceData`, `TieredBillingSnapshot`, `BillingImageCount`, `UpdateImageCount`).
- Reads or writes `PriceData` / `OtherRatios`, quota pre-consume, settlement, refund, or consume-log billing fields anywhere else.
- Derives a billable quantity or `Usage` from an upstream response or stream (image counts, seconds, tokens, task deductions) in any channel adaptor, response handler, or task plugin.
- Validates, bounds, or forwards a request field that becomes a billing multiplier (`n`, `max_tokens`-family fields, duration, resolution or quality, batch counts), including passthrough and multipart paths.
- Adds or changes model prices, or numeric `usageSchema` / `usageProfiles[].schema` fields in a task plugin.

Tasks that touch none of these (for example unrelated frontend work, authentication, database migrations, or protocol conversion that leaves usage untouched) do not need to read it.

**Backend test quality:** Backend tests must protect real behavior, API contracts, billing/accounting invariants, data compatibility, or regression paths.

- **Do not scatter tests for a small change:** For a focused feature or fix, extend an existing suitable test file first. If a new test file is necessary, add at most one and consolidate the key regression cases there. MUST NOT create separate test files for the same small feature across `controller/`, `service/`, `setting/`, or other layers merely because its call chain crosses those layers. Do not repeat fixtures and assertions at each layer. Keep the cases compact and focused on observable behavior; the number of production files touched is not a reason to add more test files.
- Do not add tests that only improve coverage numbers, prove that code happens to run, or lock in implementation details without a user-visible or cross-module contract.
- Avoid fake fuzz/stress/smoke/performance tests built from random inputs, large loop counts, sleeps, timing comparisons, or log-only assertions.
- Avoid duplicate tests that exercise the same branch with different names but no new invariant.
- Avoid tests that force incorrect provider/protocol semantics into production code.
- Avoid tests that assert private constants, select-field lists, helper internals, or file layout when observable behavior is already covered elsewhere.
- Prefer deterministic table tests with explicit inputs and exact expected outputs.
- When tests need database, request context, user group, settings, or cache state, initialize that state explicitly inside the test fixture.
- New or substantially rewritten Go backend tests MUST use `github.com/stretchr/testify/require` for setup and fatal assertions, and `github.com/stretchr/testify/assert` for non-fatal value checks.
- Avoid hand-written assertion helpers unless they encode a reusable project-specific invariant.
- When cleaning tests, preserve meaningful regression coverage. If a deleted test covered a real contract indirectly, replace it with a smaller test that asserts that contract directly.

**Documentation files:**

- Do NOT add new files under `docs/` or any of its subdirectories unless the user explicitly requests it.
- Do NOT create or generate documentation files in this repository's plugin directories under `plugins/`, including `plugins/tasks/<plugin>/` and their subdirectories. This includes README files, changelogs, usage guides, and other documentation files, regardless of format.

### Frontend Rules

- **Reuse existing UI components first (mandatory):** Before implementing or changing frontend UI, read `web/AGENTS.md` and the project `shadcn-ui` skill, search `web/src/components/` and the relevant feature for existing components, and read matching implementations and call sites. Do not start from custom markup or registry installation without checking the repository first.
- Prefer the project's shared business components over lower-level UI primitives when they cover the use case. Evaluate existing props, composition, and a compatible extension before introducing a replacement. Importing `Button` or `AlertDialog` does not satisfy this rule if the same behavior is already provided by a shared component such as `CopyButton` or `ConfirmDialog`.
- New implementations of common UI behavior require a concrete capability gap: identify the existing candidates and explain why reuse, composition, or a compatible extension is unsuitable in the change summary or PR description. Different text, dimensions, colors, or feature location alone do not justify duplication. Feature components may compose shared components with business data and actions. Follow the reuse workflow and component entry points in `web/AGENTS.md`; generic library or registry guidance does not override this project-specific priority.
- Prefer Bun for frontend dependencies and scripts in `web/` (see `web/package.json`).
- Frontend UI text must support i18n with `i18next`/`react-i18next`. Use flat JSON locale files in `web/src/i18n/locales/{lang}.json`, with English source strings as keys.
- In React components, use `useTranslation()` and call `t('English key')` for user-facing text.
- Follow `web/AGENTS.md` for number formatting and locale regression tests. Preserve precision and units with `@/lib/format` and `@/lib/currency`. Convert UI languages through `toIntlLocale` from `@/i18n/languages` before formatting, including across function and module boundaries. Do not duplicate locale mappings.
- Follow `web/AGENTS.md` for detailed frontend conventions, including TypeScript, component structure, styling, accessibility, testing, and build checks.

### Project Governance

**Site branding and upstream attribution**

- This fork uses 星织 as its default site name. Use the configured site name and logo wherever the interface identifies this installation, including navigation, sign-in, the home page, and browser metadata.
- Preserve the New API contributor credit and visible link to the original QuantumNous/new-api repository as specified in `NOTICE`. Keep copyright headers, license notices, and upstream project history intact.
- Keep existing Go module paths, protocol identifiers, and references identifying third-party services compatible when changing display branding.

**Issues:** When the current git user is one of the historical core developers (see **Pull requests** below), write the issue as a human would and skip the agent template. Otherwise, before opening a GitHub issue, do every check in `.agents/github/CHECKS.md` (out of scope, usage/configuration/integration, required facts, duplicates). If a check fails, tell the user and do not file. Otherwise fill `.agents/github/ISSUE.md` as the entire body, following the Writing section of `CHECKS.md`. Do not use GitHub issue forms.

**Pull requests:** When creating a pull request:

- First compare the current git user (`git config user.name` / `git config user.email`) with the repository's historical core developers, such as the recurring top authors in `git log`. Do not change git config.
- If the current git user is not one of those historical core developers, explicitly state in the PR body that the code was AI-generated or AI-assisted.
- When the pull request is created for the project owner, use the ordinary human PR template: `.github/PULL_REQUEST_TEMPLATE.md` for Chinese requests or `.github/PULL_REQUEST_TEMPLATE/en.md` for English requests. Project-owner pull requests MUST NOT use `.agents/github/PR.md` unless the owner explicitly asks for it.
- For all other agent-created pull requests, do every check in `.agents/github/CHECKS.md` first. If a check fails, tell the user and do not open the PR. Otherwise fill `.agents/github/PR.md` as the entire PR body, following the Writing section of `CHECKS.md`. Do not use the ordinary human PR templates unless the project owner explicitly requests one.
