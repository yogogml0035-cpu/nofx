# 破坏性升级说明：统一 Harness 与交易员归属账本

本文档汇总本次架构切换（基线 `af2a96e2` → 候选版本）对页面路由、API 接口、策略配置格式、切换协调和回退边界的破坏性变更。实际操作步骤请配合阅读：

- [首次切换 Runbook（双库迁移与三服务启用）](first-switch-runbook.zh-CN.md)
- [三服务部署与跨环境锁域](three-service-deployment.zh-CN.md)

## 1. 页面入口与旧 hash 下线

| 变更项 | 原入口 / 行为 | 新入口 / 行为 |
| --- | --- | --- |
| 独立数据页 | `/data`、`#data` 独立页面、顶栏导航及全页轮询 | **已移除**。访问 `/data` 返回 404 页面；12 项市场参考统一并入 `/strategy`（策略编辑页「市场参考」区），仅展开时按需只读拉取 |
| 策略右栏预览/试跑 | `/strategy` 右侧提示词预览与试跑栏 | **已移除**。保留列表、宽幅双语编辑区、说明、Token 用量预估与保存校验 |
| 顶栏导航 | 含数据、排行榜等多入口 | 仅保留工作台（`/workspace`）、配置（`/traders`）、策略（`/strategy`）、帮助（`/faq`） |
| 兼容重定向路由 | `/dashboard`、`/competition` | 重定向至 `/workspace`、`/workspace?view=overview` |
| 独立助手页 | `/agent`、`#agent` | **已移除**。按 `ADR 0003` 取代说明，不再重定向至 `/workspace`，访问返回 404 页面；NOFXi 常驻于 `/workspace` 右栏 |
| 历史 hash 路由 | `#competition`、`#traders`、`#trader`、`#details`、`#strategy` | 仍通过 `LEGACY_HASH_ROUTES` 重定向至新路径；已下线的 `#data`、`#agent` 等旧 hash 不再映射，须更新收藏夹与外链 |

## 2. 已下线 API 接口与替代接口

| 已下线接口 | 现行响应 | 替代接口 |
| --- | --- | --- |
| `POST /api/agent/chat`、`POST /api/agent/chat/stream`（旧 chat 系列） | HTTP `404` | `POST /api/agent/tasks`、`GET /api/agent/tasks/:id/events`、`POST /api/agent/tasks/:id/cancel`、`GET /api/agent/session`、`DELETE /api/agent/session` |
| `POST /api/agent/proposals/:id/confirm`（切换前内存旧 ID） | HTTP `404`（`PROPOSAL_NOT_FOUND`） | 切换前内存待确认提案全部失效，用户须在页面重新发起提案 |
| `POST /api/strategies/preview-prompt`、`POST /api/strategies/test-run` | HTTP `404` | 已撤除；用量预估保留 `POST /api/strategies/estimate-tokens` |
| `GET /api/strategies/active` | HTTP `404` | 不再维护用户级全局激活策略；每个交易员显式绑定各自 `strategy_id` |
| `GET /api/equity-history` | HTTP `404` | `POST /api/workspace/equity-history-batch`（携带 `hours`、`to`、`revision` 保证同修订快照） |

> 仍保留的只读市场参考接口为 `GET /api/market/references/:key`（仅 GET，写方法与未鉴权请求分别拒绝；非法 key 返回 HTTP `400`）。`/api/statistics` 暂未下线。

## 3. 旧策略文件离线转换与 v2 校验拒绝

运行态与所有策略写入口只接受 `schema_version: 2`，不再保留旧字段别名或自动兜底合并：

- **存量数据库记录**：首次启动由 `store.RunMigrations()` 在单事务内执行 `strategy_v2_market_reference` 迁移，并写入备份表 `strategy_config_backup`。坏数据或字段冲突会导致整事务回滚，修复源数据后可安全重跑。
  - AI 策略旧 `ai_config.market_context`：`overview`、`fear_greed` 一一映射至 `market_reference`；`news_sentiment` 展开为 `btc_social`、`btc_news`、`gate_announcements`。
  - 网格策略旧运行从未注入市场参考，迁移为 `market_reference: []`。
