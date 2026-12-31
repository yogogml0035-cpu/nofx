# 首次切换 Runbook（双库迁移、v2 契约切换与三服务启用）

本文档说明从旧版双服务架构（基线 `af2a96e2`）首次切换到三服务架构（前端 + Go 后端 + 独立 Harness）、统一执行/账本存储，以及切换提案与工具进度到结构化 v2 契约（迁移 ID `structured_v2_cutover_v1`）的标准操作步骤、验证清单、回退条件与前向修复规程。

> 生产数据操作须另行授权。本文档不授权对常驻栈（`8888` / `1188`）执行写入或删除。

## 账户分配原则（AC-09）

- 新实盘账户默认归属**主栈**（`NOFX_DEPLOYMENT_ID=nofx-main`）。
- 送测栈（`NOFX_DEPLOYMENT_ID=nofx-dev-offline`）仅使用模拟端点（`GATE_API_BASE_PATH` 指向隔离假上游）或经过明确分配且与主栈互斥的独立子账户。
- 主栈与送测栈共享同一个受控执行锁卷（详见 [三服务部署与跨环境锁域](three-service-deployment.zh-CN.md)），容器退出不会抢占归属；换环境必须执行显式交接。

## 1. 备份（不可跳过）

在停止旧进程或执行任何迁移前，为**数据库**生成一致性可恢复快照，并与当前制品 SHA 绑定存放：

- **SQLite**：先停止所有写入者并确认无活动连接，或使用在线一致性备份 `sqlite3 <DB_PATH> ".backup '<BACKUP_DIR>/data-<sha>.db'"`，记录文件 SHA-256。不要用普通 `cp` 复制仍有 WAL 未落盘的库文件。
- **PostgreSQL**：使用 `pg_dump -Fc --no-owner --no-acl -d "<PG_DSN>" > <BACKUP_DIR>/pg-<sha>.dump` 导出，记录 SHA-256，并在临时空库执行一次 `pg_restore --list` 校验可读。
- **配置与密钥**：离线保管 `.env`、加密密钥与证书目录；禁止将私钥、API Key、Secret 或 Passphrase 写入文档、日志或工单评论。
- **原始制品**：记录旧版二进制与旧版 Web 静态资源的来源提交及哈希，保留可供无新写入情况下回退的**同代旧后端 + 旧前端制品**。

## 2. 责任盘点（SQLite 与 PostgreSQL）

在启用新写入权前，分别盘点数据库及交易所外部事实：

1. **交易员与运行意愿**：列出 `traders` 中 `is_running=true`、`last_stopped_at IS NOT NULL` 或 `last_stop_reason <> ''` 的记录。标出“旧标志仍为真但存在停止证据”的冲突行（迁移将标为 `legacy_flag_conflict` 并保持 `desired_state=stopped`、`runtime_status=restricted`，保留原始 `is_running=true` 供审计）。
2. **账户与凭证映射**：列出 `exchanges` 绑定关系，确认同一真实资金账户（UID / 子账户）是否跨用户或跨主/测两栈重复配置。记录加密字段哈希（不输出明文），用于迁移后比对。
3. **运行版本证据**：确认每个运行中交易员是否拥有经验证的原策略版本快照；取不到的运行实例迁移后将保持 `run_strategy_version=0` 并进入 `version_unverified` 受限态，严禁从最新保存配置倒推。
4. **遗留仓位与挂单**：从交易所核对真实持仓、止损/止盈挂单、网格挂单与在途委托；记录待停止标记（`stop_pending`）与未决人工操作。
5. **持久化待确认提案与在途提案**：提案授权真相在 `action_proposals` 表（不再是纯内存待确认项）。`structured_v2_cutover_v1` 会把切换前所有渠道（`web` 与 `telegram`）遗留的 `status='pending'` 提案统一标记为 `superseded`（保留原 `expires_at`、`created_at`、`updated_at`、`parameter_digest`、`args_json`），不改 `executing` 与终态行，不撤销执行中提案对应的 `execution_intents`，也不向交易所发送任何撤单或下单请求。通知相关用户在切换完成后重新发起新卡。
6. **切换前水位基线**：在完全停止旧写入者之后、启动新二进制之前，记录 `CaptureUpgradeWatermark` 基线 JSON（见第 6 节），并与第 1 步备份放在同一目录。没有该基线时 `VerifyUpgradeWatermark` 视为不可证，严禁回退。

## 3. 隔离旧写入者（先隔离，后启用；严禁旧二进制写 v2 库）

旧版二进制不识别 `account_execution` 代次、`execution_intents` 与执行锁卷，也不认识 v2 卡片字段（无 `title`/`summary`/`lang` 列），且旧二进制的迁移清单不含新迁移 ID，因此**必须先完全隔离旧写入者**再执行迁移与启动：

1. 冻结配置修改、NOFXi 对话与自主下单入口（停止前端写入或下线旧 API 入口），禁止新任务和提案确认进入。
2. 向旧后端进程与旧 Harness 发送 `SIGTERM` 并等待完全退出，核验进程不存在且监听端口释放（不得只看容器健康状态）。确认无在途确认事务未提交（`executing` 提案由其持久状态与执行意图继续承接）。
3. 核验无在途交易所请求残留，必要时按第 2 步核对外部挂单与成交。
4. 初始化/校验共享执行锁卷与部署登记：

   ```sh
   ./scratch/deploy volume init --dir <锁卷> \
     --volume-id nofx-execution \
     --deployment nofx-main --deployment nofx-dev-offline
   ./scratch/deploy volume check --dir <锁卷> \
     --volume-id nofx-execution \
     --deployment nofx-main --deployment nofx-dev-offline
   ```

