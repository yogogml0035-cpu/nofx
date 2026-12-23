# NOFX 交易决策架构与 Agent 运行时第一性原理技术评估

日期：2026-12-23
状态：已收敛（用户确认按 Q1–Q29 推荐推进，补充主栈实测数据与 5 项实施前硬技术风险校核，可直接进入 `/to-spec` → `/to-tickets`）

## 1. 先校正三个根因误判

在讨论“换什么 Agent 框架”之前，先基于本机实测证据把三件容易混在一起的事拆开：

1. **当前 76 轮 0 成交，直接阻断原因不是 One Prompt 不会交易，而是收线门禁 Bug**
   - 实测主栈 `短线交易员-7d27` 76 轮决策中，模型在 #20（ETH 开空）与 #39（BTC 开空）都给出了完整的 SL/TP，但全部被 `unclosed_structure:15m` 拦截。
   - 根因在 `trader/scan_schedule.go`（收线后 5 秒取数）+ `market/data_klines.go`（Gate 返回的新开未收盘末根被标为 `open`）+ `kernel/engine_position.go`（校验数组末根 `LastBarStatus == "closed"`，而非校验模型引用的上一根已收盘 K 线）。
   - 75 轮有效行情中，150 份 15m 快照的末根 100% 是 `open`。在这个 Bug 下，换任何 Agent 框架（Eino、Pi、LangGraph、DSH）都一样一单也开不出去。
2. **“前端以为有效保护”不是后端没挂止损，而是前端状态机把“接口读取成功”误读成了“保护有效”**
   - 自动交易员已有随单 `tpsl_*` 触发价步长对齐、成交后按未触发条件单列表核验、缺失即市价全平的保护不变量（`trader/gate/protected_open.go`、`trader/auto_trader_ownership.go`）。
   - 真正漏洞有三处：① `web/src/components/trader/positionDisplay.ts:122` 在只有止盈没有止损时仍显示“有效”，且不校验快照时效；② 聊天助手手动开仓（`agent/trade.go:367`）明确不附带止盈止损；③ 条件单核验目前偏重“存在性”，尚未覆盖精确覆盖数量与独立于模型周期的实时保护监控。
3. **长耗时阻塞的本质是执行模型耦合，不是 Go 语言本身不能跑长任务**
   - Go 原生 goroutine + context + SSE 完全适合异步长任务，不存在“因为响应慢就必须拆到 Python/Node 进程”的语言瓶颈。
   - 是否拆分独立 Agent 服务，真正要权衡的是**故障隔离、热更新节奏、多语言插件生态与运维复杂度**，而不是请求会不会卡住普通 REST 接口（普通 HTTP API 与后台异步决策/SSE 流式任务在 Go 内部本来就不共用同步阻塞路径）。

## 2. 第一性原理：NOFX 究竟需要什么形态的 Agent？

NOFX 内部存在**两条完全不同的 Agent 负载**，混为一谈是后续选型走偏的最大根源：

| 维度 | 负载 A：自动交易决策引擎（Trading Decision Loop） | 负载 B：交互式交易助手（Interactive Assistant） |
|---|---|---|
| 触发方式 | 定时收线 / 市场事件触发，7×24 无人值守 | 用户主动聊天，实时等待流式回复 |
| 核心诉求 | 低方差、可回放、可审计、硬预算（步数/时间/token）、确定性风控、强一致仓位状态 | 多轮对话、排障、配置管理、自然语言操作、长任务进度可见 |
| 对生态的需求 | 极简闭集只读取证工具（Gate 行情、持仓、条件单、历史记忆），**不需要**开放式插件市场或 bash/文件系统执行 | 可能需要更丰富的工具、技能、外部情报/MCP（如 Gate MCP 的新闻/链上/资讯） |
| 故障后果 | 资金损失、重复下单、无保护裸仓、错过止损 | 回复失败或重试，不直接等于裸仓 |

**核心结论**：
- 负载 A（自动交易决策）要的是**极度克制、确定性可回放的有界状态机 + 少量工具调用**，而不是重型通用桌面/对话 Agent 框架。
- 负载 B（交互式助手）才是“需要用户等待、长耗时、偏对话与插件生态”的场景。仓库 `agent/agentic_loop.go` 已经有一个轻量 Go 原生 tool-calling loop，但它和旧的 5 层记忆/planner/skill 栈并存且高度臃肿。

## 3. 五种候选框架/底座的横向技术评估

以下结合本机实测、GitHub 官方仓库状态（2026-12-23 核验）与本仓库代码现实做客观对比：

