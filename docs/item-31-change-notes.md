# Item #31 执行修正：迁移、接口与字段变化

分支：`feat/2026_1201_item-31-correctness`（基线 `50424d69`）
业务合同：`nofx-business-contract-20261201-v1.0`；技术合同 `nofx-item-31-implementation-20261201.1` + 增补 v1.0。

## 1. 迁移（增量、幂等、不删除记录）

`store.PositionStore.InitTables` 在既有建表后执行三项迁移，全部只处理尚未标记的行，可重复运行：

| 迁移 | 触发条件 | 行为 |
| --- | --- | --- |
| 金额与费用 | `pnl_source = ''` 且状态为 CLOSED/RECONCILED | 用真实入场/出场价与开仓数量重算毛额；用逐笔成交方向（LONG 开=BUY / 平=SELL，SHORT 相反）拆分双边费用；净额 = 毛额 − 开仓费 − 平仓费 + 资金费。无法从成交拆分时保留历史合计并标 `fee_source=legacy_aggregate`；价格不可得时保留历史存储值并标 `pnl_source=legacy_stored`。 |
| 来源与归属 | `run_id = ''` | 以 `traders.created_at` 为运行边界：之前结束的仓位标 `legacy_pre_trader` 并按证据标 `imported_legacy`/`dev_validation`；之后标 `run_<created_ms>`。按决策记录匹配开/平仓决策 ID、真实杠杆与退出 `model`/`exchange_stop`；无法定位时标 `unattributed` 与“调用方待定位”。 |
| 新列 | 缺列时 | `entry_time_source`、`gross_pnl`、`entry_fee`、`exit_fee`、`funding_fee`、`net_pnl`、`pnl_source`、`fee_source`、`run_id`、`open_decision_id`、`close_decision_id`、`exit_source`、`stop_order_id`、`source_note`、`leverage_source`、`entry_reason`、`invalidation`、`entry_structure`、`last_protection_result`、`protection_updated_at`。 |

`ai_usage_records` 为新增表；`ai_charges` 增加 `decision_id`、`source`（estimate）、`pricing_rule`。

真实库副本验证：`real-data-verification.json`（主窗口/全历史金额逐项等于调查证据；83 行持仓时长全部重算一致）。

## 2. 接口与字段变化

| 位置 | 变化 |
| --- | --- |
| `GET /api/positions` | 新增 `entry_time_ms`、`snapshot_time_ms`、`holding_seconds`、`entry_time_source`、`entry_fee`、`exit_fee`、`funding_fee`、`unrealized_pnl_pct_basis=margin`、`last_protection_result`、`open_decision_id`。已有字段不变。 |
| `GET /api/positions/history` | 位置行新增 `gross_pnl`、`net_pnl`、`entry_fee`、`exit_fee`、`funding_fee`、`pnl_source`、`fee_source`、`exit_source`、`open_decision_id`、`close_decision_id`、`run_id`、`source`、`source_note`、`leverage_source`。`realized_pnl` 语义改为净额（Profit = 净额）。 |
| `GET /api/decisions*` | 动作新增 `order_id_string`（大整数十进制字符串）、`invalidation`、`protection_result`、`protection_status`、`protection_order_id`、`protection_old_price`、`protection_new_price`、`protection_confirm_source`。`order_id` 保留兼容。 |
| `GET /api/equity-history` | `timestamp` 改为 RFC3339 UTC（此前无时区，上海浏览器提前 8 小时）；`total_pnl`/`total_pnl_pct` 改为以 trader `initial_balance` 为基线的权益收益率；新增响应头 `X-Equity-Baseline` 标注基线与回退。 |
| `GET /api/ai-usage` | 新增：每次调用的 usage/request 留痕（usage 字段、来源、attempt、request ID、hash、时间、结果）与 `ai_charges` 固定估价分列。 |
| 模型输入 | 有仓行新增绝对入场/快照时刻、秒级持仓时长、已付费用、真实 SL/TP 条件单 ID 与状态、原入场依据、失效条件、结构快照、上次保护结果与后续变化；最近交易改净额口径并给毛额/双边费/退出来源；每个周期标注最后一根 CLOSED/OPEN/UNKNOWN；开仓可选 `structure_timeframe` 与 `invalidation`。 |
| 数据字典 | `Profit` 明确为净额；新增 `GrossPnL`；`PnL%` 明确为保证金收益率；`HoldDuration` 单位改秒。 |
| 预算 | DeepSeek V4.1 官方能力 1,048,576 / 393,216（仅能力信息，配置输出预算仍 32000）；未知 DeepSeek 网关模型保守 131,072、来源 `conservative_unknown`；Claude extended thinking 的 wire `max_tokens`（effort=max 为 36864）进入预算检查。 |

## 3. 行为变化

- 持仓查询/缓存/比较统一经 `canonical` 包归一化（`BTC_USDT`/`long` ↔ `BTCUSDT`/`LONG`）。
- 持仓时长按真实入场时间与同一快照时刻计算，以秒存储/展示，不再分钟截断。
- 金额入库不再先舍入到 0.01 USDT；展示层自行舍入。
- 保护更新：先读有效保护 → 目标价单调校验（SL 只收紧、TP 不变近）→ 同价记无需修改 → 优先同 ID amend → amend 不可用时受控「撤旧确认→建新→回读确认」；失败恢复旧价保护，失败/待确认不记成功。每次动作写入仓位与决策动作，下一轮 prompt 读取。
- 整轮 `success` 在任一动作失败时为 false（逐条结果仍保留）。
- 开仓声明 `structure_timeframe` 时，该周期最后一根未收线（或状态未知）即拒绝，按现行“将成未成等待”规则不进入交易所。
- 开仓成功后把决策依据、失效条件、结构快照、决策 ID 绑定仓位生命周期；重启后从仓位/决策记录恢复。
- 最近 10 笔与全历史统计保留原范围，不按 run 过滤；每条标来源，统计标净额口径。

## 4. 固定边界

策略周期、风险参数、四周期 300 根与指标值、模型链路、32000 配置输出预算未改。真实 Gate 写验证本轮阻塞（见 `gate-v1-v10-matrix.md`）。