5. 核对主栈与送测栈使用不同 `NOFX_DEPLOYMENT_ID`、各自独立的数据库与 Harness 服务证书（Harness 不挂载后端 `.env`、业务库与交易锁卷）。
6. **旧二进制禁令**：`MissingMigrations()` 只检查“当前二进制所注册的迁移 ID”是否已写入 `schema_migrations`。升级到 v2 后若再启动**旧二进制**，旧二进制只查旧 16 个迁移 ID（全部已存在），会误判迁移完整并以 v1 格式读写已删除列的表或直接报错/写坏数据。**升级后严禁在未恢复同代备份的前提下运行旧二进制或旧前端。**

## 4. 执行切换、一次性迁移与就绪门禁

1. 在旧写入者已完全退出、第 6 节基线已记录之后，使用新版制品启动后端，由 `store.RunMigrations()` 迁移。全新数据库共应用 **17 个**注册迁移；本次 v2 切换新增且只新增 **1 个**迁移 ID：`structured_v2_cutover_v1`（`After` 依赖 `action_proposals` 与 `agent_tasks` 迁移）。既有 16 个迁移 ID 不变。
2. **跨进程互斥锁与单事务顺序**（两个真实 OS 进程并发执行同一迁移也只生效一次）：
   - 进程内互斥锁（防同进程并发 `RunMigrations`）。
   - SQLite 文件库：对 `<DB_PATH>.migration.lock` 旁路文件加 `flock(LOCK_EX)` 跨进程锁；同时打开**仅本次迁移使用的单连接 GORM 句柄**，DSN 带 `_txlock=immediate&_busy_timeout=30000&_foreign_keys=on`，使 GORM `Transaction` 以真正的 `BEGIN IMMEDIATE` 开启事务（不在已开启的事务内嵌套 `BEGIN`，也不污染普通业务连接的延迟事务行为）。PG 在同一事务内通过 `tx.Exec("SELECT pg_advisory_xact_lock(?)")` 获取事务级咨询锁（用 `Exec` 而非 `Scan`，避免扫描 `void` 列）。
   - **同一事务内复查** `migrationApplied(tx, id)`：若已被另一进程写入完成标志，直接 `return nil`，跳过迁移体且不重复插入标志行。迁移体的所有 DDL/DML 都只使用该事务的 `tx` / `tx.Migrator()`，最后把 `INSERT INTO schema_migrations` 与业务写入放在**同一事务**提交；任一步报错（含中途坏 JSON 或外键违规）全部回滚（含已执行的加列与数据改写），不留半迁移状态。
3. **`structured_v2_cutover_v1` 在单事务内按固定表序执行**：
   - `telegram_configs`（先 `HasTable` 守卫）：幂等补 `bound_sender_id` 与 `bound_nonce`（`TEXT NOT NULL DEFAULT ''`，探测 `information_schema.columns` / `pragma_table_info(?)` 固定返回列，不用 `SELECT * LIMIT 0`）；按谓词 `WHERE bound_sender_id IS NOT NULL AND (bound_nonce IS NULL OR bound_nonce = '')` 为已绑定但无 nonce 的行逐行回填加密随机 32 位十六进制 nonce；已有非空 `bound_nonce` 原值保留，未绑定行保持不伪造。`bound_sender_id` 与 `bound_nonce` 保留不删；`telegram_message_id` 属于 `action_proposals` 表，不在 `telegram_configs` 表。
   - `action_proposals`：幂等加 `target_name`、`telegram_message_id`；从 `args_json`（解包 `payload.symbol`/`payload.name` 等业务字段，其次已有 `target_name` 或旧 `title` 内目标名，绝不查当前 DB 改名后的交易员名）填充 `target_name`；把 `diff`、`warnings`、`options` 与 `result` 原位改写为 v2 结构（`result` 经安全白名单清洗，内部 A9 归属字段只留库内 `result`）。含旧 `title` 列时把两渠道所有 `pending` 行更新为 `superseded`，不改 `expires_at`/`created_at`/`updated_at`，不动 `executing` 与终态状态；行数与非 pending 状态集合事务内自检。最后对仍存在的 `title`/`summary`/`data_reliability`/`lang` 四列执行原生 `ALTER TABLE ... DROP COLUMN`（不删 `args_json`、`parameter_digest`、`options`、`telegram_message_id`）。标记删除后在已是 v2 的库上重跑不会把新 `pending` 卡再次作废（有 `title` 列存在性守卫，且 `RunMigrations` 正常按完成标志跳过）。
   - `agent_task_events`：**只原位 `UPDATE payload, size_bytes` 工具事件**，绝不删除或重插事件行，`seq`/`source_seq`/`type` 连续不变；`action_proposal` 历史事件原位转换为 v2 卡片 JSON（找不到对应提案行时写只读墓碑 `proposal_id` + `read_only:true`，不带 `status`）。
   - `agent_tasks`：把已压缩快照原位转换为 v2 `AgentTaskSnapshot`（`tools` 仅 `seq/call_id/kind/state/target_label?/account_choices?`，保留原工具 `state`，已压缩旧快照缺失 `state` 时确定性回退 `OK==nil -> unknown`、`false -> failed`、`true -> completed`；`proposals` 只含按创建时间排序去重的 `proposal_id` 引用；`task_id`/`state`/`terminal_reason`/`text`/`prompt_tokens`/`completion_tokens`/`event_count`/`last_seq`/`snapshot_seq` 原样保留），同步重算未压缩事件的字节统计，不改 `updated_at`。
   - SQLite 提交前通过行扫描执行 `PRAGMA foreign_key_check`（用 `Raw(...).Rows()` 逐行读取而非标量 `Scan`），返回非 0 行即报错回滚整个事务。
   - 整个迁移**不发起任何外部出站 HTTP、交易所或模型调用**。