### 3.1 Go 原生方案：自建极简 Harness vs Eino vs ADK-Go

| 方案 | 仓库活跃度（2026-12-23） | 优势 | 劣势 / 风险 | 适配度 |
|---|---|---|---|---|
| **Go 轻量自建有界 Harness**（基于现有 `mcp.AIClient`） | 零新框架依赖，复用现有 9 家 provider + reasoning effort + token 预算 + attempt 审计 | 几百行代码可控；完全复用现有 SQLite/PG、Gate 适配器、reasoning/usage 审计；单二进制部署；确定性回放最容易 | 需要自己写少量工具分发、循环预算与状态序列化；没有现成可视化图调试器 | **负载 A 首选** |
| **CloudWeGo Eino** (`cloudwego/eino`) | 13.9k★，最新 `v0.9.24`（2026-12-14） | Go 生态目前最成熟的 LLM/Agent 框架；自带 ADK（ChatModelAgent、工具循环、interrupt/resume、Graph 编排） | 引入大框架抽象层；其 `ChatModel` 需重新适配 NOFX 现有的 9 家 provider、自定义 relay、thinking wire budget 和 attempt 级审计 | 中等；仅在需要复杂图编排/HITL 时划算 |
| **Google ADK-Go** (`google/adk-go`) | 9.1k★，最新 `v2.11.0`（2026-12-18） | 官方 Go Agent 工具包，并发友好、代码优先 | 偏向 Gemini 生态与 A2A 范式；同样要重做多 provider 与推理预算适配 | 偏低 |
| **LangChainGo** (`tmc/langchaingo`) | 9.8k★，活跃 | 社区老牌 | 历史包袱重、Agent 循环抽象弱于 Eino/ADK-Go | 不推荐 |

### 3.2 独立多语言 Agent 服务方案：Pi SDK vs LangGraph vs DSH

| 方案 | 技术栈与现状 | 优势 | 劣势 / 风险（结合本机真实证据） | 适配度 |
|---|---|---|---|---|
| **Pi SDK 1.8.0** (`@earendil-works/pi-coding-agent` / `pi-agent-core` / `pi-ai`) | TypeScript / Node ≥ 22.19；本机 BlueInk 已生产级踩坑并有完整 `pi-agent-dev` skill | 会话管理、流式事件（`agent_settled`）、扩展钩子、自定义工具闭集非常清晰；初始化实测中位仅 **11.4 ms**；适合独立 Node Agent 服务 | 需要维护 Go + Node 双栈与跨进程协议；默认偏向 coding-agent（必须显式关闭默认 `read/bash/edit/write`、隔离 `~/.pi` 与项目信任）；对纯交易数值决策循环而言偏重 | **独立服务若只看对话/多步骤研究助手，是 TS 侧最佳候选**；用于高频自动交易决策则增加跨进程与双栈税 |
| **LangGraph** (`langchain-ai/langgraph`) | Python（也有 JS 版）；46.7k★，2026-12-22 仍有更新 | 显式状态图、checkpoint 持久化、HITL 暂停/恢复、时间旅行回放生态最成熟 | 引入第三套语言栈（Go + TS 前端 + Python Agent）；在 NOFX 中需要再搭一套 Python 服务、模型网关、鉴权与跨语言 DTO；对“单交易 Agent 有限取证循环”属于高射炮打蚊子 | 仅当团队决定把量化研究/回测/Agent 全部沉到 Python 时才成立 |
| **把 NOFX 做成工作台插件放到 DSH 底座上** | DSH（DeepSeek 桌面/本地 Agent 运行时 + Cordis 插件生态） | 复用 DSH 现有桌面端交互、会话、插件市场与本地技能 | **存在根本性产品与架构错配**（详见第 4 节对抗审查） | **强烈不推荐作为 NOFX 交易底座** |

## 4. 对“独立 Agent 服务”和“放进 DSH 做插件”的对抗式审查

### 4.1 对批注想法 A：“把 NOFX 做成工作台插件挂在 DSH 上”的尖锐反驳

这个构想听起来很诱人（“不用再自己造一套 Agent 底座了”），但从第一性原理看有四个硬伤：

