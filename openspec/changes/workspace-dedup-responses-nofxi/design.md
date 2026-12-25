# Design

## Context

本设计承接 `proposal.md` 的四项问题与 `specs/` 中的三份能力增量，覆盖 Go 后端（`manager/`、`store/`、`mcp/`、`api/`、`trader/`、`agent/`）与 Web 前端（`web/src/`）。

当前代码约束与已核实事实：
- `manager/workspace_summary.go` 承诺零 live exchange REST fan-out，所有数据来自本地 SQLite/PostgreSQL 与内存 `AutoTrader` 运行态。
- 同一交易所账户（`exchange_id`）允许挂载多个交易员（D40 仓位归属按 `trader_id` 隔离），各交易员在创建时将当时账户本金写入各自的 `traders.initial_balance`。
- `mcp/provider/` 中除 `ClaudeClient` 走 Anthropic Messages API 外，其余 7 家 provider 均复用 `mcp.Client`；`mcp/reasoning.go` 当前把非 DeepSeek/Custom 模型的 `reasoning_effort` 硬截断到 `high`。
- 对运行中中转网关（`gpt-6.2-sol`）实测证实：`/v1/responses` + function tools 原生通过 `low/medium/high/xhigh/max` 五档且支持无状态工具往返与标准 SSE 事件；`/v1/chat/completions` 在带 tools + `reasoning_effort` 时直接 HTTP 400，且在 `max` 档直接 HTTP 400。
- `agent/agent.go` 当前在 `Agent` 结构体上持有共享可变字段 `aiClient`，通过 `ensureAIClientForStoreUser` 按 `updated_at` 自动选一个模型并可回退到 `"default"` 用户；`web/src/pages/SettingsPage.tsx` 当前默认打开 `account` 标签且不解析 `?tab=` query。

本变更不引入新的环境变量、不修改 `docker-compose.yml`，也不需要更新 `.env.example`。

## Goals / Non-Goals

**Goals:**
- 在保持零 live exchange REST 约束的前提下，使工作台总览的总净值与总盈亏按唯一 `exchange_id` 稳定去重，并把账户名与共享关系透传给前端及 NOFXi 诊断工具。
- 将 `api_protocol` 升格为模型配置一等字段，在 `mcp.Client` 统一实现无状态 OpenAI Responses API，同时彻底移除 `reasoning_effort` 静默降级和 `ProviderOpenAI` 历史特判。
- 实现 NOFXi 请求级显式 `model_id` 绑定、热切换与无模型硬门禁，消灭 `Agent` 生产路径上的全局共享客户端与无模型兜底旧代码。
- 重构 NOFXi 底部为一体化 Composer（单行紧凑焦点条 + 向上展开模型选择器 + 空态快捷提问 + 直达 `/settings?tab=models`）。

**Non-Goals:**
- 不重写 `agent/` 下既有历史路由层（`planner_runtime.go`、`central_brain.go`、`skill_dispatcher.go`）。
- 不改变 D40 仓位归属模型，也不限制同账户多交易员并发运行。
- 不实现 Responses API 的服务端有状态 `previous_response_id` 链路。
- 不将 NOFXi 当前选中模型写入后端数据库（浏览器 `localStorage` 按 `userId` 隔离即可）。

## Decisions

### 1. 工作台总览按唯一 `exchange_id` 聚合与基准本金锚定
- **方案**：`BuildWorkspaceSummary` 额外执行一次 `st.Exchange().List(userID)` 构建 `exchangeID -> 展示名` 映射（如 `GATE - 子账户`）并统计每个 `exchange_id` 关联的交易员数量以标记 `shared_account`。
  - 聚合时按 `exchange_id` 分桶：
    - 桶内当前净值 = 桶内所有有快照交易员中 `Timestamp` 最新一条的 `TotalEquity`（并列时按 `TraderID` 稳定决胜）。
    - 桶内基准本金 = 桶内所有交易员（含当前停机无快照者）中按 `CreatedAt ASC, ID ASC` 排序的第一个 `InitialBalance > 0` 的值；若全部 `<= 0`，则回退为桶内最早快照（`Timestamp ASC`）的 `Balance`。
    - `WorkspaceSummary.TotalEquity = sum(有快照桶.当前净值)`，`WorkspaceSummary.TotalPnL = sum(有快照桶.当前净值 - 有快照桶.基准本金)`，`WorkspaceSummary.AccountCount = 有快照唯一账户数`（若全部冷启动则为去重后的绑定账户数，并在字段注释与前端文案中保持明确语义）。
- **备选方案与拒绝原因**：
  - 取最新快照所属交易员自身的 `pnl` 去重：当同账户下先后创建多个交易员（各自 `initial_balance` 不同）时，随每次心跳轮换最新快照会导致顶部总盈亏剧烈抖动，数学上不成立。
  - 改为汇总各交易员已实现 + 未实现交易盈亏：会偏离当前账户总净值口径，且与账户出入金/历史仓位口径不一致，超出本次范围。