4. **PG 连接池缓存说明**：后端 PG 连接使用 `PreferSimpleProtocol: true`，避免在同一连接池上先执行查询、后执行 `DROP COLUMN` 时出现驱动缓存计划返回列数变化（`SQLSTATE 0A000 cached plan must not change result type`）的错误。不要在迁移/探测 SQL 中写 `SELECT * ... LIMIT 0`。
5. **HTTP 与 mTLS 就绪门禁（`MissingMigrations()`）**：`MissingMigrations()` 签名为 `([]string, error)`，只有当 **`err == nil && len(missing) == 0`** 时门禁放行；缺失迁移（`len(missing) > 0`）**或**查询出错（`err != nil`）一律拒绝。
   - 门禁中间件在 Gin 根引擎挂载 CORS 与任何路由之前挂载（`NewServer` 中 `router.Use` 与 `setupRoutes()` 首行幂等挂载），因此覆盖**所有公开 HTTP 路由**：包括 `GET /api/health`（以及 `/api/health` 其他方法）、`/api` 下所有业务路由、`main.go` `NewServer` 之后经 `RegisterAgentHandler` 注册的 `/api/agent/...` 路由、非 `/api` 根路径路由，以及 mTLS 监听器的根路由。
   - 未就绪时统一返回 HTTP `503` 与 `{"code":"MIGRATION_INCOMPLETE","params":{}}`（`Cache-Control: no-store`），不泄露数据库错误原文。
   - mTLS Harness 内部回调的 5 个 handler（任务接受、工具执行、凭证签发、事件回传 `ReturnEvent`、任务状态）第一行独立执行 `requireMigrationsReady` 检查，同样在未就绪时返回 `503`。
   - 健康且迁移完整时 `GET /api/health` 保持 HTTP `200` 与原响应体 `{"status":"ok"}`，其他路由正常鉴权与返回。
6. 检查既有策略 v2 与执行账本迁移结果（`strategy_config_backup`、历史反手 `-open` 与人工加毫秒双段证据、`legacy_flag_conflict` / `multiple_desired_running` / `version_unverified` 受限结果）按原规则保留，不在本次 v2 格式切换中放宽。

## 5. 验证（另一连接独立回读）

