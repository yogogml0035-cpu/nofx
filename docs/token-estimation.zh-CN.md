# 📊 Token 预算与模型上下文

> 版本：v3.0 | 更新：2026-12-02
> 适用：策略配置 · 模型能力配置 · 运行时提示词预算

---

## 目录

- [两层预算口径](#-两层预算口径)
- [真实失败与实测校准](#-真实失败与实测校准)
- [配置级估算公式](#-配置级估算公式)
- [运行时预算公式](#-运行时预算公式)
- [模型能力参考](#-模型能力参考)
- [典型配置的 token 开销](#-典型配置的-token-开销)
- [校验点与失败语义](#-校验点与失败语义)

---

## 🧭 两层预算口径

| 口径 | 入口 | 能看到什么 | 用途 |
| --- | --- | --- | --- |
| 配置级估算 | `store.StrategyConfig.EstimateTokens()` | 只看到策略配置形状，没有行情与历史数据 | 保存、启动预检、UI 提示 |
| 运行时预算 | `kernel.CheckPromptBudget()` | 已经取数并渲染好的 system + user prompt，加上客户端 `max_tokens` | 真正发起请求前的硬校验 |

运行时以**渲染后的真实文本**为准。配置级估算只在还没有行情数据时使用，不能替代真实请求口径。

---

## 🔬 真实失败与实测校准

2026-11-27 的线上失败配置：2 个币（BTC/ETH）× 4 个周期（5m/15m/1h/4h）× 300 根 K 线，开启 EMA/MACD/ATR/成交量、Open Interest 与资金费率，中文策略。

同一份真实提示词直接发给配置中的 `DeepSeek-V4.1-Flash-1017`，provider 返回：

- `prompt_tokens` = **139,981**
- `completion_tokens` = 8,060（其中 reasoning 7,018）
- `total_tokens` = 148,041
- `finish_reason` = `stop`，HTTP 200

这说明两件事：

1. 该模型的真实上下文远大于旧代码假定的 131,072；官方文档标注 **1M 上下文 / 384K 最大输出**。
2. 旧配置级估算只报 114,333，比真实输入低约 18%。数字表格的 token 密度接近 **1.8 ASCII 字节/token**，不是旧公式假设的 4 字节/token。

---

## 🧮 配置级估算公式

入口：`store/strategy.go` → `EstimateTokens()`。纯计算，不取行情。

```
system  = (base 3000(zh)/4000(en) + Σ prompt section bytes + custom prompt bytes)
          / 2 (zh) 或 / 4 (en)
fixed   = 200

每币每周期 = K × (35 + I)
  I = EMA 10（EMA20 + EMA50 两个数组）
    + MACD 5
    + RSI 10（RSI7 + RSI14 两个数组）
    + BOLL 15（上/中/下三个数组）
  ATR 是每个周期一个标量，成交量已包含在 OHLCV 行内，二者不另加每行成本，
  由下方 15% 安全边际覆盖。

market  = 币数 × 周期数 × 每币每周期
        + 币数 × 25（OI + 资金费率行）
        + 600（仅勾选市场环境上下文且非网格策略时）
total   = (system + market + fixed) × 1.15
```

`35`（每根 K 线行）和 `5`（每个指标值）来自上述真实提示词的实测校准；`1.15` 为安全边际，覆盖当前标记、小数位长度等格式漂移。

### 配置级示例

上述真实配置的配置级拆解：

| 组成 | tokens |
| --- | ---: |
| System prompt | ~5,570 |
| Market data（2 × 4 × 300 × 50 = 120,000，+ OI/资金费率 50 + 市场环境 600） | 120,650 |
| Fixed overhead | 200 |
| 小计 | 126,420 |
| × 1.15 | **145,383** |

与 provider 实测 139,981 相比高约 3.9%，属于有意保留的保守区间。

---

## 🎯 运行时预算公式

入口：`kernel/prompt_budget.go` → `CheckPromptBudget()`。

```
desired  = max(AI_MAX_TOKENS（未设置时 8000）, effort floor)
cap      = min(模型 max_output_tokens, AI_MAX_TOKENS（仅当显式设置）)
effective= min(desired, cap)
required = input + effective
```

- 只使用 `effective`（即请求真正会发送的 `max_tokens`）；max_output_tokens 是**单次请求输出上限（含思考）**，
  与 `AI_MAX_TOKENS` 取较小值。
- effort floor（10K–32K）只用于抬高 `desired`，**不得反向抬高 cap**；floor 超过 cap 时按 cap 运行并在日志/响应中说明。
- Claude extended thinking 的 thinking budget 被压缩到 `effective - 1024`（至少给正文留 1024），
  不再把 wire `max_tokens` 抬到 thinking + 4096。
- ASCII 按 1.7 字节/token 计，低于实测的 1.83 字节/token，因此是保守上界；中文等非 ASCII 按 1 rune 1 token。
- 如果 `required > ModelCapability.ContextWindow`，在调用点明确失败，不做静默截断；输出预算超限不再报错，只截断。

运行时日志会打印 input、desired/effective 输出预算、是否被 cap、上下文上限和使用率。

### 生产渲染 prompt 估算（第四轮，A3-03）

保存/启动/告警/估算条与运行时使用**同一个生产渲染口径**：

- `kernel.EstimateStrategyPromptTokens()` 按策略配置的币种、周期和 K 线数量构造确定性行情，
  用生产 `StrategyEngine.BuildSystemPrompt/BuildUserPrompt` 渲染 system+user prompt，再调用运行时
  同一个 `store.EstimatePromptTokens()`（ASCII 1.7 bytes/token、非 ASCII 1 rune/token、+64）。
- `kernel.EvaluateStrategyPromptBudget()` 用该渲染值 + `EffectiveOutputTokenBudget()` 与模型窗口比较；
  启动门禁、策略保存/估算/告警、AI 试运行、模型能力缩窗检查全部使用它。
- 运行时 `CheckPromptBudget()` 仍用真实取数后的渲染文本；两者共享同一估算函数与模型能力解析。

`kernel/config_gate_calibration_test.go` 用生产渲染器覆盖 9 种配置（300/1457/2000 根 K 线、
默认/全指标、中英文、2×3 到 10×4）× 7 个窗口（8K/14K/128K/370K/400K/420K/1M），实测配置级 →
渲染值比率 **105%–109%**（tiny 配置因固定系统提示词为 143%，绝对差仅约 1.4K tokens），并断言
“门禁放行的组合，渲染 prompt + 输出预算不超过窗口”。因此：

- 352K 形状渲染 **374,702** + 10,000 = 384,702：**1M / 400K / 420K 放行**；
- **370K**：384,702 > 370,000，启动即拦截（渲染本身超窗）；
- **128K / 485K**：渲染 512,687 + 10,000，拦截；
- **极小配置 + 8K/4K 窗口**：渲染值含固定系统提示词（约 4.7K），8,192 窗口 + 4,096 输出会拦截；
- **持仓/订单（A4-03）**：运行时为**每个持仓**再渲染一整段行情块（同 symbol 的多个持仓重复渲染；候选币若同时是持仓会被跳过）。
  门禁现在按绑定 trader 的 DB 持仓/订单构造同样的块：
  - 352K + 3 持仓（BTC+ETH+BTC）合成渲染 **561,615**（复验真实行情 551,364）：**400K/420K 拦截、1M 放行**；
  - 1 个额外 symbol 持仓 **560,984**（真实 540,444）：400K/420K 拦截、1M 放行；
  - 10 持仓 + 50 订单 **1,870,082**（真实 1,819,170）：**1M 拦截**；
  - 无持仓：400K/420K/1M 与 A3-03 行为一致（352K 渲染 374,702）。
  - 策略保存/启动/模型缩窗读取绑定 trader 的 DB 持仓/订单；无绑定 trader 或读取失败时使用 `MaxPositions` 保守上界；
    运行中 trader 每次真实决策后把最近 `prompt_input_tokens`/输出预算持久化到
    `traders.last_prompt_input_tokens`/`last_prompt_output_budget`/`last_prompt_at`，门禁取 `max(渲染估算, 最近真实输入)`
    作为下界；进程重启后该值仍可用于启动/缩窗门禁。数千级/极长持仓元数据未标定，运行时 fail-fast 保留。
- 合成行情与真实行情存在约 2–3% 的保守差（352K 真实 364,462 vs 合成 374,702），标定 105%–109% 是“配置级→合成渲染”口径；
  真实持仓块数由 DB 持仓对齐。

**不再使用 120% 一刀切系数。** UI tooltip 显示“按渲染 prompt 估算（保守 tokenizer）”，
不再显示“有效可用窗口 = window/1.2”。

### Compose 默认输出上限

`docker-compose.yml` / `.prod` / `.stable` 不再默认设置 `AI_MAX_TOKENS=8000`。未设置时
base 8000 会被 effort floor 抬到 10K/12K/16K/24K/32K；**显式设置 `AI_MAX_TOKENS` 才作为运维上限**，
会压住 high/max 的 floor（如 8000 + max effort → 8000，并在模型/策略保存时提示 `output_capped`）。
需要硬上限时在 `.env` 或 compose 中显式设置，并同时确认模型 `max_output_tokens`。

---

## 🤖 模型能力参考

自 Item 52 起，上下文窗口与最大输出 token 是**模型配置**，不再是代码里的 provider/模型 ID 静态表。

- 数据来源：`ai_models.context_window` / `ai_models.max_output_tokens`。
- 统一解析：`store/model_capability.go` → `ResolveModelCapability(contextWindow, maxOutputTokens)`；
  `AIModel.Capability()` 是唯一入口。
- 默认值（单一来源）：`DefaultContextWindow = 1,000,000`，`DefaultMaxOutputTokens = 65,536`。
- 有配置用配置；无配置（旧数据或新模型未填）用默认值。最大输出不得大于上下文窗口；
  非法值在保存时 400，不落库；并发冲突返回 409 可重试。
- **max_output_tokens 的实际语义**：单次请求输出上限（含隐藏思考）。实际 `max_tokens` =
  `min(max(AI_MAX_TOKENS 或 8000, effort floor), max_output_tokens, AI_MAX_TOKENS 显式值)`。

| 场景 | Context | Max output | 实际请求预算（env 未设置） |
| --- | ---: | ---: | ---: |
| 未配置（默认），low effort | 1,000,000 | 65,536 | 10,000 |
| 未配置，high effort | 1,000,000 | 65,536 | 16,000 |
| 显式配置 128K 模型 | 128,000 | 65,536 | 10,000/16,000… |
| 小输出模型，high effort | 1,000,000 | 8,000 | **8,000（按上限运行）** |
| AI_MAX_TOKENS=4096，high effort | 1,000,000 | 65,536 | **4,096** |
| 最大输出大于上下文 | — | — | 拒绝保存：`0 < max_output <= context_window` |

说明：

- 旧代码按 provider 或模型 ID 写死的 128K / 200K / 1M 表已删除；不再存在“未知模型保守 128K”的隐式兜底。
- 上下文窗口同时用于 `mcp` 的历史截断阈值（`MaxContext`）；请求级截断按“整轮”删除，保留 assistant tool_call
  与 tool result 的配对，Claude 与 OpenAI 兼容路径一致。

## 📐 典型配置的 token 开销

按配置级公式，每枚币的开销：

| 配置 | 每币 tokens |
| --- | ---: |
| 3 周期 × 20 根，仅成交量 | 2,100 |
| 3 周期 × 200 根，仅成交量 | 21,000 |
| 3 周期 × 2000 根，仅成交量 | 210,000 |
| 4 周期 × 2000 根，全部指标 | 600,000 |

按 80% 上下文警戒线估算最大安全币数（另加 ~5K 静态开销）：

| 模型上下文 | 默认 3TF/K=20 | 3TF/K=200 | 3TF/K=2000 | 4TF/K=2000/全指标 |
| --- | ---: | ---: | ---: | ---: |
| 128K | 10（封顶） | 4 | 0 | 0 |
| 200K | 10（封顶） | 7 | 0 | 0 |
| 1M | 10（封顶） | 10（封顶） | 3 | 1 |

> `MaxKlineCount=2000` 是 Gate candlesticks 单次查询上限，不是提示词安全上限。真正的安全边界以绑定模型的运行时预算为准。

---

## 🔒 校验点与失败语义

1. **保存策略**：只按**实际绑定该策略且已启用的模型**计算 `渲染 prompt 估算 + effective 输出预算`。
   - 策略尚无绑定 trader：不点名任何模型、不产生模型窗口告警、不阻断保存。
   - 绑定但模型已禁用：不点名、不阻断；全部绑定模型禁用时返回 notice“绑定模型均已禁用，按默认 1M 评估”，
     继续使用默认基准。
   - 绑定模型中某个窗口不足：保存 200，警告点名模型与窗口，绑定该模型的启动门禁会拦截。
   - 所有绑定模型都窗口不足：400 `STRATEGY_TOKEN_OVER_LIMIT`，结构化返回模型/窗口，不落库。
   - 输出预算 > 有效输出上限：保存 200，警告说明运行时会按上限截断（非阻断）。
   - 旧行 `max_output > context`：警告说明运行时按窗口安全截断，请重新保存模型配置。
   - 并发能力更新：条件 UPDATE 冲突返回 409 `MODEL_CAPABILITY_CONFLICT`（可重试），其他校验错误 400，
     不返回 500，不落非法终态。
2. **启动 trader**：REST 与 Agent 共用 `kernel.CheckStrategyTokenGate()`；按绑定模型的 `Capability()` 与
   `EffectiveOutputTokenBudget()` 计算，输入侧使用生产渲染 prompt 估算（`prompt_estimate`）。
   输出预算低于 floor 时按上限运行并返回 notices，不再拒绝启动；绑定模型禁用时返回
   `trader.start.model_disabled` 而不是 token 门禁错误。
3. **运行时决策**：`GetFullDecisionWithStrategy()` 取数、渲染 prompt 后调用 `CheckPromptBudget()`；
   窗口、max_output、AI_MAX_TOKENS 与 effort 来自同一解析结果，超窗在调用点失败。
4. **AI 试运行**：选择模型时按该模型能力预检；未选择模型时按全局默认 1M 预检；真正调用前同样经过 `CheckPromptBudget()`。
5. **上下文截断/压缩**：客户端 `MaxContext` 等于有效上下文窗口，`prepareRequestForContext` 在超过
   `窗口 - effective 输出预算` 时按整轮丢弃最旧消息；交易决策只有一条 user prompt，不会被截掉。
6. **恰好等于窗口**：门禁放行（`required <= window`），进度条 100% 显示黄色 warning 而非红色；
   只有 `required > window` 才是 danger/告警。
7. **更新 trader 绑定**：REST `PUT /traders/:id` 与 Agent `manage_trader update` 在模型/策略变化时
   先按“候选绑定”调用同一 `CheckStrategyTokenGate`；被拦截时不写新绑定、不 auto-start、不改 `is_running`，
   返回结构化 `trader.update.token_over_limit` 与 `token_gate` 字段。仅改交易所/杠杆/扫描间隔不触发 token 门禁。
   更新后的重启只由 manager auto-start 决定，handler 不再按旧的 `wasRunning` 强制 `Run()`（A3-02）；
   响应返回持久化后的真实 `is_running`，被门禁拦截时为 stopped + `start_blocked`。
   legacy provider-slug 绑定在更新时解析为精确 id 并回写（B3-6）。
8. **模型能力缩窗（A3-01）**：窗口/最大输出/effort 变更前，对每个运行中且绑定该模型的 trader 用同一
   渲染估算 + 最近一次真实运行时输入（覆盖持仓/订单）检查新窗口。默认 409
   `MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS`，列出受影响 trader/模型/窗口/估算，不写模型、不热更新；
   `force=true` 先停止这些 trader（`desired_state=stopped`、`runtime_status=restricted`、`last_stop_reason=model_capability_reduced`），
   再应用模型更新；停止为非阻塞 detach，运行时全量加载/热更新在后台执行（响应 `reload_pending`），
   legacy provider-slug 绑定也会加载为 stopped 实例。写模型失败时保持 stopped 并返回
   `stopped_traders`/warning，需手动启动。窗口放大或仍可容纳当前渲染值时正常热更新。
9. **停止状态持久化**：显式停止、禁用/删除模型导致移除、auto-start 被门禁拦截、运行错误都会写入
   `desired_state=stopped`、`runtime_status`（手动/Agent 停止为 `stopped`，token 门禁/模型缩窗为 `restricted`，其余为 `failed`）、`last_stopped_at`、`last_stop_reason`；重新启用模型会重新加载 trader 但保持 stopped，
   需要用户手动启动。列表不再出现“DB 显示运行中但内存无实例”。`MarkStarted` 在成功启动时清空
   `last_stopped_at/last_stop_reason`；`MarkStopped` 只改写运行中的 trader，不覆盖已停止 trader 的原因（B3-4）。
   手动启动 `Run()` 失败会持久化 `runtime_error`，不再残留 running（A3-06）。
10. **并发删除 + 能力更新（A3-08）**：条件 UPDATE 0 行且行已被删除时返回可重试 409，不返回 500；
    无非法终态。
11. **不静默截断策略内容**：任何一层都不会删除币种、周期、K 线或指标来“塞进”上下文；超限就是超限，
    由用户调整配置、模型上下文窗口或换模型。

### 策略语言与界面语言（B4 P3-4）

策略工作室保存时会把 `config.language` 同步为界面语言；估算条请求使用打开策略时已加载的
config.language。两者不一致时，同一配置的估算可能相差约 0.4%（zh `373,014` vs en/id
`374,469`）。这是展示精度差异，策略保存门禁是最终权威；切换语言后估算条会重算。可接受，不修。
