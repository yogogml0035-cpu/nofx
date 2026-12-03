# 模型上下文窗口与最大输出 Token 配置（Item 52）

日期：2026-12-02
分支：`feat/2026_1202_model-context-window`
基线：`origin/dev-offline` = `5fba091b`

## 1. 第一性原理拆解

### 1.1 目标

让“上下文窗口长度”（context window）和“最大输出 token”（max output tokens）成为**模型能力配置**，
而不是散落在代码里的全局假设；所有依赖上下文的判断（策略估算告警、启动门禁、运行时提示词预算、
上下文截断/压缩）读取同一个解析结果。

### 1.2 约束

1. **准确**：用户配置值就是判断基准；不能把不存在的上限当成真实能力，也不能把 1M 模型误判成 128K。
2. **兼容**：旧模型行、旧 API 请求、旧策略、旧客户端（Telegram/Agent/试运行）不能丢配置或崩溃。
3. **一致**：告警、启动门禁、运行时预算、截断阈值共用同一解析函数与同一默认常量。
4. **逐模型可配置**：内置 provider 与自定义 Base URL/Model Name/第三方 relay 均可配置。
5. **可迁移**：没有新字段的旧数据按默认值解析，不写坏其他字段。
6. **UI 可验证**：编辑弹窗可设置、校验、保存、回显；列表/详情可见。
7. **不引入无关行为变化**：实际请求的 `max_tokens` 预算（AI_MAX_TOKENS + effort floor）保持不变；
   新的“最大输出 token”是单次请求输出上限（含思考），并与 AI_MAX_TOKENS 取较小值。

### 1.3 底层假设逐条判定（代码证据）

| # | 假设 | 判定 | 证据 |
|---|------|------|------|
| 1 | 当前代码假设每个 provider/模型族有固定窗口 | **成立** | `store/strategy.go:1081-1101` 的 `ModelContextLimits` provider 表、`store/strategy.go:1113-1141` 的 `modelCapabilities` 模型 ID 表、`defaultContextLimit=131072` (`store/strategy.go:1076-1079`) |
| 2 | 策略可能绑定/路由到多个模型 | **部分成立**：策略本身不绑定模型；一个策略可被多个 trader 使用，每个 trader 绑定一个模型 | `store/trader.go:21-45`（`AIModelID` 单值、`StrategyID`）、`manager/trader_manager.go:644-662`。因此策略页告警应对“该用户可用/已绑定的模型集合”逐模型判断，而不是静态 provider 表 |
| 3 | 128K 是历史默认，1M 是当前模型标配 | **成立且是本任务根因** | `store/strategy.go:1078` 默认 131072；`store/strategy.go:1068-1073` openai/qwen/grok/kimi 均为 128K；前端 `web/src/pages/StrategyStudioPage.tsx:538` 硬编码 128000；`web/src/components/strategy/TokenEstimateBar.tsx:76,110` 以 200K 为基准；翻译 `web/src/i18n/translations.ts:1185-1186,2563,3878-3879` |
| 4 | token 估算与实际 tokenizer 存在偏差 | **成立**：配置级估算用字符/字节启发式，运行时会用渲染后的保守界；两者都不是 tokenizer 精确计数 | `store/strategy.go:1145-1269`（配置级估算）、`store/strategy.go:1271-1300`（ASCII 1.7 bytes/token）、`docs/token-estimation.zh-CN.md` |
| 5 | 模型条目可能没有 Model Name / Base URL，走第三方 relay | **成立** | `store/ai_model.go:54-56` 两字段默认空；`mcp/client.go:189-206` 仅在非空时覆盖；`agent/agent.go:176-186` 对空值走 provider 默认；用户环境的 `bmc-llm-relay` 通过 CustomAPIURL/CustomModelName 配置（如 `store/item31_usage_test.go:22` 所示网关形态）。旧逻辑对未知 DeepSeek 网关强制 128K（`store/strategy.go:1134-1139`），会把 1M relay 误判为 128K |
| 6 | 思考强度与正文共享输出 token 预算 | **成立** | `mcp/reasoning.go:75-114`（effort floor 10K–32K，共享 `max_tokens`）、`mcp/client.go:173-177`、`mcp/provider/claude.go:109-119`（thinking budget + 4096 抬升 wire 预算） |

结论：本任务不是“把 128K 改成 1M”的文案修补，而是**把上下文来源从静态 provider/模型表迁移到模型配置**，
并让所有消费者共用同一解析。假设 2 修正了告警集合语义：告警只针对该用户实际可用（已启用）的模型。

### 1.4 根因与全部相关位置（file:line）

**用户可见的错误限制与文案**