1. **双库一致性**：使用**第二个独立数据库连接**核对迁移清单：
   - 全新库 `schema_migrations` 恰好有 **17** 个不同迁移 ID，`structured_v2_cutover_v1` 恰好 1 行；从旧版升级的库原 16 个完成标志行保持不变，`structured_v2_cutover_v1` 恰好新增 1 行。
   - `action_proposals` 存在 `target_name` 与 `telegram_message_id` 列，不再存在 `title`、`summary`、`data_reliability`、`lang` 四列；`args_json`、`parameter_digest`、`expires_at` 列仍在。`telegram_configs` 存在 `bound_sender_id`、`bound_nonce` 两列（`telegram_message_id` 属于 `action_proposals`，**不在** `telegram_configs`）。已绑定行（`bound_sender_id IS NOT NULL`）的 `bound_nonce` 均非空：迁移前已有非空 nonce 原值保留（可为非随机格式），迁移前为空的已绑定行回填互不相同的 32 位十六进制随机 nonce。
   - `agent_task_events` 行数与 `seq` 序列与迁移前完全一致（无删除、无空洞）；`tool_granted`/`tool_result` 行的 `payload` 只含 `call_id`/`kind`/`state` 及可选 `target_label`/`account_choices`（`account_choices` 元素只有 `exchange_id`/`exchange`/`name`/`account_name`/`testnet` 五个字段），不含 `args`、`result` 原文或 `name`/`ok`。
   - SQLite 执行 `PRAGMA foreign_key_check;` 返回 **0 行**；`foreign_key_check` 无孤儿外键。关键唯一索引（`idx_orders_exchange_unique`、`idx_fills_exchange_unique`、`idx_funding_flow_unique`、`idx_recalc_pending_unique` 等）完整。`exchanges` 与 `ai_models` 原始加密凭据与迁移前哈希一致，日志零明文秘密。
   - 重复执行 `RunMigrations()` 或正常重启后端 `store.New`：`MissingMigrations()` 返回 `len==0 && err==nil`，迁移后新建的 `pending` 提案状态与**原始 `expires_at`** 完全不变，不重复作废、不延长有效期。

   下面每条 SQL 都是**单语句违规查询**：在迁移后的库上用另一独立连接逐字执行（SQLite 用 `sqlite3 <DB_PATH> "<SQL>"`，PostgreSQL 用 `psql "<PG_DSN>" -v ON_ERROR_STOP=1 -Atc "<SQL>"`），**通过标准是退出码为 0 且标准输出为 0 行（空结果）**；返回任何一行即代表该项核对失败，`detail` 列给出具体问题。切勿只看客户端退出码而忽略非空结果（只读 SELECT 本身总是退出 0）。脚本化封装须同时断言输出为空串，非空则退出非 0 阻断流程。缺列/错表列负面对照（在隔离副本事务内回滚）：删去 `action_proposals.telegram_message_id`、加回 `action_proposals.title`、向 `telegram_configs` 错加 `telegram_message_id` 或把已绑定行 `bound_nonce` 置空时，对应 SQL 必须返回非 0 行。

   SQLite 列核对（`action_proposals` 与 `telegram_configs` 两表分别核对）：

   ```sql
   /* dialect: sqlite */
   SELECT 'missing_action_proposals_column' AS problem, req.col AS detail
   FROM (SELECT 'target_name' AS col UNION ALL SELECT 'telegram_message_id' UNION ALL SELECT 'args_json' UNION ALL SELECT 'parameter_digest' UNION ALL SELECT 'expires_at') req
   WHERE NOT EXISTS (SELECT 1 FROM pragma_table_info('action_proposals') p WHERE p.name = req.col)
   UNION ALL
   SELECT 'forbidden_action_proposals_column', p.name
   FROM pragma_table_info('action_proposals') p
   WHERE p.name IN ('title', 'summary', 'data_reliability', 'lang')
   UNION ALL
   SELECT 'missing_telegram_configs_column', req.col
   FROM (SELECT 'bound_sender_id' AS col UNION ALL SELECT 'bound_nonce') req
   WHERE NOT EXISTS (SELECT 1 FROM pragma_table_info('telegram_configs') t WHERE t.name = req.col)
   UNION ALL
   SELECT 'wrong_table_column_telegram_message_id_on_telegram_configs', t.name
   FROM pragma_table_info('telegram_configs') t
   WHERE t.name = 'telegram_message_id';
   ```

   PostgreSQL 列核对（同样两表分别核对，`table_schema = current_schema()`）：

   ```sql
   /* dialect: postgres */
   SELECT 'missing_action_proposals_column' AS problem, req.col AS detail
   FROM (SELECT 'target_name' AS col UNION ALL SELECT 'telegram_message_id' UNION ALL SELECT 'args_json' UNION ALL SELECT 'parameter_digest' UNION ALL SELECT 'expires_at') req
   WHERE NOT EXISTS (SELECT 1 FROM information_schema.columns c WHERE c.table_schema = current_schema() AND c.table_name = 'action_proposals' AND c.column_name = req.col)
   UNION ALL
   SELECT 'forbidden_action_proposals_column', c.column_name
   FROM information_schema.columns c
   WHERE c.table_schema = current_schema() AND c.table_name = 'action_proposals' AND c.column_name IN ('title', 'summary', 'data_reliability', 'lang')
   UNION ALL
   SELECT 'missing_telegram_configs_column', req.col
   FROM (SELECT 'bound_sender_id' AS col UNION ALL SELECT 'bound_nonce') req
   WHERE NOT EXISTS (SELECT 1 FROM information_schema.columns c WHERE c.table_schema = current_schema() AND c.table_name = 'telegram_configs' AND c.column_name = req.col)
   UNION ALL
   SELECT 'wrong_table_column_telegram_message_id_on_telegram_configs', c.column_name
   FROM information_schema.columns c
   WHERE c.table_schema = current_schema() AND c.table_name = 'telegram_configs' AND c.column_name = 'telegram_message_id';
   ```

   迁移标记与 `bound_nonce` 行核对（两库通用）：

   ```sql
   /* dialect: both */
   SELECT 'migration_count_not_17' AS problem, CAST(cnt AS TEXT) AS detail
   FROM (SELECT COUNT(*) AS cnt FROM schema_migrations) m WHERE m.cnt <> 17
   UNION ALL
   SELECT 'structured_v2_cutover_marker_not_1', CAST(cnt AS TEXT)
   FROM (SELECT COALESCE(SUM(CASE WHEN id = 'structured_v2_cutover_v1' THEN 1 ELSE 0 END), 0) AS cnt FROM schema_migrations) s WHERE s.cnt <> 1
   UNION ALL
   SELECT 'bound_row_empty_nonce', CAST(cnt AS TEXT)
   FROM (SELECT COUNT(*) AS cnt FROM telegram_configs WHERE bound_sender_id IS NOT NULL AND (bound_nonce IS NULL OR bound_nonce = '')) b
   WHERE b.cnt <> 0;
   ```

   SQLite 外键完整性（仅 SQLite 执行）：

   ```sql
   /* dialect: sqlite */
   PRAGMA foreign_key_check;
   ```
2. **就绪门禁与恢复状态**：
   - 迁移完整时 `GET /api/health` 返回 HTTP `200`（`{"status":"ok"}`）。在隔离副本上临时删除 `structured_v2_cutover_v1` 的 `schema_migrations` 行或用故障注入令 `MissingMigrations()` 返回错误，确认 `GET /api/health` 与 mTLS 回调均返回 `503`（验证后恢复该标志行再重测）。
   - 调用鉴权 `GET /api/workspace/recovery` 或 `./scratch/deploy recovery check --url <url> [--token <t>]`，核对受限/恢复原因；不得以 HTTP 200 误判为可放行。
3. **旧提案与在途提案行为**：
   - 切换前遗留、已被迁移作废的 `pending` 卡（在 `recent_proposals` 中可见、`status='superseded'`）：向其调用 `POST /api/agent/proposals/<legacy_id>/confirm` 或 `cancel`，返回 **HTTP `409`** `{"code":"PROPOSAL_ALREADY_RESOLVED","params":{}}`（若携带 `session_version` 时按会话代校验契约返回对应结构化错误码），**零派发、零下单、零撤单**。
   - 完全不存在的提案 ID 或跨用户/跨渠道访问返回 **HTTP `404`** `{"code":"PROPOSAL_NOT_FOUND","params":{}}`，不泄露对象是否存在。
   - 迁移时处于 `executing` 的提案：不在迁移中改状态；按现有 `ReconcileTradeProposalRowForRead` 与活动认领（live claim）契约核对执行意图与回执，未知结果进入 `pending_verification`/`not_sent`/`close_incomplete` 等真实阶段文案，绝不冒充普通 `confirmed`。

