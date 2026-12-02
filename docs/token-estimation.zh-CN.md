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

### 配置级 → 运行时安全系数

配置级 `EstimateTokens()` 看不到真实行情/渲染后的文本，而运行时用 ASCII 1.7 bytes/token 计。
复验报告实测差异：真实 352K prompt 约 2.8%，合成极端配置 13%–15.6%。保存/启动门禁统一使用
`ConservativeTotal = Total × 120%`（`store.ConfigEstimateSafetyPercent = 120`）作为比较基准；
`CheckPromptBudget` 仍用真实渲染文本。`kernel/config_gate_calibration_test.go` 用生产
`StrategyEngine` 渲染 9 种配置（300/1457/2000 根 K 线、默认/全指标、中英文、2×3 到 10×4）并对照
3 个窗口（128K/370K/1M）：配置级 → 渲染值的实际比率为 105%–109%，120% 留有约 10% 余量；
测试同时断言“门禁放行的组合，渲染 prompt + 输出预算不超过窗口”。固定系统提示词会让极小配置的
比率偏高（如 20 根 K 线约 143%），但绝对差只有数 K tokens，远小于任何受支持窗口。这样：

- 352K 策略 + 1M 模型：约 42%，不误杀；
- 370K 窗口 + 352K 策略：保守估算 425K + 输出预算 → 启动即拦截，不再“启动放行、每轮运行时失败”；
- 128K + 485K：仍拦截。

启动门禁 reason/UI tooltip 会同时显示原始估算、120% 保守值和 effective 输出预算。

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

1. **保存策略**：只按**实际绑定该策略且已启用的模型**计算 `保守估算 + effective 输出预算`。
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
   `EffectiveOutputTokenBudget()` 计算，配置级估算乘 120% 安全系数。输出预算低于 floor 时按上限运行并返回 notices，
   不再拒绝启动；绑定模型禁用时返回 `trader.start.model_disabled` 而不是 token 门禁错误。
3. **运行时决策**：`GetFullDecisionWithStrategy()` 取数、渲染 prompt 后调用 `CheckPromptBudget()`；
   窗口、max_output、AI_MAX_TOKENS 与 effort 来自同一解析结果，超窗在调用点失败。
4. **AI 试运行**：选择模型时按该模型能力预检；未选择模型时按全局默认 1M 预检；真正调用前同样经过 `CheckPromptBudget()`。
5. **上下文截断/压缩**：客户端 `MaxContext` 等于有效上下文窗口，`prepareRequestForContext` 在超过
   `窗口 - effective 输出预算` 时按整轮丢弃最旧消息；交易决策只有一条 user prompt，不会被截掉。
6. **恰好等于窗口**：门禁放行（`required <= window`），进度条 100% 显示黄色 warning 而非红色；
   只有 `required > window` 才是 danger/告警。
7. **更新 trader 绑定**：REST `PUT /traders/:id` 与 Agent `manage_trader update` 在模型/策略变化时
   先按“候选绑定”调用同一 `CheckStrategyTokenGate`；被拦截时不写新绑定、不 auto-start、不改 `is_running`，
   返回结构化 `trader.start.token_over_limit` 与 `token_gate` 字段。仅改交易所/杠杆/扫描间隔不触发 token 门禁。
8. **停止状态持久化**：显式停止、禁用/删除模型导致移除、auto-start 被门禁拦截、运行错误都会写入
   `is_running=false`、`last_stopped_at`、`last_stop_reason`；重新启用模型会重新加载 trader 但保持 stopped，
   需要用户手动启动。列表不再出现“DB 显示运行中但内存无实例”。
9. **不静默截断策略内容**：任何一层都不会删除币种、周期、K 线或指标来“塞进”上下文；超限就是超限，
   由用户调整配置、模型上下文窗口或换模型。