1. **运行时属性完全相反**：NOFX 的核心是 **7×24 服务端守护进程**（Docker 容器、`localhost:8888` / 远端服务器常驻、定时收线扫描、独立止损监控、订单同步、多交易员并发）。DSH 本质上是面向交互会话与桌面插件生态的运行时；你总不能因为合上笔记本、重启桌面客户端或插件热重载，就让实盘永续合约失去监控。
2. **启动与桥接成本已在 BlueInk 实测暴露**：本机 BlueInk 实测数据显示，DSH 无模型初始化中位耗时 **944 ms**（含子进程/网关握手），且需要额外的宿主-应用事件桥接与多模态投影兼容，一旦底座版本演进就会连带牵制业务。交易系统追求的是**最小故障面**，不是绑定重型外部桌面底座。
3. **方向倒置**：正确方向不是“NOFX 寄生在 DSH 里”，而是**NOFX 自己保持独立、完整、无头可部署的交易与执行内核**；如果将来你想在 DSH 或 Codex/Claude 里随时查 NOFX 仓位、看决策、触发分析，应该把 NOFX 的受控接口以 **MCP Server / Skill** 暴露给 DSH 调用，而不是把交易终端整个塞进 DSH。
4. **UI 体验会被底座绑架**：你刚才已经对仪表盘切换器和左右布局不统一非常敏感；把专业交易终端做成通用聊天外壳里的插件工作台，只会让 K 线、持仓、风控告警和决策审计受限于宿主壳的布局与生命周期。

### 4.2 对批注想法 B：“拆一个独立 Agent 服务，普通请求走后端，长耗时走 Agent 服务”的对抗式审查

这个想法**直觉对了一半，但隐含了一个架构陷阱**：

- **对的那一半**：把“慢、非确定、可能崩溃/超时、迭代快”的 AI 推理链路，与“快、确定、不能挂、直接管资金”的交易执行与 REST API 解耦，是对的。
- **隐含的陷阱**：
  1. **Go 后端本身不会因为长耗时 Agent 阻塞普通请求**：把自动交易决策放到异步 worker goroutine、把聊天长任务放到独立的 async job + SSE 流，普通 REST 接口（`/api/positions`、`/api/account`、`/api/klines`）完全不受阻塞。拆分独立进程并不能自动解决任何“Go 并发阻塞”问题，因为这个问题在 Go 里本来就不存在。
  2. **拆服务会立刻引入五笔真实工程税**：
     - 跨进程状态一致性（SQLite 单写者锁竞争，或者必须迁移到 Postgres / 全部经内部 HTTP/gRPC 回调 Go 后端）；
     - 认证、模型配置、API Key 解密与 Token 预算双份维护（NOFX 刚在 Item 52 把 9 家 provider 的上下文窗口、reasoning effort、attempt 级审计收口到 Go `mcp/`）；
     - Docker Compose 从 2 容器变 3 容器，本地 `dev-offline`、`main`、健康检查、优雅停机全部要改造；
     - 跨语言调试与确定性回放成本上升；
     - 交易上下文与最新持仓快照需要序列化跨网传输。
  3. **唯一真正值得拆独立服务的理由只有两个**：
     - 你明确要引入 **TypeScript（Pi SDK）或 Python（LangGraph）的专属 Agent 生态**，且愿意为之长期维护双语言栈；
     - 或者你明确要求 **Agent 进程可独立重启/热更/限流，进程 OOM 或升级时完全不中断交易员保护监控与订单同步**（注意：即便要进程隔离，也可以用 **Go 拆出第二个轻量二进制/服务**，无需切语言栈）。

## 5. Gate 官方能力核验补充（2026-12-23）

本机直连 `www.gate.com/docs/developers/...` 持续被对端 TLS Reset（与仓库 `docs/research/gate/gate-price-order-docs.md` 记录一致），但通过 GitHub 官方组织 `github.com/gate` 与仓库内已留档的 `gateapi-go/v7@v7.2.184` 原文核验到以下关键事实：

1. **Gate 官方 Agent 基础设施（`gate/gate-for-ai`、`gate/gate-mcp`）**：
   - 提供 Hosted MCP 端点：公共行情 `/mcp`（83 tools，无 OAuth）、交易账户 `/mcp/exchange`（OAuth2，最多 310 tools）、资讯 `/mcp/info`（32 tools）、新闻与情绪 `/mcp/news`（18 tools）。
   - **判断**：对于 NOFX 自动交易引擎的**下单、风控、K 线主循环**，不应走外部 hosted MCP（增加公网中转延迟、OAuth 依赖与不可控工具面），应继续直连 Gate APIv4（`gateapi-go/v7`）；但 `/mcp/news` 与 `/mcp/info` 可以作为未来可选的只读补充情报源。
2. **Gate WebSocket V4（`gate/gatews`）**：
   - 官方维护 Golang SDK（`gate/gatews`，2026-12-17 更新），可支撑实时持仓/订单/价格流与**独立保护监控**，减少对 60 秒轮询的依赖。