## 6. 回退（仅限升级水位核对证明“零新写”时；替代本次升级对 `CheckRollbackSafety` 的使用）

**关键区分**：`store.CheckRollbackSafety(db)` 的函数签名与实现保持 **100% 原样**，继续只服务于 `store/strategy.go` 的 `RestoreStrategyConfigBackup`（策略配置备份恢复——只要任一 `newWriterTables` 有行就返回 `forward_repair_only`）。本次 v2 升级前 `action_proposals`/`agent_tasks` 已有历史行，升级后还合法执行了原位清洗与旧 `pending -> superseded`，因此**本次升级的回退判断改用 `CaptureUpgradeWatermark` / `VerifyUpgradeWatermark`**，不得用 `CheckRollbackSafety` 判断本次切换，也不得修改它的签名或原调用方。

`VerifyUpgradeWatermark` 只在以下全部成立时判定可回退，且**通过条件必须同时满足 `err == nil` 与 `report.SafeToRollback == true`**（`report.Action == "rollback_to_backup"`）：

- `baseline.Version == 1` 且各映射字段非 nil（`TableCounts`、`Proposals`、`TaskCursors`、`AccountGrants`、`ExecutionIntents`、`ProposalResults` 均非 nil，`PresentTables` 非空）；`db` 非 nil；`action_proposals`、`agent_tasks`、`account_execution` 等必需表存在且所有读取查询成功。基线内部自洽校验：`Proposals`/`TaskCursors`/`AccountGrants` 键数与 `TableCounts` 中对应表行数一致，`ProposalResults` 键集与 `Proposals` 完全一致，`ExecutionIntents` 键数与 `execution_intents` 行数一致。**任何查询失败、表缺失、`nil` 句柄、零值、缺失/null 的新 map 字段或伪造空 map 基线都返回非 nil `error` 且 `SafeToRollback=false`、`Action="forward_repair_only"`（`Differences["baseline"]` 标明 `unprovable_baseline` 原因，宁可不可回退，不可误放行）。**
- 水位基线中的表集合与表行数未变；基线内每张提案的 `status`、`parameter_digest`、`operation_id`、`updated_at` 与脱敏后规范化 `result` 指纹（`SanitizeStoredProposalResult` 后 JSON 的 sha256）均未变。**唯一豁免**是迁移自身的 `pending -> superseded`（且 `parameter_digest`、`operation_id` 与脱敏 `result` 指纹必须完全一致）；不存在新增提案 ID，也不存在基线提案被删除或同数替换 ID。
- `execution_intents` 逐行整列内容哈希（`ExecutionIntents` map，键为 `id`）必须完全一致：既有意图哪怕只在原地推进 `stage`（如 `prepared -> sent`）、写入 `exchange_order_id`、改变 `filled_quantity` 或 `epoch`，或者改后回填原 `updated_at` 时间戳，都会被检出；新增意图（含回填一周前 `created_at` 的 `prepared` 意图）、删除意图、或删除一行的同时补另一 ID 保持总行数不变同样判为不可回退。
- 每个任务的 `last_seq|event_count|status|cleared|session_generation` 完全一致，无新增任务；`account_execution` 授权键、`user_id`、`trader_id`、`epoch`、`status` 完全一致，无新增授权、代次变更、状态变更或授权撤销。
- 因此，迁移后哪怕只发生一次新提案建卡、一次未发单的 `prepared` `execution_intents` 意图写入、一次既有意图原地推进（如 `prepared -> sent` 或成交量变化）、一次 `executing` 提案在 `status`/`operation_id` 不变下向 `result` 写入成交数量、一次账户授权/epoch/撤销变更、一次新任务事件游标推进或会话清除代次推进、或历史提案状态/结果被篡改，都会使 `SafeToRollback=false`、`Action="forward_repair_only"`、`Differences` 非空（真实差异场景 `err == nil`，基线不可证或查询失败场景同时返回非 nil `err`）。

**部署窗口与回退核对的固定时序**（`capture` 与 `verify` 都是纯只读、绝不触发迁移）：

1. 按 §3 完全停止并隔离全部旧写入者（旧后端、旧 Harness、旧前端写入口），确认无任何进程持有数据库写连接。
2. 按 §1 对数据库做一致性备份并核对 SHA/可读性。**备份与基线都在同一“零写窗口”内完成**（备份在停写后抓，基线也在同一停写窗口抓）。
3. 在**尚未迁移的预升级库**上运行下方片段的 `capture`，保存 `<baseline.json>`（权限 `0600`）。`capture` 直接用 `gorm.Open` 打开底层数据库并在事务内执行只读查询后 `ROLLBACK`，绝不调用 `store.New`、`store.NewWithConfig`、`InitGorm*`、`AutoMigrate` 或 `RunMigrations`，因此不会改 `schema_migrations`、不会删列、不会作废 `pending` 卡。捕获后用只读查询确认 `has_title` 仍为 `true`、`schema_migrations` 仍为 16 行。
4. 使用新版制品启动后端（或执行正式迁移命令），由 `store.RunMigrations()` 完成一次性 v2 迁移；确认 `MissingMigrations()` 为 `len==0 && err==nil`、`GET /api/health` 返回 HTTP `200`（门禁恢复）。迁移期间无任何新业务写入时，后续 `verify` 对迁移后库核对预升级基线必须仍返回 `SafeToRollback=true`（迁移自身的 `pending -> superseded`、四列删除与字段规范化已按上述白名单豁免）。
5. 需要判断能否回退时，先按 §6 第 2–3 步停止全部新写入者；对**迁移后目标库**（或恢复到独立隔离库的切换前备份副本）运行下方 `verify`（同样只读、绝不迁移被核对库），并以其**退出码为 0 且 stdout JSON 中 `safe_to_rollback` 为 `true`** 作为继续回退演练的必要条件。`SafeToRollback=false`、退出码非 `0`、基线缺失/不可证或有任何未解释差异时，**严禁覆盖备份或降版回退，只做 §7 前向修复**。

