# 首次切换 Runbook（双库迁移与三服务启用）

本文档说明从旧版双服务架构（基线 `af2a96e2`）首次切换到三服务架构（前端 + Go 后端 + 独立 Harness）及统一执行/账本存储时的标准操作步骤、验证清单、回退条件与前向修复规程。

> 生产数据操作须另行授权。本文档不授权对常驻栈（`8888` / `1188`）执行写入或删除。

## 账户分配原则（AC-09）

- 新实盘账户默认归属**主栈**（`NOFX_DEPLOYMENT_ID=nofx-main`）。
- 送测栈（`NOFX_DEPLOYMENT_ID=nofx-dev-offline`）仅使用模拟端点（`GATE_API_BASE_PATH` 指向隔离假上游）或经过明确分配且与主栈互斥的独立子账户。
- 主栈与送测栈共享同一个受控执行锁卷（详见 [三服务部署与跨环境锁域](three-service-deployment.zh-CN.md)），容器退出不会抢占归属；换环境必须执行显式交接。

## 1. 备份（不可跳过）

在停止旧进程或执行任何迁移前，为**两个数据库**分别生成同一代可恢复快照，并与当前制品 SHA 绑定存放：

- **SQLite**：先确认无写入或使用 `sqlite3 <db> ".backup '<backup_dir>/data-<sha>.db'"` 生成一致性备份，记录文件 SHA-256。
- **PostgreSQL**：使用 `pg_dump -Fc --no-owner --no-acl` 导出至 `<backup_dir>/pg-<sha>.dump`，记录 SHA-256，并在临时空库执行一次 `pg_restore --list` 校验可读。
- **配置与密钥**：离线保管 `.env`、加密密钥与证书目录；禁止将私钥、API Key、Secret 或 Passphrase 写入文档、日志或工单评论。
- **原始制品**：记录旧版二进制来源提交（基线 `af2a96e2`）及哈希，保留可供无新写入情况下回退的同代制品。

## 2. 责任盘点（SQLite 与 PostgreSQL）

在启用新写入权前，分别盘点两库及交易所外部事实：

1. **交易员与运行意愿**：列出 `traders` 中 `is_running=true`、`last_stopped_at IS NOT NULL` 或 `last_stop_reason <> ''` 的记录。标出“旧标志仍为真但存在停止证据”的冲突行（迁移将标为 `legacy_flag_conflict` 并保持 `desired_state=stopped`、`runtime_status=restricted`，保留原始 `is_running=true` 供审计）。
2. **账户与凭证映射**：列出 `exchanges` 绑定关系，确认同一真实资金账户（UID / 子账户）是否跨用户或跨主/测两栈重复配置。记录加密字段哈希（不输出明文），用于迁移后比对。
3. **运行版本证据**：确认每个运行中交易员是否拥有经验证的原策略版本快照；取不到的运行实例迁移后将保持 `run_strategy_version=0` 并进入 `version_unverified` 受限态，严禁从最新保存配置倒推。
4. **遗留仓位与挂单**：从交易所核对真实持仓、止损/止盈挂单、网格挂单与在途委托；记录待停止标记（`stop_pending`）与未决人工操作。
5. **待确认提案**：迁移前的内存待确认提案没有持久授权记录，切换后全部失效；通知相关用户重新发起提案。

## 3. 隔离旧写入者（先隔离，后启用）

旧版二进制不识别 `account_execution` 代次、`execution_intents` 与执行锁卷，因此**必须先完全隔离旧写入者**再启动新执行权：

1. 冻结配置修改与自主下单入口（停止前端写入或下线旧 API 入口）。
2. 向旧后端进程发送 `SIGTERM` 并等待完全退出，核验进程不存在且监听端口释放（不得只看容器健康状态）。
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

## 4. 执行切换与一次性迁移

1. 使用新版制品启动后端，由 `store.RunMigrations()` 在**每个迁移独立事务**内完成升级并写入 `schema_migrations` 完成标志：
   - 失败即回滚该事务且不写完成标志，后端拒绝继续启动，不会进入恢复或发布半成品。
   - `manager.LoadTradersFromStore` 与 `LoadUserTradersFromStore` 在进入恢复前校验 `store.MissingMigrations()` 为空，缺失任何完成标志时拒绝启动写入者。
2. 检查策略 v2 迁移备份表 `strategy_config_backup` 与 `schema_migrations` 行数：
   - AI 策略旧 `market_context`：`overview` 与 `fear_greed` 一一映射，`news_sentiment` 映射为 `btc_social`、`btc_news`、`gate_announcements`。
   - 网格策略旧运行从未注入参考，迁移为空数组 `[]`。
   - 坏行导致整事务回滚，修复源数据后可安全重跑。