- **外部导入 / 旧 JSON 文件**：不再被新版接口直接接受。请在**原版本或离线环境**先完成结构转换（补齐 `schema_version: 2`、显式 `strategy_type`、去重且合法的 `market_reference` 数组，删除顶层旧 AI 别名及 `ai_config.market_context`），再提交到新版写入口。
- **保存与运行解耦**：保存策略只递增策略版本并提示待生效交易员，不会热改正在运行实例的 `run_strategy_version`；必须通过显式启动/重启采用新版本。

## 4. 旧请求与新门禁报错码

| HTTP 状态 | 错误码 | 触发场景与处理 |
| --- | --- | --- |
| `400` | `STRATEGY_CONFIG_INVALID` | `config` 为 `null` 或 `{}`、缺少或非 `2` 的 `schema_version`、`market_reference` 为 `null`/未知项/重复项、携带旧顶层 AI 字段或 `ai_config.market_context` |
| `409` | `STRATEGY_VERSION_CONFLICT` | 编辑页携带的 `expected_version` 落后于服务端最新版本，须刷新后重新保存 |
| `404` | `PROPOSAL_NOT_FOUND` | 提案不存在或为升级前的内存旧提案 |
| `409` | `PROPOSAL_ALREADY_RESOLVED` | 提案已被确认、取消，或清空会话时作废，禁止重复执行 |
| `410` | `PROPOSAL_EXPIRED` | 提案超过 5 分钟有效期，须重新发起 |
| `422` | `MODEL_UNAVAILABLE` | NOFXi 所选 `model_id` 不存在、未启用、缺密钥或对当前账户不可用（不再回退默认模型） |
| `409` | `ACCOUNT_BUSY` / `ACCOUNT_HANDOFF_REQUIRED` | 同账户正被另一部署持锁，或前部署退出后尚未完成显式交接（见[三服务部署与跨环境锁域](three-service-deployment.zh-CN.md)） |

## 5. 前后端首次协调切换

1. 新版前端与后端存在接口与语义契约变化（`/api/agent/tasks`、`schema_version: 2`、`market_reference`、`/api/workspace/recovery`），**首次切换必须前后端与 Harness 协调发布**，不得只替换单一服务。
2. 执行前务必完成 SQLite 与 PostgreSQL 一致性备份、责任盘点、隔离旧写入者与共享执行锁卷校验（`./scratch/deploy volume init|check`）。
3. 切换完成后通过第二个独立数据库连接校验 `schema_migrations`、加密凭据哈希与外键完整性，并调用 `GET /api/workspace/recovery` 或 `./scratch/deploy recovery check` 确认无未决冲突或受限状态。
4. 首次切换后的单服务独立更新流程见 [三服务部署与跨环境锁域](three-service-deployment.zh-CN.md#单服务更新)；若协议标签（`io.nofx.harness.protocol`）或存储标签（`io.nofx.storage.schema`）变更，仍须协调更新。

## 6. 新写入后禁止降级（仅前向修复）

- **仅限尚无新写入前**：只有 `store.CheckRollbackSafety(db)` 确认全部新表（执行授权、意图、保护替换、贡献快照、提案、助手任务、停止操作、账本分腿与资金费、网格执行审计等共 26 张新写入表）行数均为 `0` 时，才允许停机后恢复同一代备份与匹配旧版制品。恢复执行前仍必须回读交易所真实持仓、挂单与成交。
- **一旦产生任意新写入**：`store.CheckRollbackSafety(db)` 返回 `forward_repair_only`，`RestoreStrategyConfigBackup` 直接返回 `ErrForwardRepairRequired` 拒绝恢复。此时**严禁覆盖数据库或降回旧执行器**（旧二进制不识别 `account_execution` 代次、锁卷与 `execution_intents`，降级会导致重复下单或保护丢失）。
- 正确处置方式是冻结自主开仓与加仓、保留受控保护与对账、完整保留新账本与未决记录，发布前向修复补丁并在隔离副本验证通过后再逐个放行增险。