允许回退前还必须逐项人工核实并演练：

1. 在**独立隔离副本**上先演练恢复与旧版本启动（不在生产原库直接试错）。检查 `err` 为 `nil` 且 `report.SafeToRollback == true`。
2. **完全停止新版后端、前端与 Harness**（包括所有写入者、回调与定时器），确认没有进程再持有该数据库或执行锁卷，避免边恢复边写入。
3. 恢复**切换前同一代数据库备份**（SQLite 一致性备份文件替换；PG 恢复到干净临时库核验后切换）与**完全匹配的旧二进制 + 旧 Web 静态资源**。**严禁**只回退数据库而保留新版前端，或只换旧二进制而保留已删除四列的 v2 库。
4. **回退不等于撤单，也不等于撤销账户授权**：回退数据库快照不会取消交易所已成交订单，也不会恢复已被新系统撤销的交易所权限或账户运行资格；严禁借回退把已撤销的权限重新写回或覆盖切换后已发生的新交易/外部成交。
5. **恢复旧进程前必须重新核对交易所外部事实**：用只读接口/交易所查询核对当前真实持仓、止损/止盈保护挂单、普通/网格挂单与切换窗口内的成交、撤单和资金费，确认外部事实与恢复后的账本一致、无漏单与重复下单风险后，再按原恢复清单逐个放行自主交易。

可复用的只读 Go 校验片段（只用 `gorm.Open` 打开底层连接并在事务内只读后回滚，绝不调用 `store.New`/`NewWithConfig`/`AutoMigrate`/`RunMigrations`；连接参数从环境变量传入，禁止把密码写进命令历史或文档）：

```go
//go:build ignore

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"nofx/store"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

var errReadOnlyRollback = errors.New("watermark read-only transaction rollback")

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
}

func openDB() *gorm.DB {
	if dbPath := os.Getenv("WATERMARK_SQLITE_PATH"); dbPath != "" {
		gdb, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
		must(err)
		return gdb
	}
	dsn := os.Getenv("WATERMARK_PG_DSN")
	if dsn == "" {
		port := os.Getenv("NOFX_TEST_PG_PORT")
		if port == "" {
			port = "5432"
		}
		sslmode := os.Getenv("NOFX_TEST_PG_SSLMODE")
		if sslmode == "" {
			sslmode = "disable"
		}
		dsn = fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
			os.Getenv("NOFX_TEST_PG_HOST"), port, os.Getenv("NOFX_TEST_PG_USER"),
			os.Getenv("NOFX_TEST_PG_PASSWORD"), os.Getenv("NOFX_TEST_PG_DB"), sslmode)
	}
	gdb, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{})
	must(err)
	return gdb
}

// Usage:
//   capture (pre-upgrade DB, before starting new binary):
//     WATERMARK_SQLITE_PATH=<DB_PATH> go run watermark_cli.go capture <baseline.json>
//     (or PG env NOFX_TEST_PG_HOST/PORT/USER/PASSWORD/DB or WATERMARK_PG_DSN) go run watermark_cli.go capture <baseline.json>
//   verify (after migration, or on isolated backup copy):
//     same env, subcommand verify <baseline.json>; exit 0 ONLY when rollback is allowed.
func main() {
	if len(os.Args) != 3 || (os.Args[1] != "capture" && os.Args[1] != "verify") {
		fmt.Fprintln(os.Stderr, "usage: watermark_cli capture|verify <baseline.json>")
		os.Exit(1)
	}
	mode, file := os.Args[1], os.Args[2]
	gdb := openDB()
	sqlDB, err := gdb.DB()
	must(err)
	defer sqlDB.Close()

	var wm store.UpgradeWatermark
	var rep store.UpgradeWatermarkReport
	var verifyErr error
	txErr := gdb.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SET TRANSACTION READ ONLY").Error; err != nil {
				return err
			}
		}
		switch mode {
		case "capture":
			var err error
			wm, err = store.CaptureUpgradeWatermark(tx)
			if err != nil {
				return err
			}
		case "verify":
			raw, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &wm); err != nil {
				return err
			}
			rep, verifyErr = store.VerifyUpgradeWatermark(tx, wm)
		}
		return errReadOnlyRollback
	})
	if txErr != nil && !errors.Is(txErr, errReadOnlyRollback) {
		must(txErr)
	}

	if mode == "capture" {
		b, err := json.MarshalIndent(wm, "", "  ")
		must(err)
		must(os.WriteFile(file, b, 0o600))
		fmt.Println("captured watermark version", wm.Version)
		return
	}
	out, _ := json.Marshal(rep)
	fmt.Println(string(out))
	// Exact pass rule: err == nil && rep.SafeToRollback == true. Anything else forbids rollback (exit 2).
	if verifyErr != nil || !rep.SafeToRollback {
		os.Exit(2)
	}
}
```