- `web/src/pages/StrategyStudioPage.tsx:538-541`：保存策略前 `estimatedTokens >= 128000` 弹
  `tokenExceedWarning`。
- `web/src/i18n/translations.ts:1185-1186`（en）、`:2563`（zh）、`:3878-3879`（id）：
  “Token 估算超过 128K，部分模型请求可能失败”。
- `web/src/components/strategy/TokenEstimateBar.tsx:76-80,110-111`：进度条固定按 200K 计算，
  tooltip “基于 200K 上下文计算”（`translations.ts:1188,2565,3881`）。
- `api/strategy.go:36-50`：`strategyTokenWarnings` 用 `EstimateTokens()` 里静态 provider 表生成
  “当前配置估算 %d tokens，超过以下模型的上下文上限：%s；绑定这些模型运行时会被 token 门禁拦截”。
- `store/strategy.go:1216-1225`：`EstimateTokens()` 直接遍历 `ModelContextLimits`（所有 provider 家族），
  因此未参与该策略的 openai/grok/kimi/qwen/claude 也会被点名。

**上下文数值来源**

- `store/strategy.go:1064-1079`：`contextLimitDeepSeek/OpenAI/Claude/Qwen/Gemini/Grok/Kimi/MiniMax` 与
  `defaultContextLimit=131072`。
- `store/strategy.go:1081-1101`：`ModelContextLimits` + `GetContextLimit(provider)`。
- `store/strategy.go:1113-1141`：`modelCapabilities` + `GetModelCapabilities(provider, model)`；
  未知 DeepSeek 强制 131072（`:1134-1139`）。
- `store/strategy.go:1304-1332`：`ExceedsAllModelLimits()` / `ExceededModelNames()` 依赖上述静态表。
- `api/handler_trader.go:342-365`：启动前 `strategyTokenBlocker` 用 `GetModelCapabilities`。
- `kernel/prompt_budget.go:36-71`：运行时 `CheckPromptBudget` 用 `GetModelCapabilities`；
  `ContextWindow` 初始值 `GetContextLimit("")`（`:39`）。
- `kernel/engine_analysis.go:85-105`、`api/strategy.go:682-687`：运行时/试运行预算调用点。

**输出 token 预算**

- `mcp/config.go:47-49`：`MaxTokens` 默认 `AI_MAX_TOKENS` 或 8000。
- `mcp/reasoning.go:75-114`：effort floor（low 10K / medium 12K / high 16K / xhigh 24K / max 32K）
  抬升实际 wire 预算；`mcp/client.go:173-177` 应用。
- `mcp/provider/claude.go:109-119,146-153`：Claude thinking 把 wire `max_tokens` 抬到 budget+4096。
- `docker-compose.yml:22`、`docker-compose.prod.yml:27`、`docker-compose.stable.yml:19`：`AI_MAX_TOKENS=8000`。
- `api/handler_trader.go:356-363`：启动门禁用 `mcp.OutputTokenBudget(effort)` 预留输出预算（旧语义，Item 53 改为 effective 上限）；
  当前用静态 `MaxOutputTokens`（DeepSeek 393216，其余 0=未知）。
- `kernel/prompt_budget.go:60-64`：运行时检查 wire 预算是否超过静态 `MaxOutputTokens`。

**上下文截断/压缩**

- `mcp/config.go:22-23`：`MaxContext`（0 = 不限制）。
- `mcp/options.go:106-117`：`WithMaxContext` 存在但**生产代码从未设置**（全仓检索只有注释与定义）。
- `mcp/client.go:384-389,898-903`：仅在 `Cfg.MaxContext > 0` 时调用 `truncateMessages`。
- `mcp/context_guard.go:33-147`：按 `maxContext - maxTokens` 预算丢弃最旧的非 system 消息。
- `agent/memory.go:15-19,276-300`：NOFXi 聊天历史压缩阈值固定 900 tokens，与模型窗口无关。

**模型配置数据层与 API**

- `store/ai_model.go:47-60`：`AIModel` 目前只有 provider/credential/custom URL/model/reasoning effort。
- `store/ai_model.go:69-97`：PostgreSQL 已存在表时只补 `reasoning_effort` 列；新列需要显式迁移。
- `store/ai_model.go:228-345`：`Update`/`UpdateWithName` 写模型配置；无新字段。
- `api/handler_ai_model.go:18-49`：`ModelConfig`/`SafeModelConfig`/`ModelConfigUpdate` 无新字段。
- `api/handler_ai_model.go:55-125`：GET 返回安全模型列表；无模型时返回 8 个静态默认 provider。
- `api/handler_ai_model.go:128-241`：PUT 先做 URL/effort 校验再逐模型写库。
- 前端：`web/src/types/config.ts:11-21`（`AIModel`）、`web/src/components/trader/ModelConfigModal.tsx`
  （编辑表单）、`web/src/pages/SettingsPage.tsx:134-181`、`web/src/components/trader/AITradersPage.tsx:443-507`
  （保存 plumbing，payload 以 provider 为 key）。