3. 检查历史反手 `-open` 与人工加毫秒两行重建：
   - 通过 `EvidenceLedgerStore.ReconstructLegacyReversals` 将旧两行与原始交易所成交交叉验证。
   - 仅在委托号、币种、方向、价格、数量之和、费用之和与毫秒时间全部可证实时，才还原为同源双段（`trader_fill_legs`）并保留原始 `-open` 行作为证据。
   - 缺原始成交或任一字段不符时保留显式缺口（`Gaps`），不按后缀盲并，不伪造零值。
4. 检查冲突与受限结果：
   - 意愿冲突（`legacy_flag_conflict`）不凭单一旧标志复活，写入 `recovery_states` 与开放 `recovery_conflicts`，保留必要保护与对账。
   - 同账户多个 `desired_state=running` 写入 `multiple_desired_running` 开放冲突，禁止抢占；须由有权用户显式选择保留或全部停止。
   - 无可证原策略快照的运行实例标 `version_unverified`，等待用户显式启动确认。

## 5. 验证（另一连接独立回读）

1. **双库一致性**：使用**第二个独立数据库连接**核对迁移清单：
   - 所有注册迁移在 `schema_migrations` 中恰好存在 1 条记录。
   - 关键表行数、唯一约束与索引（`idx_orders_exchange_unique`、`idx_fills_exchange_unique`、`idx_funding_flow_unique`、`idx_recalc_pending_unique` 等）完整。
   - 引用完整（`trader_fills.order_id`、`traders.strategy_id`、`traders.exchange_id`、`trader_orders.run_id`）。
   - `exchanges` 与 `ai_models` 原始加密凭据与迁移前哈希完全一致，迁移日志与业务日志零明文秘密。
   - 重复执行 `RunMigrations()` 不改写任何行，也不覆盖用户迁移后产生的停止指令。
2. **恢复状态检查**：
   - 调用鉴权 `GET /api/workspace/recovery` 或 `./scratch/deploy recovery check --url <url> [--token <t>]`。
   - 存在 `legacy_flag_conflict`、`multiple_desired_running`、`version_unverified` 或未决意图时，接口返回 `restricted` / `recovering` 并列出原因与受影响范围；不得以 HTTP 200 误判为可放行。
3. **旧提案失效确认**：向 `POST /api/agent/proposals/<legacy_id>/confirm` 提交切换前内存 ID，确认返回 HTTP `404`（`PROPOSAL_NOT_FOUND`），前端提示过期/失效并引导重新提案。

## 6. 回退（仅限新写入发生前）

回退**仅在尚无新写入**时允许：

1. 先调用 `store.CheckRollbackSafety(db)` 核验所有新写入表（`account_execution`、`account_execution_audit`、`execution_intents`、`execution_intent_fills`、`protection_replacements`、`trader_contribution_snapshots`、`trader_contribution_boundary_marks`、`action_proposals`、`agent_sessions`、`agent_tasks`、`agent_task_events`、`stop_operations`、`trader_account_segments`、`position_lifecycles`、`position_management_periods`、`strategy_run_snapshots`、`trader_fill_legs`、`trader_fill_sync_cursors`、`trader_funding_entries`、`trader_funding_cursors`、`trader_recalc_cursors`、`trader_fill_conflicts`、`grid_execution_actions`、`grid_action_audits`、`grid_protection_checks`、`grid_execution_rounds`）行数均为 0。
2. 若确认 `safe_to_rollback=true`：
   - 停止新版进程与 Harness，确认无活动写入者。
   - 恢复**同一代**备份（SQLite 备份文件或 `pg_restore --clean` 恢复 `pg-<sha>.dump`）与**匹配制品**（基线 `af2a96e2` 二进制）。
   - **恢复执行前仍必须核对外部交易所事实**：回读最新持仓、保护挂单、普通/网格委托及切换窗口内的成交与资金费，确认无漏单或重复风险后方可恢复自主交易。

## 7. 前向修复（已有新写入时严禁回退）

一旦任意新写入表出现记录（`store.CheckRollbackSafety` 返回 `forward_repair_only`，`RestoreStrategyConfigBackup` 会直接返回 `ErrForwardRepairRequired` 拒绝执行）：

1. **严禁覆盖数据库或降回旧执行器**（旧执行器不识别 `account_execution` 代次、锁卷与 `execution_intents`，降级会导致重复下单或保护丢失）。
2. 冻结增险动作（停止自主开仓/加仓，保留平仓、减仓、取消、止损保护与对账）。
3. 完整保留新账本（`trader_fills`、`trader_fill_legs`、`trader_funding_entries`、`trader_contribution_snapshots`）与所有未决 `execution_intents`、`protection_replacements`。
4. 保持受控保护与对账运行，按真实交易所回执核清每一条未决意图与保护缺口。
5. 采用前向修复补丁发布，在隔离副本复验迁移与恢复后重新上线，确认 `GET /api/workspace/recovery` 恢复正常后再逐个放行增险。