注：将该片段保存为仓库根目录下的临时文件 `watermark_cli.go`（带 `//go:build ignore` 以免被 `go build ./...` 收录，用完删除）；连接参数全部从环境变量（`WATERMARK_SQLITE_PATH`、`WATERMARK_PG_DSN` 或 `NOFX_TEST_PG_*`）传入，不要把密码写进 shell 历史。

**`capture` / `verify` 退出码语义**：

- `capture`：仅在只读抓取成功并写出 `<baseline.json>` 时退出码 `0`；任何读取或写文件失败退出非 `0`。`capture` 永不迁移库，也不输出 `Database initialized`。
- `verify`：仅当 `verifyErr == nil` 且 `report.SafeToRollback == true` 时退出码 `0`；其余一切情况（`SafeToRollback == false`、`Action == "forward_repair_only"`、基线不可证返回非 nil `err`、参数或文件错误）程序内部均以非 `0` 退出（正常跑完核对但不可回退时 `os.Exit(2)`，stdout 仍打印完整 JSON 报告供排障）。
- **`go run` 包装器的退出码注意**：`go run` 在子进程 `os.Exit(2)` 时会在 stderr 打印 `exit status 2`，但外层 `go run` 进程自身返回的退出码是 `1`（非 `0` 可正确阻断脚本化回退，但若脚本写死 `== 2` 比较需先编译二进制）。如需精确区分退出码 `2`（水位不可回退）与 `1`（用法/IO/SQL 错误），用 `go build -o <临时目录>/watermark_cli watermark_cli.go` 编译后直接执行该二进制。自动化脚本一律以“退出码非 `0` 即禁止回退”为准，绝不用 `|| true` 吞掉退出码。

## 7. 前向修复（不满足水位回退条件或存在新写入时严禁回退）

触发任一条件即进入前向修复，严禁覆盖备份或降回旧执行器：

- 本次 v2 切换：`VerifyUpgradeWatermark` 返回非 nil `error`（不可证）或 `report.SafeToRollback == false`（`Action == "forward_repair_only"`，详见 `Differences`）。
- 策略配置备份恢复场景：`store.CheckRollbackSafety` 返回 `forward_repair_only`（`RestoreStrategyConfigBackup` 会直接返回 `ErrForwardRepairRequired` 拒绝执行），或 `RestoreStrategyConfigBackup` 因新写入拒绝。

处理步骤：

1. **严禁覆盖数据库或降回旧二进制/旧前端**（旧执行器不识别 `account_execution` 代次、锁卷与 `execution_intents`，降级会导致重复下单或保护丢失）。
2. 冻结增险动作（停止自主开仓/加仓与新的确认卡执行，保留平仓、减仓、取消、止损保护与对账）。
3. 完整保留新账本（`trader_fills`、`trader_fill_legs`、`trader_funding_entries`、`trader_contribution_snapshots`）与所有未决 `execution_intents`、`protection_replacements`，以及迁移后新建的任务事件与提案记录。
4. 保持受控保护与对账运行，按真实交易所回执核清每一条未决意图与保护缺口（特别是 `pending_verification`、`not_sent` 与 `close_incomplete`，先查交易所再决定人工动作，严禁盲目重发）。
5. 采用前向修复补丁发布，在隔离副本复验迁移与恢复后重新上线，确认 `GET /api/workspace/recovery` 恢复正常后再逐个放行增险。

## 8. Web 客户端切换、无 `'guest'` 隔离与旧页处置（D5 步骤 4、N7）

1. **单格式 v2 消费**：Web 只解析 v2 字段：
   - `ActionProposal` 读取 `proposal_id`、`action_kind`、`target_name`、`diff[]`（`field`/`before`/`after`/`unit?`）、`affected_traders`、`warnings[]`（`{code, params}`）、`options[]`（`key`/`style`/`target_trader_id?`/`target_trader_name?`）、`expires_at`、`status`、`code`、`params`、`result`（白名单安全业务字段）。`title`、`summary`、可靠度文案、`parameter_digest`、`error_message` 与 `result.message` 均不再出现在类型与渲染中。
   - 卡片标题、差异字段/枚举值、警告、按钮标签/说明、失败原因、阶段与结果摘要全部由 `proposalV2Labels.ts` + `translations.ts` 按 `code`/`field`/`key`/`params` 和当前 `language` 即时渲染。zh/en 切换 **0 网络请求、0 模型调用**，不改变 `target_name`、`expires_at`、已选分叉交易员、提案状态或助手自由文本；`params.occupant_name`（冻结归属名）在两种语言下保持同名。
   - 所有提案/任务 HTTP 非 2xx 错误按 `{code, params, operation_id?, proposal?}` 解析：`AgentApiError.message` 是安全常量 `Request failed (<status>)`，界面绝不展示 `err.message` 或 `record.error`，统一展示 `formatProposalReason(err.code, err.params, language)`。`params` 经正向白名单过滤（剥离 `occupant_owner_user_id`、`account_key`、`*_error` 等内部/原始键，保留 `lifecycle_id`/`revision`/`current_revision` 等绑定参数）。