### 1.5 数据流（现状）

```
DB ai_models(provider, custom_model_name, custom_api_url, reasoning_effort)
  ├─ 策略页估算/保存告警：store.EstimateTokens() → 静态 ModelContextLimits（所有 provider 家族）
  ├─ trader 启动门禁：store.GetModelCapabilities(provider, model) → 静态 modelCapabilities/provider 表
  ├─ 运行时预算：mcp client → kernel.CheckPromptBudget → store.GetModelCapabilities(provider, model)
  ├─ 试运行预算：同上
  └─ 上下文截断：mcp.Cfg.MaxContext = 0（从未启用）
输出预算：AI_MAX_TOKENS / effort floor → mcp.Client.MaxTokens → wire max_tokens
```

结论：同一个“上下文”在不同路径分别读静态 provider 表、静态模型 ID 表、默认 131072 和 0（不限制），
且模型配置本身没有可配置来源。因此调大常量或删除文案都只能治标。

### 1.6 修复策略（根因修复）

1. **数据层**：`ai_models.context_window`、`ai_models.max_output_tokens`（int，默认 1,000,000 / 65,536）。
   - PostgreSQL 旧表显式加列；SQLite AutoMigrate；旧行 0 值由解析函数按默认处理。
   - 校验：`0 < max_output_tokens <= context_window`，非法值 400 且不落库。
2. **单一默认常量 + 单一解析函数**：
   - `store.DefaultContextWindow = 1_000_000`、`store.DefaultMaxOutputTokens = 65_536`。
   - `store.ResolveModelCapability(contextWindow, maxOutputTokens)`：配置 > 默认；防御性 `maxOutput <= contextWindow`；
     `AIModel.Capability()` 是唯一入口。
   - 删除 `ModelContextLimits`、`GetContextLimit`、`modelCapabilities`、`GetModelCapabilities`、
     `defaultContextLimit` 与所有 128K/131072 判断来源。provider 特性（认证、URL、thinking 映射）保留。
3. **统一消费**：
   - 告警/拒绝：策略保存时取实际绑定该策略的 trader 所用模型，逐个用 `Capability()` 与 effective 输出预算计算；
     列出触发模型名与各自窗口；不再遍历静态 provider 表。
   - 启动门禁：`strategyTokenBlocker` 用绑定模型 `Capability()`。
   - 运行时预算：模型能力写入 mcp client（`ContextWindow`/`MaxOutputTokens`），
     `CheckPromptBudget` 只读 client 携带的同一解析结果；兼容无能力值的 client 用同一默认常量。
   - 截断/压缩：`mcp.WithMaxContext(Capability().ContextWindow)` 把同一窗口交给 `truncateMessages`。
4. **输出预算不改变**：实际 wire `max_tokens` 仍由 `AI_MAX_TOKENS` + effort floor 决定；
   `最大输出 token` 是单次请求输出上限（含思考）：实际请求取 `min(max(AI_MAX_TOKENS/8000, effort floor), max_output, AI_MAX_TOKENS 显式值)`；
   floor 只抬高 desired，不被允许反向抬高上限。
5. **前端**：模型弹窗新增两个数字字段（单位 tokens、默认值提示、本地校验），中英文案；
   策略页删除 128K 硬编码，估算条按可用模型中最小窗口显示；服务端告警仍为最终事实来源。

### 1.7 为什么不是只改文案 / 只调大常量

- 只改 128K→1M：模型页仍无法配置真实窗口；第三方 relay、128K 模型仍无法被正确表达；
  告警仍会遍历所有 provider 家族；启动/运行时仍读静态表，配置值无法生效。
- 只调大默认值：仍然存在多处来源（provider 表、模型 ID 表、前端 128K/200K），
  用户一旦有 128K 模型仍会误判；也无法满足“配置 > 默认”的一致性。
- 本次把“上下文”提升为模型配置，并收敛为一个解析函数，才是根因修复。

## 2. 兼容与迁移

- **DB**：新增列带默认值；已有行无需 UPDATE；读取 0 值时 `ResolveModelCapability` 按默认 1M/65,536 解析。
- **API GET**：始终返回解析后的有效值（旧行也显示 1,000,000 / 65,536），新增字段对旧客户端是附加字段。
- **API PUT**：`context_window` / `max_output_tokens` 使用指针；缺省表示“保持原值”（创建时用默认）。
  新字段与既有字段一起在写库前整体校验，非法值不产生部分写入。