### 2. `api_protocol` 作为正交协议字段下沉至 `mcp.Client`
- **方案**：
  - 在 `mcp` 与 `store` 统一定义三个协议常量：`openai_responses`、`openai_chat_completions`、`anthropic_messages`。
  - 数据库 `ai_models` 新增非空列 `api_protocol`（SQLite `AutoMigrate` + PostgreSQL 显式 `AddColumn`），并在初始化迁移阶段一次性按 `provider` 回填默认值（`openai -> openai_responses`，`claude -> anthropic_messages`，其余 `-> openai_chat_completions`）。写入校验禁止空值或未知值，且禁止为 `claude` 指定非 `anthropic_messages` 协议。
  - `AIModel.ClientOptions()` 透传 `mcp.WithAPIProtocol(m.APIProtocol)`；`mcp/responses.go` 直接为 `mcp.Client` 提供 Responses API 协议实现，通过 `client.Protocol == ProtocolOpenAIResponses` 分派 URL（`/responses`，`UseFullURL` 时原样使用）、请求体构建、响应解析与 SSE 解析。
  - 彻底移除 `mcp/reasoning.go` 中的 `clampReasoningEffort(..., ReasoningEffortHigh)` 降级分支，五档 `low/medium/high/xhigh/max` 全部原样透传；移除 `mcp/client.go` 中针对 `ProviderOpenAI` 的旧特判，统一按协议组装字段（`openai_responses` 使用 `max_output_tokens` + `reasoning: {"effort": ...}` + `store: false` + `instructions` + `input` + 扁平 `tools`；`openai_chat_completions` 使用标准 Chat Completions 字段）。
  - `api/handler_ai_model.go` 在仅修改 `api_protocol` 时同样把 `modelID` 纳入 `modelIDsToReload`，驱动 `AutoTrader.ReloadAIModel` 即时热切换协议。
- **备选方案与拒绝原因**：
  - 只在 `OpenAIClient` 硬编码 `/v1/responses`：无法支持用户在自建中转或兼容网关上灵活切换，也无法让非 OpenAI 槽位接入 Responses 端点。
  - 继续在 `chat_completions` 下静默把 `max` 降为 `high`：会隐藏用户真实配置并在 Responses 协议下阉割能力，违背零静默降级原则。

### 3. Responses API 无状态映射细节与大缓冲 SSE
- **方案**：
  - `instructions`：合并请求中的 `role == "system"` 消息内容。
  - `input`：按顺序映射 `user` / `assistant` 文本消息、assistant `tool_calls`（转为 `{type: "function_call", call_id, name, arguments}`）、`role == "tool"`（转为 `{type: "function_call_output", call_id, output}`）。
  - `tools` & `tool_choice`：将 `mcp.Tool` 扁平化为 `{type: "function", name, description, parameters}`；`tool_choice` 原样支持 `"auto"` / `"none"` / `"required"` 及指定函数对象，保障 Harness 修复轮 `tool_choice: "none"` 兼容。勘误：`tool_choice` 仅支持字符串 `"auto"` / `"none"` / `"required"`，指定函数的 `tool_choice` 对象不在本次变更范围内。
  - 响应与错误：`output[]` 中聚合 `message.content[].output_text` 与 `function_call`；`status == "incomplete"` 且 `incomplete_details.reason == "max_output_tokens"` 映射为 `FinishReason = "max_output_tokens"` 以便复用 `ValidateLLMResponse` 的截断诊断；`usage` 映射 `input_tokens -> PromptTokens`、`output_tokens -> CompletionTokens`、`total_tokens -> TotalTokens`、`output_tokens_details.reasoning_tokens -> ReasoningTokens`、`input_tokens_details.cached_tokens -> CachedTokens`。
  - SSE 流式解析：抽离协议感知的流解析函数，Responses 模式监听 `response.output_text.delta` 与 `response.completed`，并将 `bufio.Scanner` 缓冲上限调大至至少 2MB 以防止大 payload 的 `response.completed` 事件触发 `token too long`。