2. **无 `'guest'` 存储与无 `userId` 零读写（N7、Task 2.9）**：
   - `chatStorageKey`、`chatDraftStorageKey`、`sessionVersionStorageKey`、`clearEpochStorageKey` 在缺少有效 `userId`（`undefined`/`null`/空串/纯空白）时返回 `undefined`；所有 `agentChatStorage` 读写函数在触碰 `localStorage` 的 `getItem`/`setItem`/`removeItem` **之前**提前返回（读返回空值、写返回 `false`、清除返回 `0`），不写也不读任何 `'guest'` 键，也不再删除匿名键或 `localStorage.clear()` 全清（保留长期偏好如语言、模型选择、界面偏好）。
   - 显式清除当前用户会话（`clearAgentMessages`）只清理该 `userId` 自己的聊天键、草稿、递增自己的清除代次并移除旧共享键 `nofxi-agent-chat`，不触碰其他登录用户的键。
   - 退出登录（`AuthContext.logout`）、收到 401 未授权事件（`AuthContext.handleUnauthorized` 与 `httpClient.ts` 401 分支）以及登录切换到不同用户（`handlePostAuthSuccess`）时，**同步**调用 `useAgentChatStore.getState().clearAllSessionMemory()`：一次性清空 `messages`、`draftText`、`loading`、`hydrated`、`activeUserId` 并中止活动 SSE 流（`AbortController.abort()`）。切换登录用户后按新 `userId` 的独立键重新水合并重新拉取服务端会话，前一位用户草稿无法被读取。
3. **旧离线页、旧本地缓存与旧事件不得激活按钮或重置期限**：
   - 页面恢复在线或重新挂载时，以 `GET /api/agent/session`（`pending_proposals` 与 `recent_proposals`）和任务事件/SSE 快照重建卡片；仅在本地缓存里存在、而服务端本轮快照中已不存在的旧 `pending` 卡会被标记为 `alreadyResolved`（不可操作），服务端明确非 `pending` 的卡按服务端真实 `status` 覆盖，服务端仍 `pending` 的旧快照绝不把本地已确认/失败/失效的卡降级回可确认状态。
   - `parseActionProposal` 对缺失或未知 `status` 返回 `null`（不落入 `'pending'`），卡片永不显示确认/取消按钮；`action_proposal_resolved` 若携带未知 `status`，保留原状态并设置 `alreadyResolved: true` 与 `reconcileRequired: true`（非可操作，不伪造 `confirmed`）。
   - 不带卡片载荷的裸 `PROPOSAL_EXECUTION_FAILED`（HTTP 500）不把本地卡伪造成 `failed`，保留原 `status` 并设置 `reconcileRequired: true` 锁与结构化 `errorCode`，同时用 `GET /api/agent/session` 核对真实状态；只要服务端仍为 `pending`，就保持不可重复点击锁，直至用户在最新会话状态上重新发起或服务端明确终态。裸 `409`（如 `409 POSITION_REF_STALE`）绝不按状态码一刀切判为 `PROPOSAL_ALREADY_RESOLVED`：`POSITION_REF_STALE` 保留 `params.lifecycle_id`/`revision`/`current_revision` 供重绑提示，`409 PROPOSAL_STALE` 才替换为服务端重新下发的 `proposal` 卡片。
   - 每张原卡的 `expires_at` 由服务端固定：重放、`action_proposal` 去重合并、`PROPOSAL_STALE` 重展示以外的普通合并、正常重启、迁移重跑与语言切换都**绝不延长或重置原卡 `expires_at`**；只有服务端明确下发的新 `proposal_id` 卡（如 `PROPOSAL_STALE` 重新生成的卡）才携带它自己的新期限。
   - v2 `AgentTaskSnapshot.proposals` 只是 `{proposal_id}` 引用列表，前端**绝不**仅凭快照引用合成可确认卡片；卡片数据只来自 SSE `action_proposal` v2 卡片事件或 `GET /api/agent/session` 的完整 v2 卡片。快照与事件中的工具项按 `call_id` 去重与合并（`running` 不覆盖非 `running`；任务终止时仍未完成的 `running` 归为 `unknown`，不冒充 `completed`；`OK:true` 但业务结果含 `error` 的工具调用在服务端已标 `failed`，实时 SSE、压缩快照与会话恢复三处一致显示失败），旧缓存里缺少 `call_id`/`state` 的派生工具行不会与真实事件流重复计数。
   - 工具 `kind` 只映射到本地化短名称（未知 `kind` 显示本地化“其他工具/Other tool”，绝不原样显示函数名、`kind` 字符串、`call_id`、参数或日志/路径）；只有 `completed` 状态的变更类 `kind`（`trader_write`/`strategy_write`/`exchange_write`/`model_write`/`trade_execute`/`watchpoints_write`）触发结束时的范围刷新。
4. **现场切换与回退演练核对单（每次升级/回退前在隔离副本执行并留档）**：
   - 记录演练基线库 SHA/行数、迁移前后 `expires_at` 快照对照、`PRAGMA foreign_key_check` 输出（0 行）、`schema_migrations` 17 行清单。
   - 演练“迁移 -> 新写 1 条提案/1 条 `prepared` 意图/1 次授权代次变更/1 次会话清除”分别触发 `VerifyUpgradeWatermark` 返回 `SafeToRollback=false`。
   - 演练“零新写 -> `VerifyUpgradeWatermark` 返回 `SafeToRollback=true` -> 停止新进程 -> 恢复备份到**另一个空库** -> 用同代旧二进制在副本启动核对”完整链路。
   - 演练“旧离线浏览器页恢复 -> 无新 POST、未激活失效卡按钮、原 `expires_at` 不变、登出后内存与草稿清空且未写 `'guest'` 键”。