- **旧策略**：策略 JSON 不含模型绑定，无需迁移；保存/启动/运行时按当前模型的能力重新判断。
- **旧客户端**：未带能力值的 mcp client 在 `CheckPromptBudget` 中回退到同一默认常量；
  `WithMaxContext` 不设置时行为不变。
- **行为变化（有意）**：未知 DeepSeek 网关默认从保守 128K 改为 1M（用户明确要求“所有模型标配 1M”）。
  如果 relay 实际只有 128K，用户需要在模型配置里显式设为 128,000，启动门禁与运行时会按 128K 拦截。

## 3. 反例清单（实现与测试必须覆盖）

1. 模型配置 `context=128000`、`max_output=65536` 合法；`max_output=128001` 非法。
2. `context=128000`、`max_output=128000` 恰好合法。
3. 旧行 `context=0/max_output=0` 解析为 1M/65,536，API GET 返回有效值。
4. 352,469 tokens + 输出预算在 1M 模型上不告警、不拦截。
5. 同一策略在 128K 模型上告警点名该模型与 128000，启动门禁拦截；改回 1M 后消失。
6. 用户只启用 DeepSeek 时，不再点名未配置的 openai/grok/kimi/qwen/claude。
7. `max_output` 小于当前 effort wire 预算（如 max effort 32000）时启动门禁拒绝。
8. Claude max effort 在 max_output=32,000 时按 32,000 运行（thinking 压缩到 30,976），不再产生 36,864 wire。
9. 上下文窗口 1M 但 `AI_MAX_TOKENS=8000`：实际请求预算不变。
10. 截断阈值用同一窗口：`MaxContext` = 有效上下文，而不是 0 或第二套默认。

## 4. 验收场景（用户 4 条）

1. 352,469 tokens 的策略绑定 1M 模型：无“超过上文上限”“超过 128K”“token 门禁拦截”。
2. 同一策略把一个绑定模型配成 128K：告警准确点名该模型与 128K 窗口，启动门禁拦截。
3. 该模型改回 1M：告警与拦截消失。
4. 未绑定/未启用的模型族不产生误告警。

实现完成后用后端测试 + API 级测试 + 前端组件测试覆盖；真实 UI 验收是否执行见最终报告。
## 5. 全仓检索补充（1 个内部只读取证子 Agent）

为覆盖隐藏反例，使用 1 个只读 Explore 子 Agent 穷举硬编码限额，补充以下位置：

- **输出预算/思考共享**：`mcp/reasoning.go:81-105`（effort floor 10K–32K）、
  `mcp/client.go:173-177`、`mcp/provider/claude.go:109-119,146-153`（旧实现 thinking + 4096 → 36,864；Item 53 改为按有效上限压缩）。
- **上下文截断休眠**：`mcp/context_guard.go:33-147`、`mcp/client.go:384-389,898-903`；
  `WithMaxContext` 在生产代码中从未调用（只有定义与测试），因此之前没有任何模型窗口截断。
- **聊天摘要阈值独立于模型窗口**：`agent/memory.go:18,276-300`（900 tokens 触发摘要）、
  `telegram/session/memory.go:10-11`（3000 tokens 压缩）、`agent/history.go:25`（100 条硬上限）。
  这些是产品侧对话体积启发式，不是模型上下文门禁；Item 52 通过 `MaxContext` 提供与模型窗口一致的
  硬截断边界，保留摘要启发式不变。
- **绕过 `CheckPromptBudget` 的路径**：`agent/`（多处）、`telegram/agent/agent.go:200-224`、
  `kernel/grid_engine.go:451-464`、`api/strategy.go` 的 preview-prompt。它们不受 Item 52 的 token
  门禁约束（原本也没有），但会继承 `MaxContext` 的模型窗口截断。
- **前端其他基准**：`web/src/components/strategy/TokenEstimateBar.tsx:84-117`（200K 基准）、
  `web/src/pages/StrategyStudioPage.tsx:538-541`（128000 保存前警告）、
  `web/src/i18n/translations.ts:1184-1188,2562-2565,3877-3881`。
- **测试/文档中的历史值**：`store/strategy_token_test.go:88-136`、`kernel/prompt_budget_test.go`、
  `kernel/item31_budget_test.go`、`api/strategy_token_guard_test.go`、`docs/token-estimation.zh-CN.md`、
  `docs/item-31-change-notes.md`、`scripts/tokenizer-measure.py:204-207`（实测记录，非运行时判断）。
