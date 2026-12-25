# Proposal

需求来源：用户在工作台与 NOFXi 页面提出的 4 条浏览器批注及两轮第一性原理深度访谈拍板结论（2026-12-25）：
1. 「这两个交易员都是同一个账户，这里总净值肯定是有 bug 的，问题很大」
2. 「为什么执行会失败，是否是对应模型的协议有问题，目前的 gpt 的协议我理解是 reponse 协议」
3. 「NOFXi 底部焦点与快捷提问区 UIUX 不好看，优化一下」
4. 「这里的为什么不能选择模型，选择的模型是我配置的模型，如果没有配置就是不能交互，并且右侧上下文交互中可以切换模型」

## Why

当前工作台与模型运行层存在四处影响正确性与可用性的缺陷：多交易员绑定同一交易所账户时总览直接把净值与盈亏重复相加；OpenAI 推理模型在 `/v1/chat/completions` 上同时启用 function tools 与 `reasoning_effort` 会直接 400 失败且现有代码强行将非 DeepSeek/Custom 模型的思考强度降级封顶至 `high`；NOFXi 缺少用户可控的模型选择与热切换能力，仍依赖全局单例盲选模型与无模型关键词兜底；NOFXi 底部焦点条与快捷提问区层级堆叠零碎且常驻挤压消息区。现在必须一次性修正这些语义错误并清除历史兼容逻辑。

## What Changes

- **工作台总览按交易所账户去重聚合**：
  - `BuildWorkspaceSummary` 加载用户交易所账户并按唯一 `exchange_id` 去重计算 `total_equity`（取同账户下时间戳最新快照）与 `total_pnl`（同账户最新净值减该账户下最早创建且 `initial_balance > 0` 的交易员初始本金，全 0 回退最早快照余额）。
  - **BREAKING**：删除按 trader 逐个直接累加 `TotalEquity` 与 `TotalPnL` 的旧聚合逻辑；新增 `account_count`、`exchange_name`、`shared_account` 摘要字段，并在总览页面明确展示账户口径副标与交易员所属账户/共用标识。
- **模型通信协议一等建模与 OpenAI Responses API 完整支持**：
  - `AIModel` 新增显式持久化字段 `api_protocol`（枚举：`openai_responses`、`openai_chat_completions`、`anthropic_messages`），支持 SQLite / PostgreSQL 自动迁移与一次性默认值回填（`openai -> openai_responses`，`claude -> anthropic_messages`，其余 provider `-> openai_chat_completions`）。
  - 除 Claude 固定 `anthropic_messages` 外，模型配置界面、API、Agent 工具与热重载均支持在 `openai_responses` 与 `openai_chat_completions` 间切换。
  - 在 `mcp` 层实现完整的无状态（`store: false`）OpenAI Responses API 客户端能力（覆盖 `CallWithMessages`、`CallWithRequest`、`CallWithRequestFull`、`CallWithRequestStream`，支持多轮 `function_call` / `function_call_output`、`tool_choice` 含 `none` 修复轮、usage 明细与大缓冲 SSE 流式解析）。
  - **BREAKING**：彻底删除 `mcp/reasoning.go` 中按 provider 将 `reasoning_effort` 封顶截断至 `high` 的旧降级逻辑，以及 `mcp/client.go` 中散落的 `ProviderOpenAI` 历史特判；五档思考强度（`low/medium/high/xhigh/max`）原样透传给上游，不做静默降级。
- **NOFXi 显式模型绑定、对话热切换与无模型硬门禁**：
  - `GET /api/models` 统一暴露与后端一致的可用性判定（`usable`），前端 NOFXi 仅列出当前用户已启用且带可用凭证的模型，按用户 ID 在 `localStorage` 记忆上次选择，失效自动回落或进入禁用态。
  - `POST /api/agent/chat` 与 `POST /api/agent/chat/stream` 新增必填 `model_id`（`/clear` 除外），后端严格校验归属当前用户、已启用且凭证可用，按每次请求构造独立 `mcp.AIClient` 经 `context.Context` 注入调用链，支持对话中途随时切换模型且保留上下文历史。
  - **BREAKING**：彻底删除 `Agent` 生产路径上全局共享可变 `a.aiClient` 自动盲选（`EnsureAIClient` / `ensureAIClientForStoreUser` / `loadAIClientFromStoreUser`）、跨用户回退 `"default"` 模型以及无可用模型时的旧关键词兜底回复（`handleFallback`）；缺失或不可用 `model_id` 直接返回明确错误码（`MODEL_NOT_CONFIGURED` / `MODEL_UNAVAILABLE`）。