### 4. NOFXi 请求级模型隔离、同源可用性判定与无模型硬门禁
- **方案**：
  - 在 `store` 层统一导出 `AIModel.Usable()`（判定 `Enabled && strings.TrimSpace(string(APIKey)) != ""` 或等价有效凭证，明确**不再跨用户回退 `"default"`**；同时统一 `GET /api/models` 返回 `usable: bool`，前后端共用同一事实源）。
  - 删除 `Agent.EnsureAIClient`、`ensureAIClientForStoreUser`、`loadAIClientFromStoreUser`、`rankAgentModelCandidates` 与 `noAIFallback` 无模型关键词兜底分支。
  - 在 `agent/web.go` 的 `HandleChat` / `HandleChatStream` 解析请求体 `model_id`：
    - 若消息为 `/clear`（以及已有的确定性确认/取消路径不需要 LLM 时），直接走确定性处理，不因无模型阻塞清理动作；
    - 其余对话请求必须携带非空 `model_id`，后端调用 `a.resolveTurnAIClient(storeUserID, req.ModelID)` 严格校验该模型归属 `storeUserID` 且 `Usable()`：未配置任何可用模型返回 `422` + `code: "MODEL_NOT_CONFIGURED"`，指定 `model_id` 缺失/越权/停用/缺凭证返回 `400` + `code: "MODEL_UNAVAILABLE"`（SSE 端点在写 200 头之前完成该校验，保证 HTTP 状态码与结构化 JSON 错误准确送达前端）。
    - 校验通过后为本次请求构造独立 `mcp.AIClient` 并经 `WithTurnAIClient(ctx, client)` 注入上下文；`agentic_loop.go`、`memory.go` 等统一调用 `a.turnAIClient(ctx)`（仅在单测通过 `SetAIClient` 显式注入 fake client 时作为测试桩回退，生产路径零共享写入）。
  - 前端 `useCopilotChat.ts` 接收工作台 `models` 列表，过滤 `m.usable`（并与 `agent-config-refresh` 联动刷新）；选中 `model_id` 按 `nofxi:selectedModel:<userId>` 存于 `localStorage`，失效自动回落到首个可用模型，无可用模型时锁定输入、快捷提问与发送按钮。

### 5. NOFXi 一体化底部 Composer 与 `/settings?tab=models` 直达
- **方案**：
  - 移除旧版 `CopilotFocusBar` 独立灰底容器与底部常驻两行快捷提问按钮，将其职责拆解为两部分：
    1. 空对话态（`messages.length === 0`）：在居中空态引导下方渲染快捷提问建议胶囊；一旦产生首条消息即收起。
    2. 一体化底部 Composer（`WorkspaceCopilotPanel` + `ChatInput`）：单一圆角卡片容器，顶部嵌单行紧凑焦点条（图标 + `短线 · 策略/活跃币种` + hover 完整提示 + 右侧 `×` 解绑 / 恢复按钮），中部为 textarea，底部内嵌工具栏左侧放向上展开（drop-up）的紧凑模型选择器，右侧放发送/停止按钮。
  - 无可用模型时，输入框 `disabled`，模型选择器显示「未配置可用模型」，并在输入区上方/空态展示「去配置模型」按钮跳转 `/settings?tab=models`；`SettingsPage` 读取 `useSearchParams().get('tab')` 初始化并在参数变化时同步 `activeTab`。

## Risks / Trade-offs

- **[风险] 现有未切协议的 OpenAI 兼容中转若不支持 `/v1/responses`，在存量 `openai` 行自动迁为 `openai_responses` 后可能报错** → **缓解**：模型配置弹窗与 `PUT /api/models` 显式暴露 `api_protocol` 切换开关，且保存后立即热重载运行中交易员，用户可一键切回 `openai_chat_completions`。
- **[风险] 彻底删除 `reasoning_effort` 封顶 `high` 后，部分旧 `chat_completions` 网关遇到 `max` 会直接返回 HTTP 400** → **缓解**：这是明确预期的零静默降级行为；错误信息原样透出到状态栏与 NOFXi 诊断，引导用户切 `openai_responses` 或调整思考强度档位。
- **[风险] 移除 `EnsureAIClient` 与无模型关键词兜底可能影响旧单测中未传 `model_id` 的用例** → **缓解**：逐一审计 `agent/` 与 `api/` 测试文件，单测桩统一通过 `SetAIClient` 或显式创建可用模型并传 `model_id`，同时删除测试旧关键词兜底的废弃用例，新增门禁正向与反例测试。
- **[风险] 底部模型选择器在窄屏或固定侧栏底部向下展开会被裁剪** → **缓解**：模型下拉菜单默认采用向上弹出（drop-up）定位并在视口边界内滚动限高，同时支持键盘 `Escape` 与点击外部关闭。

## Migration Plan

1. 数据库迁移完全向后安全、零停机：后端启动时由 `AIModelStore.initTables()` 为 SQLite / PostgreSQL 新增 `api_protocol` 列，并对空值行按 `provider` 一次性回填默认协议（`openai -> openai_responses`，`claude -> anthropic_messages`，其余 `-> openai_chat_completions`）。
2. 回滚策略：若需回退到变更前版本，新增的 `api_protocol` 列不影响旧版本二进制读取既有字段，且所有改动均在独立 feature 分支与 worktree 内验证后再按流程集成。