3. **Gate APIv4 条件单已知现实边界（仓库已实测）**：
   - `PUT /futures/usdt/price_orders/amend/{order_id}` 在实测环境返回 404，旧路径返回 `1077 APIOrderNotSupportUpdateTouchOrder`，因此修改保护单的实际可靠路径仍是受控撤旧建新。
   - 随单 `tpsl_*` 触发价必须先按 `order_price_round` 对齐，且成交后必须以 `GET /futures/usdt/price_orders?status=open` 为准，绝不能只信委托字段。

## 6. 对其余 21 条已按推荐采纳决策的隐患审查

你对未批注项表示“按推荐实施”，但以顶级工程师标准，下面 4 处把推荐直接落地仍有隐藏漏洞，必须在写正式计划前拍板：

1. **Q6（聊天助手手动开仓强制保护）与 Q8（单笔 2% 本金风险上限）的耦合未拆清**：
   - 聊天助手手动开仓强制要求止损止盈后，是只强制“必须提供 SL/TP 并随单提交”，还是连“本金 2% 亏损上限 + `position_percent` 仓位计算 + 纳入 trader 归属管理”也一起强制？如果不拆清，用户说“帮我手动开 100U BTC 多单，止损 85000”时，系统可能直接改写用户下单金额或拒单。
2. **Q10/Q11（独立保护监控）在“仅缺止盈”与“触发后未成交”时的自动动作边界**：
   - “确认缺止损 → 复读确认 → 立即市价全平”是现有高确定性红线；但“缺止盈”不应市价全平（应告警或按策略补挂/留给下一轮），“保护查询接口连续失败”也不能误触发平仓，但必须升级为最高级别阻断新开仓与强告警。
3. **Q14（精简默认输入 + 按需取证）与当前 187K token 构成的真实来源未二次确认**：
   - **已实测定位（2026-12-23，主栈 `nofx-nofx-1` `/app/data/data.db` 只读核查）**：
     - 短线交易员（DeepSeek-V4.1-Flash-1017）第 76 轮 `input_prompt` 共 **319,255 字符**，其中 **99.6%** 来自 2 个币种 × 4 个周期（5m / 15m / 1h / 4h）× 300 根全量原始 K 线表（每段 38K–41K 字符，8 段合计约 317.7K 字符）；市场环境、头部信息、数据可用性说明合计仅 ~1.2K 字符（0.4%）。
     - 长期交易员（`gpt-6.2-sol`）第 4 轮 `input_prompt` 共 **165,077 字符**，同样 **99.4%** 来自 3 币种 × 100 根 K 线表。
     - 由此得出一条反直觉的硬结论：**当前 187K token 与 54 秒延迟的主要成因不是“模型没有工具”，而是策略把 300 根全量原始 K 线全周期无差别平铺进单次提示词**。如果新 Harness 只是把 300 根原文搬到工具返回值里让模型多轮拉取，反而会因为多轮前缀重发变得更慢更贵；真正降本提效必须先靠“默认输入改为紧凑多周期结构摘要 + 近期关键窗口”，把长历史/原始细表降级为按需区间查询工具。
4. **Q21/Q22（一次性删除旧逻辑与历史兼容分支）的波及面**：
   - 仓库当前同时存在“非 Gate 交易所适配器（Binance/OKX/Bybit 等，且 AI 自动开仓目前全部 fail-closed）”和“聊天助手两套并存大脑（`agentic_loop.go` v2 + 庞大的 legacy planner/skill/workflow 栈）”。你说“彻底删除不需要的旧逻辑，不做兼容分支”，必须先划清本次“彻底删除”的精确边界，避免误删你还要用的模块，或者反过来留下半截旧代码。

## 7. 推荐的最终架构收口（供第 2 轮决策）

1. **自动交易决策引擎（负载 A）**：
   - **采用 Go 原生轻量有界 Harness**（进程内模块或独立 Go worker 进程，共用 `nofx` 代码库与 `mcp/`、`market/`、`store/`）。
   - 不引入 Python/LangGraph，不把交易核心塞进 DSH，也不为自动交易决策单独引入 Node/Pi 跨语言服务。
   - 先独立修复收线门禁 Bug 与前端保护状态机 Bug，建立真实基线，再用同一套历史快照对比“精简快照 + 有限取证循环” vs “精简 One Prompt”的真实耗时、token 和收益质量。