- **NOFXi 底部统一 Composer UI/UX 重构与直达模型配置**：
  - 移除旧版灰底三段白底拼贴 `CopilotFocusBar` 与常驻底部的两行快捷提问按钮。
  - 重构为一体化 Composer 容器：顶部单行细焦点上下文条（含交易员、策略/币种与轻量解绑/恢复）+ 输入区 + 内嵌底部工具栏（左下角向上展开的紧凑模型选择器，右下角发送/停止按钮）。
  - 快捷提问改为仅在空对话态展示；无可用模型时锁定输入区与快捷提问并展示「去配置模型」引导按钮，直达 `/settings?tab=models`（同步为 `SettingsPage` 补齐 `?tab=` 路由定位）。
- **领域文档与架构决策同步**：
  - 同步更新 `GLOSSARY.md`（补充「模型通信协议」并对齐「工作台」「NOFXi」定义），新增 `docs/adr/0004-explicit-model-protocol-account-dedup-and-nofxi-model-selection.md`。

### Out of Scope（本次不在范围内）

- 不重写 `agent/` 下既有 2 万行历史路由层（`planner_runtime.go`、`central_brain.go`、`skill_dispatcher.go`），仅将其生产 AI Client 读取统一接入 per-request `context` 注入并保留单测桩 `SetAIClient`。
- 不禁止多交易员绑定并共享同一交易所账户（沿用既有 D40 仓位归属隔离模型）。
- 不修改 Telegram 既有的独立 `model_id` 配置界面与交互流程（仅底层自动受益于 `api_protocol` 与 Responses API）。
- 不引入服务端有状态 `previous_response_id` 链路，也不做数据库级跨设备同步 NOFXi 当前选中模型。

## Capabilities

### New Capabilities
- `workspace-overview-account-dedup`: 工作台多交易员总览按唯一交易所账户去重汇总总净值与总盈亏，并在后端摘要与总览 UI 中显式呈现账户口径与共享账户标识。
- `model-wire-protocol`: 模型一等通信协议字段（`api_protocol`）、无状态 OpenAI Responses API 完整实现与热重载支持，以及五档 `reasoning_effort` 零静默降级透传。
- `nofxi-model-selection-and-composer`: NOFXi 显式模型选择与同会话热切换、无可用模型前后端硬门禁与 per-request client 隔离，以及一体化 Composer 底部交互重构。

### Modified Capabilities

## Impact

- **影响面**：Go 后端与 Web 前端两者均受影响，并同步更新领域文档。
- **Go 后端**：
  - `manager/workspace_summary.go`、`api/handler_workspace.go` 及单测
  - `store/ai_model.go`、`store/model_capability.go`、`mcp/client.go`、`mcp/responses.go`（新增）、`mcp/reasoning.go`、`mcp/options.go`、`mcp/config.go`、`mcp/provider/openai.go`、`api/handler_ai_model.go`、`trader/auto_trader.go`、`agent/tools.go`
  - `agent/agent.go`、`agent/web.go`、`agent/agentic_loop.go`、`agent/memory.go` 及相关单测
- **Web 前端**：
  - `web/src/types/workspace.ts`、`web/src/types/config.ts`、`web/src/lib/modelConfigPayload.ts`、`web/src/lib/api/agent.ts`
  - `web/src/components/workspace/WorkspaceOverviewView.tsx`、`WorkspaceCopilotPanel.tsx`、`CopilotFocusBar.tsx`、`useCopilotChat.ts`、`web/src/components/agent/ChatInput.tsx`
  - `web/src/components/trader/ModelConfigModal.tsx`、`web/src/pages/SettingsPage.tsx`、`web/src/pages/WorkspacePage.tsx`、`web/src/i18n/translations.ts`
- **文档**：`GLOSSARY.md`、`docs/adr/0004-explicit-model-protocol-account-dedup-and-nofxi-model-selection.md`。