- **部署默认**：第三轮起 `docker-compose.yml` / `.prod` / `.stable` 不再设置
  `AI_MAX_TOKENS`（仅保留注释示例）；未设置时 effort floor 生效，显式设置才是运维上限。

## 6. 实现清单（最终）

| 工作单元 | 文件 | 说明 |
| --- | --- | --- |
| 分析 | `docs/plans/2026-12-02-model-context-window.zh-CN.md` | 第一性原理、假设判定、根因、数据流、反例 |
| 数据层 | `store/ai_model.go` | 新列、PostgreSQL 迁移、`ListEnabled`、带能力参数的更新方法、写入前校验 |
| 数据层 | `store/model_capability.go` | 单一默认常量、`ResolveModelCapability`、`ValidateModelCapability`、`AIModel.Capability/ClientOptions`、`TokenEstimate.WithModelLimits` |
| 后端解析 | `store/strategy.go` | 删除 provider/模型 ID 静态表；估算只报默认基准；模型限额由 API 注入 |
| 后端解析 | `api/handler_ai_model.go` | GET/PUT 字段、默认值、整体校验、结构化 400 |
| 后端解析 | `api/strategy.go` | 按用户启用模型告警；可选鉴权估算；试运行按所选模型预检；客户端能力注入 |
| 后端解析 | `api/handler_trader.go` | 启动门禁用绑定模型能力与真实 wire 输出预算 |
| 运行时 | `kernel/prompt_budget.go` | 预算只读客户端携带的解析结果，缺省回退同一默认 |
| 运行时 | `mcp/config.go`、`mcp/client.go`、`mcp/options.go` | client 携带 `ContextWindow`/`MaxOutputTokens`/`MaxContext` |
| 运行时 | `mcp/reasoning.go`、`mcp/provider/claude.go` | `EffectiveOutputTokenBudget` 与 Claude thinking 上限压缩供门禁/告警共用 |
| 客户端 | `trader/auto_trader.go`、`manager/trader_manager.go` | 交易 client 使用模型能力 |
| 客户端 | `agent/agent.go`、`telegram/bot.go` | NOFXi/Telegram client 使用模型能力 |
| 前端 | `web/src/components/trader/ModelConfigModal.tsx` | 两个字段、单位、默认、校验、保存/回显 |
| 前端 | `web/src/types/config.ts`、`web/src/pages/SettingsPage.tsx`、`web/src/components/trader/AITradersPage.tsx` | 类型与保存 plumbing |
| 前端 | `web/src/components/strategy/TokenEstimateBar.tsx`、`web/src/pages/StrategyStudioPage.tsx`、`web/src/i18n/translations.ts` | 删除 128K/200K 硬编码，按实际模型窗口显示 |
| 前端 | `web/src/components/trader/ConfigStatusGrid.tsx`、`web/src/pages/SettingsPage.tsx`、`web/src/lib/tokenLimits.ts` | 模型列表展示有效窗口/最大输出 |
| 测试 | `store/model_capability_test.go`、`api/model_capability_test.go`、`mcp/reasoning_test.go`、`kernel/prompt_budget_test.go`、`api/strategy_token_guard_test.go`、前端两个组件测试 | 默认/128K/边界/混合/迁移/门禁/文案/UI |

### 6.1 行为变化说明

- 实际 wire `max_tokens` = min(max(AI_MAX_TOKENS/8000, effort floor), 模型 max_output_tokens, AI_MAX_TOKENS 显式值)；
  max_output_tokens 是请求上限，floor 不能反向抬高它。
- 未知模型默认从保守 128K 改为 1M（用户明确要求“所有模型标配 1M”）。小窗 relay 必须显式配置窗口，
  否则可能把请求发到上游后才被拒绝；这是本任务的显式产品取舍。
- 启动门禁与告警现在使用 `EffectiveOutputTokenBudget`（含模型 max_output / AI_MAX_TOKENS 上限），与运行时
  `CheckPromptBudget` 的实际 wire 预算一致；Claude thinking 在 provider 内被压缩到同一上限。

## 7. Item 53 两路对抗审查修复（新候选）

以下语义在审查后由 CTO 定性，覆盖第 1.6 节与第 6.1 节中的早期取舍。

### 7.1 输出预算语义（A-F4 / A-F5）

`max_output_tokens` 不再是“只校验、不影响请求”的能力上限，而是**单次请求输出上限（含思考）**：

```
desired   = max(AI_MAX_TOKENS（未设置时 8000）, effort floor)
cap       = min(模型 max_output_tokens, AI_MAX_TOKENS（仅当显式设置）)
effective = min(desired, cap)
```

