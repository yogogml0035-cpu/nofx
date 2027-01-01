# NOFXi Agent 当前设计说明

## 目的

本文说明当前仓库中 NOFXi Agent 的真实实现与目标边界（按 `ADR 0003`、`ADR 0004` 与 `ADR 0005`）：

- 前端与后端任务入口在哪里
- 当前的记忆、提案确认与工具边界是什么
- 哪些旧模块已经删除，以及独立 Harness 的当前接线实态

主要实现文件：

- `agent/web.go`
- `agent/task_service.go`
- `agent/agentic_loop.go`
- `agent/workspace_context.go`
- `agent/proposal_store.go`、`agent/proposal_builders.go`、`agent/proposal_executor.go`（`agent/proposal_text.go` 已删除，不再属于当前文件）
- `agent/tools.go`、`agent/workspace_tools.go`、`agent/harness_tools.go`
- `api/agent_routes.go`
- `store/agent_task.go`、`store/action_proposal.go`
- `web/src/components/workspace/WorkspaceCopilotPanel.tsx`、`web/src/components/workspace/useCopilotChat.ts`、`web/src/components/workspace/ActionProposalCard.tsx`

## 已删除的旧架构

以下旧文件、旧入口和旧动作已删除，不再属于当前设计：

- `agent/planner_runtime.go`、`agent/execution_state.go`、旧版 skill dispatcher / DAG / planner / scheduler 及其环境变量回退开关
- 独立聊天页 `web/src/pages/AgentChatPage.tsx` 及旧路由 `/agent`、`#agent`
- 旧 HTTP 入口 `POST /api/agent/chat`、`POST /api/agent/chat/stream` 与 `HandleChatStream`
- 旧全局策略动作 `manage_strategy(activate)`（用户级全局激活策略已按 `ADR 0003` 移除）

## 请求与任务入口

### 前端入口

NOFXi 嵌在工作台 `/workspace` 右侧可折叠面板中：

- `web/src/components/workspace/WorkspaceCopilotPanel.tsx`
- `web/src/components/workspace/useCopilotChat.ts`
- `web/src/components/workspace/ActionProposalCard.tsx`

### 后端路由入口

路由注册在 `api/agent_routes.go`：

- `POST /api/agent/tasks`（创建任务，透传结构化 `workspace_context`）
- `GET /api/agent/tasks/:id/events`（订阅任务事件流）
- `POST /api/agent/tasks/:id/cancel`（取消任务）
- `GET /api/agent/session`、`DELETE /api/agent/session`（读取与清空会话并推进会话代）
- `POST /api/agent/proposals/:id/confirm`、`POST /api/agent/proposals/:id/cancel`（持久化提案确定性确认与取消）

公开端点保留 `GET /api/agent/health` 与 `GET /api/agent/tickers`。

## 运行时边界与当前接线状态

按 `ADR 0005`，普通交易、网格、NOFXi（`RoleAssistant`）与 Telegram 目标共用独立 Agent Harness 服务，Go 后端独占交易执行权与确认裁决。

当前仓库实态：

- `agent/agentic_loop.go` 保留原生有界 function-calling 循环边界（单轮最多 12 次工具调用、回放最近 12 条历史、单个只读工具 20s 超时、单次输出 12288 字节截断、并发只读去重、写工具串行并清空读缓存）。
- `store/agent_task.go` 与 `agent/task_service.go` 持久化任务、事件与超时（10 分钟任务期限；24 小时或 16 MiB 事件保留）。
- **独立 Harness 接线**：`cmd/harness/main.go` 已启动普通交易、网格与 `RoleAssistant`（`harness.NewAssistantTaskRunner`）三个 runner，并接入 `harness.AssistantBudgetPolicy`（包在 `GridBudgetPolicy` 与 `TraderBudgetPolicy` 外层）；`api/agent_routes.go` 中 `newAgentTaskHarnessConfig` 已接入 `Tools` 与 `Credentials` 路由（`assistantHarnessRouter` 按任务渠道将 `"web"` 路由至 Web NOFXi、将 `"telegram"` 路由至 Telegram 注册表）。

## 工作台焦点上下文

`agent/workspace_context.go` 在进入模型前对 `workspace_context`（`view_mode`、`trader_id`、`trader_name`、`strategy_id`、`strategy_name`、`active_symbol`）做归属校验：

- 只接受归属当前登录用户的 `trader_id` 与 `strategy_id`，并用数据库真实名称覆盖客户端传入值
- `active_symbol` 仅保留符合币种白名单正则的值
- 焦点上下文只用于消歧隐式指代，不覆盖用户消息中明确点名的对象

## 持久化写操作确认门禁

`store/action_proposal.go` 使用 `action_proposals` 表持久化确认卡，涵盖 `manage_strategy`（`create`、`update`、`delete`）与 `manage_trader`（`create`、`update`、`start`、`stop`、`delete`）：

- 建卡后返回 `pending_confirmation`，不提前写入配置或启停实例；确认卡默认 5 分钟过期，记录会话代、对象版本、影响集合与 `diff`
- 授权只来自确定性端点 `POST /api/agent/proposals/:id/confirm` 与 `POST /api/agent/proposals/:id/cancel`（校验 `session_version`、权限、期限、对象版本）及 Telegram 原卡按钮/回复信封授权，不再发起额外 LLM 往返；独立确认文本（如 `"确认"`/`"confirm"`/`prop_...`）由 Go `TaskService.Create` 直接返回 `400 PROPOSAL_TARGET_REQUIRED`，不调用模型也不执行任何卡（文本确认兜底已随 `agent/proposal_text.go` 删除）
- 修改被多交易员共用的策略时，提供 `apply_shared` 与 `fork_for_trader` 两个分支选项
- 确认拒绝语义：他人提案 `404`、过期 `410 PROPOSAL_EXPIRED`、已处理或清空会话作废 `409 PROPOSAL_ALREADY_RESOLVED`、对象或影响集合已变更 `409 PROPOSAL_STALE`

## 工具边界

工具定义集中在 `agent/tools.go`、`agent/workspace_tools.go` 与 `agent/harness_tools.go`：

- 只读诊断与账户/配置查询：`get_workspace_summary`、`get_trader_protection_status`、`get_trader_memory`、`get_decisions`、`get_backend_logs`、`get_positions`、`get_balance`、`get_trade_history`、`get_strategies`、`get_exchange_configs`、`get_model_configs`、`get_candidate_coins`、`get_watchlist`、`get_preferences`
- 行情与下单预检：`get_market_price`、`get_market_snapshot`、`get_kline`、`get_order_book_and_flow`、`get_market_intelligence`、`analyze_trade_setup`、`simulate_trade_plan`、`search_stock`
- 写工具：`manage_strategy`、`manage_trader`、`manage_exchange_config`、`manage_model_config`、`manage_preferences`、`manage_watchlist`、`manage_watchpoints`、`execute_trade`

`manage_exchange_config` 与 `manage_model_config` 不接受明文密钥，密钥仅经受保护表单写入；`execute_trade` 受单笔名义上限、确认门禁与保护不变量约束。

## 相关文档

- `AGENTS.md`（NOFXi 交易智能助手规范）
- `docs/adr/0003-unified-workspace-and-remove-global-active-strategy.md`
- `docs/adr/0004-explicit-model-protocol-account-dedup-and-nofxi-model-selection.md`
- `docs/adr/0005-independent-agent-harness.md`