2. **交互式交易助手（负载 B）**：
   - 明确是否留在本次范围。如果本次聚焦仪表盘 + 保护边界 + 自动交易决策升级，交互式助手只改“强制保护开仓”这一条安全红线，不顺带推翻聊天助手底层框架；若要一起重做交互式助手并追求独立长任务 Agent 生态，再单独立项评估 **独立 Go Agent 服务（Eino / 自建）** vs **独立 Node 服务（Pi SDK 1.8.0）**。
3. **未来与 DSH 的关系**：
   - NOFX 保持独立服务端产品；未来需要接入 DSH 时，通过 **NOFX MCP Server** 把只读查询与受控操作暴露给 DSH，而不是反向寄生。

## 8. 最终技术审查发现的 5 个隐藏工程硬坑（实施前必补进 Spec）

在用户全盘确认 Q24–Q29 推荐后，直接核对源码暴露出 5 处不靠猜、必须写进 Spec 合同的技术缺口：

1. **`mcp.Client.CallWithRequestFull` 目前缺失逐 attempt 留痕（`mcp/client.go:691,790`）**
   - 现有 `CallWithRequest` 和 `CallWithMessages` 走 `runAttempt` 记录每次真实 HTTP attempt 的耗时、hash、usage 与错误（`ai_usage_attempts`）；但 `CallWithRequestFull`（唯一返回 `ToolCalls` 的入口）**绕过了 `runAttempt` 且不记录 usage/attempt**。
   - 如果有界决策 Harness 直接调用 `CallWithRequestFull`，将立刻导致 `ai_usage_records` / `ai_usage_attempts` 与成本统计全线失明。必须先给 `CallWithRequestFull` 补齐 `runAttempt` 级留痕，并把多轮工具调用的累计 token / 耗时 / 每轮工具轨迹归档到同一 `decision_id`。
2. **手动作业走 `OpenProtected` 会误写 `t-nofx-ai` 归属备注，导致自动交易员抢管手动仓（`trader/gate/protected_open.go:103`）**
   - Q27 已确认聊天助手手动开仓必须带随单 SL/TP，但**仍归属手动仓，不被自动交易员擅自接管平仓**。
   - 源码里 `GateTrader.openProtected` 当前把下单备注硬编码为 `aiTraderOpenText = "t-nofx-ai"`，而订单同步层正是按 `t-nofx-ai` 判定某笔仓位归属自动交易员（D40）。
   - 因此 `ProtectedOpenRequest` 必须显式区分开仓归属来源（如 `OrderText` / `Origin`：`t-nofx-ai` vs `t-nofx-manual`），禁止手动保护开仓复用 `t-nofx-ai`。
3. **K 线策略自选 `SOL_USDT` 混写 + 187K 原始 K 线平铺的真实收益门槛**
   - 主栈短线策略里 `static_coins` 实际存有 `["BTCUSDT","ETHUSDT","SOL_USDT"]`，同时短线策略明确写着“K 线是第一证据、结构判断只用已收盘 K 线”。
   - 精简默认快照不能只靠砍字段，必须保证“默认紧凑摘要（例如最近 N 根已收盘 K 线 + 关键结构位/波动/量能摘要）足够单次完成常规 WAIT 判定”，把 90% 以上的无信号周期收敛在 **1 次模型调用、输入大幅下降**，只有出现疑似交易结构时才触发工具拉取细粒度或更长区间证据。否则 Harness 只会制造多轮调用税。
4. **独立保护监控接入 `gatews` 前必须保留 REST 周期核验作唯一权威兜底**
   - `gate/gatews` 断线重连、订阅静默丢失或私有频道鉴权抖动在实盘不可避免，且现有 `trader/gate/trader_orders.go:525` 在条件单列表失败时会静默吞错返回普通挂单。
   - 独立保护监控应采用“WebSocket 事件实时加速触发 + 固定短周期（如 15–30s）REST 强制对账”双轨驱动，并彻底修复 `trader_orders.go` 静默吞错问题，避免 K 线图挂单展示与保护监控出现假绿。
5. **“一次性删除旧逻辑”与“先拿基线再对照 Harness”的顺序冲突**
   - Q29 同时要求“阶段 1 先修收线门禁拿基线、阶段 3 用同快照对照验证 Harness 增益，然后彻底删掉旧 One Prompt 路径”。
   - 对照验证只能在**离线回放评估脚本 / 影子评估**里做，最终合入分支交付给生产时只保留唯一的新有界决策 Harness（且单次能决策时直接 1 轮结束），绝不在生产运行时保留 `V1/V2` 双轨切换开关或历史兼容分支。