- effort floor 只抬高 desired，不能反向抬高 cap；floor 超过 cap 时按 cap 运行并记录 notice，不报错。
- Claude thinking budget 被压缩到 `effective - 1024`（正文至少 1024），wire `max_tokens` 不再抬到 thinking + 4096。
- 请求级 `Request.MaxTokens`（如摘要 500/1200）同样只能降低、不能超过 client effective cap；
  Claude request 路径也遵守该上限。
- UI/API/文档文案统一为“单次请求输出上限（含思考）”，并说明与 `AI_MAX_TOKENS` 取较小值。

### 7.2 告警集合（A-F9 / B-F1）

策略保存告警只使用 `strategy → traders → ai_model_id → models` 的绑定模型集合：

- 无绑定 trader：不点名任何模型、不产生窗口告警、不阻断保存（模板可先保存）。
- 有绑定模型：窗口超限警告；所有绑定模型都超限才 400 `STRATEGY_TOKEN_OVER_LIMIT`。
- 输出预算被模型最大输出截断：保存 200 + 非阻断警告。
- 旧行 `max_output > context`：非阻断警告，运行时按窗口安全截断。
- enabled 但未绑定的模型不再被点名。

### 7.3 热更新与模型 ID（A-F1 / A-F6）

- `PUT /api/models` 的 key 使用精确 `model.id`（前端 Settings/AITraders/删除 payload 统一）；
  旧客户端仍可用 provider slug，但同一 provider 多模型时返回 `AMBIGUOUS_MODEL_PROVIDER`。
- 更新后按稳定 `ai_model_id` 找到所有绑定 trader。**启用的模型**走 `AutoTrader.ReloadAIModel`
  原位换 client（不 Remove、不重启，运行中 trader 保持同一实例与仓位/保护状态）；
  **禁用/删除的模型**才走 remove + reload，绑定 trader 停止并持久化 `model_disabled/model_deleted`。
- Agent `manage_model_config` 更新同样触发热更新；重载失败在 API/Agent 响应中返回 warning。
- **模型能力缩窗（A3-01，第四轮）**：窗口/最大输出/effort 变化在写入与热更新前，用生产渲染 prompt
  检查所有运行中且绑定该模型的 trader。默认 409 并列出受影响 trader/模型/窗口/估算；`force=true`
  先 `MarkStopped(model_capability_reduced)` 并移除内存实例，再应用变更。

### 7.4 Agent 启动门禁（A-F2）

- 抽出 `kernel.CheckStrategyTokenGate()`，REST `handleStartTrader` 与 Agent `toolStartTrader` 共用。
- Agent 被拦截时返回 `blocked=true`、`error_key=trader.start.token_over_limit`、模型/窗口/估算结构，
  不 Remove、不 Load、不 Run、不把 `is_running` 置 true。

### 7.5 并发合法性与恰好卡线（B-F2 / A-F7）

- 能力字段的写入改为事务内的**条件 UPDATE**：同时校验“新窗口 vs 当前/新 max_output”，
  冲突返回 409 `MODEL_CAPABILITY_CONFLICT`，SQLite/PostgreSQL 都不会落非法组合。
- 恰好等于窗口：门禁放行（`required <= window`），进度条 100% 为黄色 warning；
  只有 `required > window` 才是红色/告警。

### 7.6 截断与日志（A-F8 / A-F11）

- 请求级截断改为 `prepareRequestForContext` 按“整轮”删除，保留 assistant tool_call 与 tool_result 配对；
  Claude 与 OpenAI 兼容路径都经过该前置截断（`MaxContext` 不再只对 OpenAI 生效）。
- 新增日志只包含 provider/model、窗口、desired/effective 预算与模型 ID，不含 API Key/secret；
  模型配置日志继续经过 `SanitizeModelConfigForLog` 脱敏。

## 8. 第三轮复验修复（候选 5557f5b7 → 新候选）

### 8.1 更新路径复用启动门禁（B1）

- 新增 `store.TraderStore.GetFullConfigWithBindings`：加载 trader 后覆盖候选
  `ai_model_id`/`strategy_id`/`exchange_id`，不落库，用于启动前的候选绑定解析。
- REST `PUT /traders/:id` 与 Agent `manage_trader update` 在模型/策略变化时，
  写入前调用同一个 `kernel.CheckStrategyTokenGate`；被拦截返回 `trader.start.token_over_limit` +
  `token_gate` 结构，不写新绑定、不 auto-start、不改 `is_running`。
- `manager.addTraderFromStore` 的 auto-start（进程重启/重载）也先跑门禁；
  被拦截则持久化 stopped 状态，不进入每轮失败。
- 禁用模型作为新绑定时，更新路径返回 `model_disabled`（与启动语义一致）。

### 8.2 禁用但仍绑定的模型（N1）

- `store.StrategyBoundModels` 只把 `Enabled=true` 的绑定模型放进 `Enabled`；
  `Total` 保留绑定行数，用于区分“无绑定”和“全部禁用”。
- 全部绑定模型禁用：不点名、不阻断保存，返回 notice“绑定模型均已禁用，按默认 1M 评估”；
  前端估算条显示 notice。
- 启动门禁对禁用模型不报 token 错误，返回 `trader.start.model_disabled`（REST/Agent 一致）。
- 重新启用模型后，`ReloadTradersUsingModels` 发现绑定 trader 未加载会重新加载（stopped 状态），
  等待用户手动启动。

### 8.3 并发 500（P2-1）

- `UpdateWithNameAndCapability` 对已有行不再做 Go 预校验（会与并发更新竞态），
  统一由事务内条件 UPDATE 判定；冲突返回 `ErrModelCapabilityConflict` → API 409
  `MODEL_CAPABILITY_CONFLICT`。非法输入仍由 API/Agent 预校验返回 400。
- API 并发测试断言状态只允许 200/400/409，终态合法。

### 8.4 停止状态与再启用（P2-2）

- `traders` 新增 `last_stopped_at`、`last_stop_reason`；PostgreSQL 旧表显式补列。
- 新增 `MarkStopped(userID, id, reason)`；显式停止、Agent 停止、禁用/删除模型移除、
  auto-start 被门禁拦截、运行错误、reload 失败都写入 stopped 状态与原因。
- 重新启用模型会重新加载绑定 trader，但保持 `is_running=false`；列表/DB/内存一致。

### 8.5 启动/运行时缝隙（P2-3，第四轮按 A3-03 替换为渲染口径）

- 第四轮起删除 `store.ConfigEstimateSafetyPercent = 120` 与 `ConservativeTokenEstimate`；
  `TokenEstimate.PromptTotal`（生产渲染 prompt 估算）成为保存告警/启动门禁/硬拒绝/估算条的基准，
  与运行时 `CheckPromptBudget` 共用同一渲染器和 `EstimatePromptTokens`。
- 标定：`kernel/config_gate_calibration_test.go` 用生产 `StrategyEngine` 渲染 9 种配置 ×
  8K/14K/128K/370K/400K/420K/1M 窗口；配置级 → 渲染值 105%–109%（tiny 143%，绝对差约 1.4K）。
  352K 渲染 374,702：1M/400K/420K 放行；370K（384,702 > 370K）拦截；128K/485K 拦截；
  极小配置 + 8K/4K 由渲染值自然拦截。
- 10 持仓 + 50 订单 +11,669 tokens 仍落在 400K 的 15,298 headroom 内；数千级未标定并记录。
- reason/UI tooltip 展示渲染估算、effective 输出预算与窗口；tooltip 明示“按渲染 prompt 估算（保守 tokenizer）”。

### 8.7 第四轮修复（候选 9fc99fc5 → 新候选）

- **A3-01**：模型窗口/最大输出/effort 变更前，用渲染估算 + 运行中 trader 最近一次真实输入检查；
  默认 409 列出受影响 trader/模型/窗口/估算，`force=true` 先 MarkStopped(`model_capability_reduced`)
  并移除内存实例再应用。REST/Agent 同一检查。
- **A3-02**：REST 更新删除 `wasRunning` 强制 `Run()`；更新后状态以 manager 门禁/DB 为准，
  Agent 返回持久化 `is_running` 与 `start_blocked`。
- **B3-2**：中文/英文/印尼硬拒绝文案统一显示渲染估算 + 窗口 + 输出预算 + 实际所需值。
- **A3-04/A3-05/A3-06**：极小窗口由渲染估算覆盖；恢复运行态/race 断言并把 startTime 写入放在
  发布 running 之前；手动启动 `Run()` 失败持久化 `runtime_error`。
- **A3-08/B3-3/B3-4/B3-6**：并发删除+更新返回 409；前端展示更新结构化原因；
  `MarkStarted` 清理停止生命周期、`MarkStopped` 只改写运行中 trader；
  legacy provider slug 在更新时解析为精确 id 并回写。
- 说明：legacy slug 的 `POST /start` 仍受既有 manager 精确 id 加载限制；本轮只修复更新路径并回写精确 id。

### 8.6 Compose 默认（P2-4）

- `docker-compose.yml` / `.prod` / `.stable` 删除默认 `AI_MAX_TOKENS=8000`，改为注释说明：
  未设置时 effort floor 生效；显式设置才是运维上限。
- 增加配置检查测试，防止默认 compose 再次把 high/max floor 压到 8000。
- `docs/token-estimation.zh-CN.md` 记录该语义与显式 env 的影响。

### 8.8 第五轮修复（候选 56b12821 → 新候选）

- **A4-01**：Agent `manage_model_config create` 命中 existing provider 时实际是 upsert，
  现与 update 共用 `checkModelCapabilityBeforeWrite`；默认 blocked + affected_traders，
  force 先 MarkStopped(`model_capability_reduced`)/Detach 再写。名称/key-only 不误停。
- **A4-02**：`manage_model_config` tool schema 暴露 `force`（boolean，需用户明确确认）；
  model_management 技能 create/update 增加 force 槽位与说明；blocked 响应带
  `force_schema_available/force_requires_user_ok`。
- **A4-03**：门禁用 `PromptLiveContext` 计入每个持仓的完整行情块（候选币同时为持仓时
  由生产 BuildUserPrompt 跳过；同 symbol 多持仓逐仓重复）；额外 symbol 也生成同形状块。
  启动/更新/保存/模型缩窗读取 DB 开仓与最近 10 笔平仓订单，并用
  `last_prompt_input_tokens` 取下界；运行时把最近真实 `prompt_input_tokens` 持久化到
  `traders.last_prompt_input_tokens`/`last_prompt_output_budget`，重启后门禁仍可用；
  无绑定/读取失败回退 MaxPositions 保守上界。
  实测 352K+3 持仓 561,615（真实 551,364）→400K/420K 拦截、1M 放行；10 持仓+50 订单
  1,870,082→1M 拦截；无持仓 400K/420K 仍放行。
- **A4-04/P3-2**：force 使用非阻塞 `AutoTrader.RequestStop` + `Manager.DetachTrader`，
  DB MarkStopped 后立即返回，后台执行全量 Load + Reload（legacy slug 也会加载为
  stopped 实例）；响应 `reload_pending=true`，2/10 trader 不再等待交易所超时。
- **A4-05**：force 后写模型失败时 REST/Agent 返回 `stopped_traders`/`affected_traders`/
  `warning`，明确已停止、需手动启动；文档同步。
- **A4-06**：REST 409/force 文案按 `?lang`/`Accept-Language` 输出 zh/en/id；前端请求
  携带 UI 语言；force 确认/成功 toast 三语；store 输出上限/无效能力告警补印尼语。
- **B4 P3-1**：更新成功但 `start_blocked` 时 UI 显示 warning；`/api/my-traders` 返回
  `last_stop_reason`，交易员卡片展示停止原因。
- **B4 P3-4**：策略语言与界面语言约 0.4% 估算差保留为展示精度问题，保存门禁为最终权威；
  见 token-estimation 文档。

### 8.9 第六/七轮收口（候选 3fbb77e0 → 7 轮候选）

- **A5-15 收口**：`prompt_basis` 统一为 `rendered_prompt` / `rendered_prompt_with_live_context` /
  `observed_runtime_prompt` / `conservative_upper_bound`；observed 主导时 REST/Agent/estimate/UI/400
  均明确“最近真实运行时观测”，不再称渲染估算（共享 `TokenEstimate.ApplyPromptBasis`）。
- **A5-02 缩窗门禁（F1）**：模型能力缩窗同时校验内存与持久化观测的
  `last_prompt_config_hash`；加载 trader 时只有哈希与当前策略/模型一致才
  `SeedPromptBudget`。陈旧观测被忽略，避免运行中 trader 被静默热换到必然超窗的模型，
  也避免有效缩窗被误拦。
- **A5-09 网格入口（F2）**：`placeGridLimitOrder` 在 `PlaceLimitOrder`（含
  `GridTraderAdapter` 的条件单回落）前调用 `ensureRunningBeforeOrder`；撤单/风险收敛
  动作不拦截。手动平仓、Agent 一次性交易为独立显式用户动作，不属于某个 AutoTrader 的
  停止语义。
- **技术极限（A5-09/F4）**：停止只能丢弃尚未送达交易所的决策；检查点之后已经发出、
  正在网络中的订单/请求无法撤回，可能仍会成交。`POST /api/traders/:id/stop` 与 Agent
  stop 响应带本地化 `warning`；网格停止后不再挂新单，但已送达的请求同理不可撤回。
- **F3**：onboarding 改用 `UpsertWithProvider`；store 对“显式 provider 与既有行 provider
  冲突”拒绝写入，避免同 id 异 provider 行被改写凭证。
- **F6**：空/缺失 `last_prompt_config_hash` 的观测一律不被信任（保守方向）；该列为本
  item 新增，生产升级不存在历史观测。
