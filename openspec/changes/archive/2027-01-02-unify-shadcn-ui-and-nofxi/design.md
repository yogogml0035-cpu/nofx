# Design

## Context

基线 ef9de71e。动机见 [提案](proposal.md)。旧工作台变更 unified-harness-trader-attribution 已合入代码，基线仍存它的增量。这里同时对照已归档修复、团队术语与 ADR 0001–0005。旧变更的归档单独处理，本次不移动或重写它。

| 现状和取舍依据 | 本次边界 |
| --- | --- |
| 旧主规格仍写聊天端点和最早本金口径。现行路由见 api/agent_routes.go、api/server.go，旧变更 N1、O1–O3 与 ADR 0003/0004 的取代说明已切至任务和区间贡献 | 按已合入行为回归，不复活 /agent、/data、聊天端点和旧盈亏计算。选模仅增补独立要求，避免覆盖 N1/N2。保留 O2 账户数，作为有效数据放入指标行 |
| ADR 0001 保留浅色与本地功能，ADR 0003 曾保留旧跳转和 NofxSelect，ADR 0004 规定报错原文可见 | 本次替换控件、跳转和展示契约，允许 Go 返回业务事实。模型协议、五档参数、余额及归属算法不变。旧图表、颜色与路由按功能分辨，不按文件整删 |
| 旧变更 R4a 的数据可靠性、T5a 的重启延续、W5 的停机提示，以及团队指引中的文字确认和排障下一步 | 有关报价、证据时点或限额的事实留在相关值与警告中，不保留无差别说明。一次失效限本次升级。确认绑定原卡，建议仅应请求给出。实施时修订相冲突的项目行为说明和 ADR 取代说明，不改历史归档与个人规则 |
| Go、独立 Harness 和客户端分开重建，Web 与 Telegram 各有建卡器和权限 | 共用事实和数据库裁决，不合并会话。自动交易、网格、手动交易仍由 Go 执行。保留旧变更 C1–C3、H1–H5、T1–T5 和两个后续修复的流式、凭据扫描与授权约束 |

## Goals / Non-Goals

- 用户能辨认一次操作的对象、范围和结果。同一业务值在 HTTP、会话、工具、流和卡片上可核对。UI 不从显示文本推断权限。
- 沿用现有 API、数据源、存储、轮询和事件序号，不加新交易路由、服务、任务队列、全局错误平台、翻译服务、主题切换或兼容开关。只增加下文可追溯的必要信息。
- 同一变更分层提交、统一送测。破坏性读写方和最小 Web 消费端同层切换，确保每层可编译且无双格式兼容，不能发布中间组合。单部署单登录账号不意味着只有一个实际账户。

## Decisions

### D1 页面和组件的职责

在 web/ 用官方 shadcn CLI 的已有 Vite 工程流程，评审生成的 diff，保留 React 18、Tailwind v4 和现有兼容依赖。配置 web/components.json 时显式设置 `"utils": "@/lib/cn"`（复用现有 `web/src/lib/cn.ts`，不生成重复 `lib/utils`）；web/tsconfig.json（补齐 `paths`）、vite.config.ts 与 vitest.config.ts（通过 `mergeConfig` 共享配置）一致解析 `@/` 到 `src`。Tailwind v4 保持沿用现有 `@tailwindcss/postcss` 与 `web/postcss.config.js` 单一构建管线（不混入 `@tailwindcss/vite`），补齐 `tw-animate-css` 支持 Radix 动效。替换现有 `web/src/components/ui/select.tsx`（`NofxSelect`）时必须在同一提交内同步迁移全部调用方与 `select.test.tsx`，避免中间层构建断裂。使用 web/src/components/ui、Lucide、Radix 和 Sonner，按需增补依赖并同步 web/package.json 与 package-lock.json，不套用整页模板或引入第二套基础库。无新环境变量、Compose 或 .env.example 变更。

| 需求 | 使用位置及组件 | 删除与保留 |
| --- | --- | --- |
| U1–U3 | Button、Input、Select、Dialog、AlertDialog、Tabs、Tooltip、Table 统一表单、确认、指标与弹层。可搜索选择器保留输入过滤，普通选择器保留键盘语义，原生基础无对应功能时按同一规范组合 | 先核对已有 ui/input、select、alert-dialog 与调用方。一个组件保留一个实现，禁止无行为包装。保留安全来源提醒、密钥掩码、交易员启停、模型能力影响确认、Telegram 绑定、策略导入和 12 项市场参考；清理 `web/src/lib/modelConfigErrors.ts` 的原始错误拼接 |
| U4–U7 | AppRoutes、HeaderBar、WorkspaceOverviewStrip、LandingPage、FAQPage 和登录壳统一导航及状态。图表仍用原引擎 | 删除 LEGACY_HASH_ROUTES、LegacyHashRedirect、DashboardRedirect、旧 PAGE_PATHS 项、名称/前缀匹配、PunkAvatar 和无引用背景、图标、旧文案、测试夹具、依赖。更新 web/scripts/shots/capture.mjs 的旧跳转断言并增补未初始化夹具，旧路径仅留负例 |
| P1–P7、C1–C10 | 表格主操作为平仓，后端允许时露出补止损并接管，其他动作用 DropdownMenu。确认卡用变更行和必要警示，错误详情共用 Collapsible | 去掉重复摘要、已绑定对象行、重复警告、正常回执编号和装饰图标。长名称可查看全文，单位、正负号、状态短词和安全提示不靠颜色或悬停 |
| N3–N7、S1–S6 | 桌面可调宽分栏、窄屏 Sheet、工具 Collapsible，复用输入框和会话状态。优先采用可键盘操作的 Resizable 分隔条 | 去掉 1100px 固定宽度分支、贴边栏、重复遮罩、装饰副标题、通用声明与 `AskNofxiPayload.autoSend`。保留模型选择、焦点解绑/恢复、偏好、清空、取消、中文输入法和快捷键 |

以现有实际色值映射语义变量。主蓝 #295be8、画布 #f6f8fc、面板 #ffffff、正文 #192434、次文 #637087、边界 #e3e8f1、盈利 #2e8b57、亏损 #d6433a。颜色不足以承载细字时使用深色正文和标识。迁出 brand.css、index.css 有用规则后删除旧变量、金色别名、深色与霓虹规则和重复覆盖。用组件状态、字号与留白分组，业务页去修饰状语和重复说明，保留条件、时效、否定、风险与读屏名称。把组件选择、颜色、键盘、文案和双语示例写入 web/ 的团队开发说明，配套实用例，避免另起展示站。交付前用同数据夹具对比改版前后截图，核实主色体系无漂移。

- 未初始化沿用 GET /api/config、POST /api/register 首账号流程；已初始化时 `FlowLanding` 与 `LoginRequiredOverlay` 隐藏注册入口，`/register` 仅保留关闭说明且第二次注册被拒；`useSystemConfig` 在请求失败时不得永久缓存 rejected promise，必须允许重试且在配置未知期间保持注册关闭。登录、退出和 /reset-password 主机恢复不变。/、/faq、/setup、/login、/workspace、/traders、/strategy、/settings（含 tab=models 等）及 404 逐页验证。登录前受限数据不可见，登录后普通入口为总览。只接受本人完整标识的 `?trader=`，`?view=overview` 优先；非法链接回总览并清焦点。
- /faq 的“关于与声明”承接锁定的 Lightweight Charts 5.1.0 对应 NOTICE 正文及 TradingView 链接、社区和声明；设置页提供直达同一区块的入口。工作台不显示常驻标识。首页页脚保留项目链接、Telegram 和风险提示。发布前核实授权、链接与对应版本源码获取方式，社区链接不冒充当前版本，禁止自动公开源码。
- 桌面建议外距 12px、圆角 16px、轻描边和阴影。宽度夹在内容可用下限和保留主区所需空间之间，容器变化与 125%–200% 浏览器缩放时重排图表、收纳次要列，表格允许局部横滚，核心控件与输入框不裁切。1024px 起并排，低于该宽度用有标题和焦点管理的抽屉。分隔条支持键盘与指针。关闭面板只退订，跨断点沿用同一状态，恢复焦点与单一订阅。用户上翻历史时不强制滚到底。
- `StrategyStudioPage` 切换界面语言时，无论当前处于干净还是已编辑脏状态，都必须保留脏标志、已编辑字段、市场参考展开/选中项及未改动的 `config.language`，不得因切语言重拉默认配置或自动保存。

### D2 工作台读写和持仓身份

以下地址均省略 /api。登录用户来自认证上下文。客户端姓名、传入账户、请求序号和模型参数不产生权限。`/status` 与 `/positions` 必须校验完整且归属本人的 `trader_id`，不再接受名称或短前缀。所有新增字段为现有响应或请求的组成部分。

| 入口 | 事实来源与输出 | 错误及终态 |
| --- | --- | --- |
| GET /workspace/summary、/status、/positions、/traders/:id/start-context | 复用运行意愿、运行状态、保护监控、捕获时刻、当前管理者及限制。新增守护状态 `keeper_state` 和最近成功守护核对时刻 `keeper_checked_at_ms`。保护数据补全 `stop_loss_covered_quantity`、`take_profit_covered_quantity`、`position_quantity`、已观测部分保护价与 `issues[]`。同源投影给总览、详情、助手 | 仅聚合可见对象，摘要不增加交易所请求。无法验证显示 unknown，无采集和空仓分开。现有口径下保留同一实际账户只计一次及贡献缺口 |
| GET /traders/:id/start-context → POST /traders/:id/start | 仅在该仓允许 `add_protection` 且可证止损不足时进入。沿用 60 秒快照、request_id、context_id、逐仓 decisions 与 stop_loss | 拒绝非法选项、非正价格，快照或账户、仓位、保护、策略及限制变化返回 409 STATE_CHANGED。确认前列出启动或重启与多仓选择，回读止损足额才转管理者。启动成功不能覆盖交接失败 |
| POST /traders/:id/positions/:lifecycle/management、/traders/:id/close-position | 沿用身份、方向、数量、原仓修订和确认。人工、禁动、解除后回读限制和期限 | 旧仓变化拒绝，不扩大人工权限，不补发全平。成功刷新原账户、仓位和启动上下文 |
| GET /traders/:id/stop-context → POST /traders/:id/stop → GET /traders/:id/stop-operations/:operation | 依据运行批次和同一 request_id 关联 operation_id。保留意愿写入、权限收回、守护、网格撤单范围与未决结果 | 取消零撤单，未决不报已停。沿用原回查更新一处结果，区别停止决策、交易所成交和保护工作 |

停机隐藏监控噪音必须满足零额外 REST 断言：`position_snapshot_known && position_count == 0 && pending_intents == 0 && pending_stop_ops == 0 && active_protection_replacements == 0`。任意一项未知或非零时必须呈现可见告警，禁止静默隐藏。

守护状态不能从 `is_running`、连接枚举、`stopped_protection_active` 或 `tm.keepers` map 缺失推断。在 `TraderManager` 维护轻量的单交易员内存守护遥测项（`instance_generation`、`state`、`last_checked_at_ms`、`check_interval`），在 `StartStopKeeperFor` 启动失败、交接停机、正常核对和实例替换时写入同一项，复用已有周期与完成信号，不新建轮询。实例替换时丢弃旧代回报；超出 `2 * check_interval` 无活跃实例成功核对或核对失败则转为 `unknown`/降级，只有可证停止才报中断。

Gate 计算有效覆盖时保留已计入的各侧数量和原有容差，在 `types.PositionProtection` 中将「已观测部分保护单触发价/数量」与「足额有效保护价」分开保存，避免 `0.64 / 1.285` 部分止盈场景把现有触发价抹零；按具体失效分支产生 `issues`，例如 `{code: "coverage_short", params: {kind: "take_profit"}}`。在 `UpdateProtection` 中，当现有保护单未覆盖全仓时跳过 `amendProtection`，明确经先撤部分单再全仓替换流程并在确认卡披露该影响；`agent/manual_trade.go` 调用 `UpdateProtection` 执行 `update_stop_loss` 时必须传入有效的 `Principal` 与 `MaxLossPercent`。

“问 NOFXi”只预填，移除 `AskNofxiPayload.autoSend`。已有文字时让用户选择保留或替换，不静默覆盖。持仓草稿以当前用户保存原交易员、合约、方向、`lifecycle_id` 与 `revision`，界面展示业务目标，沿用 `workspace_context` 并增加可选 `position_ref`（后三类身份字段，合约用 `active_symbol`）。`HandleCreateTask` 对 `position_ref` 采用存在性感知解码（如 `json.RawMessage` 包装），显式传 `null`、非法方向、越权或无效目标由 `TaskService.Create` 硬返回 400/403/404，不再走 `sanitizeWorkspaceContext` 静默丢弃；原仓 `revision` 过期返回 `409 POSITION_REF_STALE`，前端保留输入草稿并提示一键重绑或清除目标。切换焦点不改旧草稿，解除或明确改问其他对象时清除冲突引用、重新选定；禁止静默降级成其他仓位的写操作。在 **Web 与 Telegram 全部非开仓手动交易动作**（`close_*`、`close_*_partial`、`update_stop_loss`、`update_take_profit`、`set_trailing_stop`、`cancel_trailing_stop`）中全面禁止 `findOpenPositionForSymbol`，要求显式 `position_side` 并与已核实的 `lifecycle_id` + `revision` 对照。多账户、双向仓或同向重开无法证明唯一目标时只澄清。无新增交易工具或持仓行写接口。

### D3 最小展示契约和助手任务

沿用 Go 类型、Web 中英文词典与 Telegram 渠道渲染。Go 输出业务码和类型化参数，界面从当前语言取短词。前端正则删 UUID 会误改用户名称，持久化两套译文会锁死历史，故两者都舍弃。标准业务接口复用现有 `api/errors.go` 的 `error_key`/`error_params`；助手任务与提案接口统一使用 `{code, params, operation_id?, proposal?}`，不保留双套别名字段，禁用任意错误字符串和原始对象通传。

| 入口与用途 | 调整后的约定 |
| --- | --- |
| POST /agent/tasks | 沿用 `request_id`、`message`、`lang`、`model_id`、`session_version`、`workspace_context`。`position_ref` 可省，提供时做存在性感知校验并强绑定 `trader_id` 和 `active_symbol`，拒绝 `null`、非法方向、越权及 `409 POSITION_REF_STALE`。纳入原幂等摘要、任务输入和焦点快照。相同请求同载荷返回同一任务 202，不同载荷 409；无可用模型返回 400 + `MODEL_NOT_CONFIGURED` / `MODEL_UNAVAILABLE`。独立确认指令在 Go 拦截返回 `400 PROPOSAL_TARGET_REQUIRED`。保留 `/clear` 特例 |
| GET /agent/session、GET /agent/tasks/:id/events?after= | 保留会话代、任务标识、连续 `seq`、终态、v2 快照、`pending_proposals` 与 `recent_proposals`。SSE 与普通回读共享安全投影。快照之后从连续游标补齐，重复帧不追加，缺口重连。未知/缺失状态只读，查询失败非 2xx，窗口外的本地卡无权推定成功或恢复操作 |
| 工具进度与 v2 快照 | 以任务内 `call_id` 去重、用映射后的 `kind` 分组。`state` 取 `running`、`completed`、`failed`、`unknown`、`pending_confirmation`。`ExecuteHarnessAssistantTool` 回调与 `ReturnEvent` 落库前先检查业务结果 JSON（含传输 `OK: true` 但返回 `{"error": ...}` 的业务拒绝，映射为 `failed`），剥离原始 `args`/`result`。`AgentTaskSnapshot` v2 的 `tools[]` 保存 `{seq, call_id, kind, state, target_label?, account_choices?}`，`proposals[]` 保存权威 `proposal_id` 与展示顺序；已压缩历史任务无原始事件时按确定性回退映射（`OK == nil -> unknown`、`OK == false -> failed`、`OK == true -> completed`，缺失提案引用只读展示） |
| 提案与事件 | 同一 `proposal_id` 关联任务、授权和原卡。沿用 `action_kind`、`object_type`/`id`/`version`、`risk`、`expires_at`、`status`、`affected_traders`、`options` 以及执行结果。`title`/`summary` 改由动作及 `target_name` 等已核实参数在渠道渲染。`diff[]` 用 `field`、`before`、`after`、必要单位和业务枚举，`warnings[]` 改为 `{code, params}`，`options[]` 保留 `key` 与合法目标，标签由渠道生成。失败用 `code`、`params`，回读结果在**所有状态**下均走白名单投影（仅保留 `operation_id`、`stage`、`refresh_scopes` 与安全业务字段，剔除 `account_key` 及原始 `error`/`protection_error`）。内部枚举不得直显 |
| 模型及其他失败 | 模型拒绝、强制能力变更受限停机（`kernel/model_capability_check.go`、`api/handler_ai_model.go`）、账户占用、状态与确认失败统一按已有 HTTP 分类和 `code` + 允许参数返回。`REASONING_EFFORT_UNSUPPORTED` 仅在结构化错误字段/参数明确匹配 `reasoning.effort`、`reasoning_effort` 或 `thinking.budget_tokens` 时触发，提及 `max_tokens`/`context_length` 或未分类 400 一律回落通用 `MODEL_REQUEST_REJECTED`。`ACCOUNT_BUSY` 在内部结果保存冻结的 `{occupant_name_at_failure, occupant_owner_user_id}`（绝不下发内部 ID），每次投影复核 `occupant_owner_user_id == caller_user_id`，有权时仅下发获准账户别名和冻结占用者名，无权时下发通用占用原因。禁止返回未过滤 `error`、`error_message`、`result.error`、原始请求、日志路径或内部地址。详情限安全错误码和存在的操作号，无详情不画入口 |
| POST /agent/tasks/:id/cancel、DELETE /agent/session | 停止回复取消未提交步骤，断网未确认保留待核；清空推进本用户本渠道会话代，旧卡、旧流、草稿及本地缓存不能回填。两者均不撤回已提交的订单，不清其他渠道与长期偏好 |

改动同时触及 `agent/assistant_harness.go`、`task_service.go`、`web.go`、`store/agent_task.go`、`kernel/model_capability_check.go`、`api/handler_ai_model.go`、Web API 解析、`copilotStream`、`useCopilotChat`、`agentChatStorage` 和 Telegram 文本。角色与原有预算不变。保留内部 Harness 工具协议、日志审计及重复调用控制，禁止把原始工具载荷写入用户可查事件行或发给 UI。

- 先在工具回调、提案构造和错误出口剥离敏感内容。`toolGetBackendLogs` 移除 `log_file` 宿主路径输出与按 `traderCfg.Name` 子串捞日志的逻辑，改按结构化 `user_id + trader_id` 归属返回脱敏业务摘要（剥离上游模型响应原文），无归属证据就报告无法核实。模型只能接收完成其任务的必要参数，不见原始错误、凭证、确认凭据或其他用户信息。SSE、压缩快照、存储、日志、终态及本地持久化均测试跨分片敏感串，不把账户摘要的内部扫描豁免扩展到输入与正文。
- 修订中英系统提示、工具说明、硬编码失败原因及预算收口话术。最近八张卡按当前用户、渠道、会话和更新时间提供可读的真实结果，先脱敏、截断、复扫。失败时占用、当前占用、同账户一对待办分开。用户问原因，回答可证事实和解释所需的规则。问办法再给选项，详细分析保留条件与证据，风险照实说。卡片不与相邻正文复读。历史自由正文不翻译，不把新规则套成固定句数。切语言只重绘系统内容，保留流式原文、警告和卡片状态。模型自由输出用样例评审，不能靠提示词承担安全校验。
- `agentChatStorage` 在 `userId` 缺失时拒绝读写（不再回退 `'guest'` 键），退出登录时同步清空内存草稿、消息与焦点，彻底隔绝跨账号残留。

### D4 原卡授权、幂等与事务

同一用户跨渠道也不共享卡。使用 `action_proposals` 的 `id`、`user_id`、`channel`、`session_generation`、`task_id`、`object_version`、`affected_set`、`args_json`、`parameter_digest`、`expires_at` 和 `result`，校验服务端所见参数。提案从工具回调上下文获取显式必填的 `(task_id, session_generation)`（移除 `agent/proposal_store.go` 中 `if generation == 0` 的回落分支，且 `manual_trade.go` 同步透传任务绑定），保证 `session_generation = 0` 是有效首代而非缺失哨兵，绝不在回调到达时改挂当前代。

**Web。** `POST /agent/proposals/:id/confirm` 要求明确 `option`，独立复制在未锁定目标时还需 `target_trader_id`，必须属于原卡候选且当前可见。`POST /agent/proposals/:id/cancel` 不接受选项和目标。两者均要求原卡 `session_version`（存在性感知解码，区分缺失/`null` 与合法值 `0`），`lang` 只控制呈现。禁止信任客户端自填状态和对象、未知或冲突选项。旧页面缺会话版本不能操作新卡。独立确认指令（如“确认”“confirm”“prop_...”，按精确独立指令语法与正常业务问句如“帮我确认一下 ETH 止损在不在”区分）统一由 Go `TaskService.Create` 拦截返回 `400 PROPOSAL_TARGET_REQUIRED`，Web 收到后复用 `GET /api/agent/session` 展示当前待办，不在前端重复维护双语关键字解析器。彻底删除 `agent/proposal_text.go` 及全部旧编号解析、文字授权与旧测试。

**Telegram。** 扩展 `telegram/bot.go` 消息封装传入 `(chatID, chatType, senderID, replyToMsgID, replyToSenderID, isForwarded)`。权限校验（`chatID`、`bound_sender_id`、私聊规则）必须早于 `/lang`、`/help` 与 `awaitingLang`（且 `awaitingLang` 按 `(chatID, senderID)` 隔离）；同时将 `CallbackQuery` 与原卡回复的确定性授权路由提升到 `rc.llmFactory` 模型检查和 `⏳` 占位发送之前，确保无模型时仍可确认/取消有效原卡。
- 绑定与解绑：`TelegramConfig` 新增可空 `bound_sender_id`，`Unbind()` 同步清空 `chat_id`、`username`、`bound_sender_id` 与 `bound_at`；`/start <token>` 绑定统一采用短时效一次性 Web 签发绑定令牌（经 `POST /api/telegram/bind-token` 签发，私聊 `/start <token>` 消费，过期或 `Unbind()` 时立即失效），并由 `web/src/lib/api/telegram.ts` 与 `TelegramConfigModal.tsx` 同步展示，防止解绑后被陌生人抢绑。历史绑定补证唯一允许条件为 `BoundSenderID == nil && chat.Type == "private" && chatID > 0 && msg.From.ID == chatID`（严禁群聊、`CallbackQuery` 或可变 `@username` 补证；其余场景提示重新绑定）。
- 原卡关联与失败收口：原卡建立时将用户、聊天、绑定时刻和发送者快照写入提案 envelope；`sendProposalCard` 同步发送消息并条件更新可空 `telegram_message_id`。若 `bot.Send` 失败或 `telegram_message_id` 落库失败，立即移除已发消息的内联键盘（如已发）并将该提案转入 `failed`（`delivery_unconfirmed`），绝不留下幽灵 `pending` 卡污染待办或触发假互斥告警。
- 回调与原卡回复校验：事务内统一核验 `senderID == bound_sender_id && msgSenderID == botSelfID && msgID == row.TelegramMessageID`、绑定时刻、当前权限与具体选项。只凭消息号、用户昵称、转发文字、群聊身份、模型确认字段或提案编号均不成立。大额、共用与复制不得靠普通回复推定。Telegram 的 `draft_manual_trade` 与 `confirmExternalProposal` 统一复用 Web 的规范 `manualTradeSpec`（含 `position_side`、`lifecycle_id`、`revision`、`position_quantity` 与追踪止损字段）。

| 裁决点 | 持久化和可观察结果 |
| --- | --- |
| 身份与请求 | 无认证 401，非本人或跨渠道 404，不可披露对象不返回详情，权限拒绝 403，非法输入或选项 400。读取到期 410 PROPOSAL_EXPIRED，已取消、失效或执行中 409 PROPOSAL_ALREADY_RESOLVED，状态漂移 409 PROPOSAL_STALE。可见对象变化才允许另建新卡供复审，绝不把旧确认应用到新卡 |
| 统一锁序与待确认 | `Create`、`Confirm`/`ClaimExecuting`、`Cancel`、`ClearSession` 四条写路径全部按固定顺序加锁：先 `ensureProposalSessionRow` 并 `SELECT ... FROM agent_sessions FOR UPDATE`，再核验 `session.Generation`（`Create` 同时核验 `agent_tasks` 未终态、未清空、未取消），最后锁/改 `action_proposals`（`ClearSession` 在同一事务内执行 `InvalidateSession`）。`pending` 只能由一次决定转到 `cancelled`、`expired`、`superseded`、`executing` 或配置事务终态。取消竞争核对更新行数。外部价格/交易回读不长占数据库锁 |
| 配置 | 原 `Confirm` 事务中的保存点包住配置写。失败回滚写集并保存安全失败结果，整笔事务失败按数据库事实重查，不伪造终态。成功把 `confirmed`、操作号、结果与配置一起提交，提交后才刷新对应数据。共享策略保存与单人复制分别重验，绝不默认选择首位交易员 |
| 启停与手动交易（双渠道统一两阶段） | Web 与 Telegram 的启停及 `trade.execute` 全部统一走两阶段状态机：TX1（`ClaimExecuting`）在同锁下原子转 `pending -> executing`（手动交易同时在 TX1 内 `Prepare` 唯一 `ExecutionIntent` 并绑定稳定 `operation_id`）；事务外经唯一协调器复核仓位/权益与执行外部动作；TX2（`FinalizeExecuting`，使用 `context.WithoutCancel(ctx)` + 有界超时，避免客户端断连丢弃终态落库）提交 `confirmed` 或 `failed` 与真实意图阶段，不回到 `pending`。删除 Web 原有的 `Confirm` + 事后无保护 `ActionProposalStore.Update` 及已确认重入 `Dispatch` 路径。`store/action_proposal.go` 与 `telegram/agent/proposals.go` 统一将 `ProposalStatusFailed` 视为幂等终态（返回 `already_processed: true`，Web 为 HTTP 200），`executing` 期间并发确认/取消返回 `409 PROPOSAL_ALREADY_RESOLVED`。进程中断或重启读回时，按 `operation_id` 联查 `execution_intents`（`prepared -> not_sent/failed`、`unknown -> pending_verification`），不自动重发。`ACCOUNT_BUSY` 首次返回 409 + 失败卡，后续幂等返回 200 + 同一失败卡 |
| 结果回读 | 跨连接读取 `proposal_id -> operation_id -> execution_intents` / 停止操作 / 配置版本；当 `status == executing` 或 `stage ∈ {prepared, pending_verification}` 时以实时意图为准覆盖陈旧快照，按权限白名单投影到原卡、会话与助手。裸 `PROPOSAL_EXECUTION_FAILED` 无卡时保留状态并锁住重复提交，重新核实。已提交委托与已成交分开。按 `refresh_scopes` 更新本人相关 SWR 与既有通知，错误、重连和重复帧不重复刷新写入或叠加同一警告 |

### D5 存储改动与可独立验证的入口

- **精确表结构变更**（不新增表、不用内存映射作权威）：
  - `action_proposals`：新增 `target_name`、可空 `telegram_message_id`；删除废弃展示列 `title`、`summary`、`data_reliability`、`lang`（Web 按当前界面语言、Telegram 按渠道语言从结构化字段实时渲染）。保留 `args_json`、参数摘要、版本、受影响集合、创建/过期时刻与脱敏结构化 `result`（含仅服务端可见的内部归属元数据如 `occupant_owner_user_id`）。
  - `telegram_configs`：新增可空 `bound_sender_id`（纳入正式注册迁移，并由 `Unbind()` 同步清空 `bound_sender_id` 与 `bound_at`）。
  - `agent_tasks.snapshot_json`：升级为 v2 结构化工具/提案快照（见 D3），压缩与迁移保持同源。
- 业务文本变为受限的业务值。例，换绑用 `exchange` 字段和可辨的前后名称显示，命中余额变化时一条警告；止盈调整显示原可证部分/有效价格、当前覆盖比例、先撤部分再全仓替换影响与新价，不用“无”替代未采集值。共用修改与复制分别展示受影响对象。各入口按操作和参数去重，不能跨目标、严重程度或未决阶段合并。未知动作/枚举给安全通称并禁止不明写入。
- 下面各组均要有独立夹具、触发、读回与反例。入口是拟扩充的测试落点，非当前验证结论。除交易所、模型和 Telegram 传输可用可计数替身，鉴权、服务路由、存储、并发、序列化与门禁必须走真实路径。模拟截图与真实后端浏览器证据分开。记录测试名、语言/视口、初始数据、请求和回执、脱敏关联键、外发次数、第二连接的实际终态、失败与跳过，不把总数当覆盖。

| 验证组与需求 | 入口与复验方法 | 反例和禁止结果 |
| --- | --- | --- |
| V1 U1–U7，Q1/3–7/11a/12/17/18/20 | AppRoutes、HeaderBar、FlowLanding、Auth、FAQ、SettingsPage、StrategyStudioPage、WorkspacePage 测试与原生浏览器。中英 × 访客/登录 × 390、1023、1024、1506 像素（含 1506×1580 基准与 125%–200% 缩放），配独立未初始化夹具测 `/setup` 与 `/register`，以及 Q6 改版前后同数据截图对比 | 禁注册仍有诱导、配置失败不可重试、未授权可见私有数据、旧路由跳转、策略页切语言丢失脏编辑或改写 `config.language`、设置无法直达声明、少一个账户或重复净值均失败 |
| V2 P1–P7，Q11b/c、13、21 | GET 摘要、状态、仓位和交接上下文，POST 交接/管理/平仓并回读持仓管理期间、保护单和账户授权。扩展 `TestPositionProtectionCoverageAndWrongSideMatrix`、`TestAddProtectionStaysPendingWhenTheReadBackFails` 与守护时效测试 | 交替返回 ETH 多空、旧仓重开、0.64/1.285 保留部分触发价与先撤后换、无仓有未决或快照未知、超 `2 * check_interval` 守护转 `unknown`、旧守护实例迟到回报被忽略。无证据不得写，启动与接管分开计数，读失败不平仓 |
| V3 N3–N7、S1–S3，Q8/9/14/19/21 | WorkspaceCopilotPanel、useCopilotChat、copilotStream、`agentChatStorage` 和 `TestAgentTaskSSESubscriptionSemantics`。真实 `POST` 任务 → 真实 `ExecuteHarnessAssistantTool` 回调（含 `OK: true` + `{"error": "..."}` 业务拒绝）→ SSE 中断/重复/乱序 → JSON 补齐 → v2 压缩快照 → `GET` 会话。跨断点、缩放、IME、切语言、无模型、换人、`409 POSITION_REF_STALE`、退出登录、关闭再开 | 两次调用一次业务拒绝，重放后仍为两次且 `state == failed`（实时与压缩后一致）。未确认不变成功，无 `autoSend`、无 `guest` 残留，无权限事件、草稿丢失或点击预填即发请求均失败 |
| V4 S4–S6、M1/M2 及强度原场景，Q2/10/12/14/22/25 | 三模型协议受控上游检查请求参数及次数；成对负例（`reasoning_effort = "max"` 时返回提及 `max_tokens`/`context_length` 的 400 vs 真实强度拒绝 400）；强制模型能力变更保存失败；同一人两账户、两用户同名、占用已结束、`occupant_owner_user_id` 复核、跨分片凭证与 `toolGetBackendLogs` 归属核验 | 给出“为什么”与“怎么办”成对样本；`max_tokens` 400 不误报强度不支持；模型配置、工具、回放、缓存与 Telegram 均零上游原文/宿主路径/按名称子串串户/降级重试 |
| V5 C1–C10、A9 与账户原场景，Q10/14–16/21–23 | `TestAgentProposalEndpoints_*`、`TestConfirmTraderStartAccountBusyReturnsFailedCard`、`TestActionProposalCancelConfirmRaceHasOneResult`、`TestUHTA24AC09TimeoutVerifiesOrdersAndPositionsWithoutBlindResend`、`TestBotLoopEndToEndEvidenceDouble`。真实会话/事件→确认或取消→另连接查提案、配置、运行、委托、意图与刷新。含 TX1 后发单前崩溃、发单中取消 HTTP `ctx`、`session_generation = 0` 迟到回调、Postgres 并发锁序、Telegram `/lang` 未授权拦截与发卡失败落 `failed` | 同账户争用、跨渠道或用户、旧代、原卡引用错误、重启、解绑抢绑、5→12 被 7 抢先、五分钟边界、普通/大额（1000 权益测 249/250/1001）、停止撤单未决、两渠道 `failed` 幂等返回 200/`already_processed`、非开仓动作禁用首个同币种推断。崩溃与断连不留假 `confirmed`、不补发第二单 |
| V6 C11–C13、S1，Q16/23/24 | 扩充 `TestDualDBMigrationChecklistSQLite/Postgres`，在隔离文件与专用 PostgreSQL 库中写入两用户、两渠道、全部提案状态（含 `executing`）、已压缩与未压缩快照、乱序流、旧页面、消息回复和 `telegram_configs`。用双 Postgres 连接屏障同步确认与迁移竞争，并注入迁移后迟到 Harness 回调、并发双启动迁移、中断与回退水印核对 | 对比行数、外键、权限、原期限、执行参数、实际订单、快照游标、原文和新卡。重跑不废新卡，失败无部分提交，迁移外发次数为零，迟到 Harness 回调被门禁拦截，数据库读回与 UI 一致 |

## Risks / Trade-offs

- 消息带错对象 → 名称限展示，授权绑定原提案及本人所见版本。模型生成的执行参数不能覆盖服务端持仓身份；无法核实的交易不进入确认。
- 状态过度简化 → 永不把“已确认”直接译为“已成交”。区分空值、零、未知和禁止操作。权限或数据源失效时信息更少，但不猜测。
- API 替换与旧流重放 → 原传播序号、快照位置与计费语义不变。界面和后端采用单一格式，切换窗口允许暂停新的助手写入，不停交易员、不扩大执行权限。已有任务不得因换版重新计费。
- 历史展示与原始审计有冲突 → 原始执行证据保留在访问受限的业务记录或升级前受控备份。历史缺证显示未记录，不按现名补写。已送达 Telegram 文本不能通过改库撤回。
- 同一基线存在单独归档 → 交付前对比届时主规格与本次修改的同名 Requirement 和场景。保留旧归档新增要求及两次修复。冲突先修增量再复验，不以本提案覆盖其他变更。

## Migration Plan

1. 通过 `store/driver.go` 的现有迁移注册和 `schema_migrations` 标记，在 `action_proposal_v1` 及任务表就绪后执行一次。**所有公开 HTTP 路由（`api/server.go`，其中 `GET /api/health` 在缺失迁移时返回 `503` 就绪门禁）与全部 mTLS Harness 回调（`api/harness_internal.go`、`api/agent_routes.go` 的 `HandleTaskAccept`/`HandleCredentialIssue`/`HandleToolExecute`/`HandleEventReturn`）均挂接 `MissingMigrations() == nil` 门禁并返回 `503`**，避免迁移期间迟到回调写入旧格式。两种数据库先做受控一致副本和恢复验证，记录**升级前基线水位清单**（表行数、各关键表最大 `updated_at`、最新 `execution_intents`/`action_proposals` 标识、索引、会话、旧卡摘要、事件游标及版本）。不复制生产凭证到测试。冻结旧提案创建和授权写入，排空正在提交的事务，停旧 API 写者；保留原 Harness 任务与未决执行证据。禁止旧 API 与新字段共写。
2. 迁移事务内先获取跨进程数据库锁（PostgreSQL 用 `pg_advisory_xact_lock`，SQLite 用 `BEGIN IMMEDIATE`），在锁内与事务内复查 `migrationApplied(tx, id)`，彻底杜绝并发双启动竞态。在同一事务中完成：(a) 为 `telegram_configs` 添加可空 `bound_sender_id`；(b) 给所有旧 `pending` 提案写 `superseded`，保留 `executing` 与终态及原关联，不调用普通 stale 自动重建；(c) 重建 `target_name`、可空 `telegram_message_id` 及结构化 `diff`/`warnings`/`options`/`result`，以原记录为准，删除 `title`、`summary`、`data_reliability`、`lang` 废弃列。SQLite 在 `PRAGMA foreign_keys = ON` 约束下按显式列删除或受控建新表/拷数据/核对 `PRAGMA foreign_key_check`/替换索引步骤执行；PostgreSQL 以事务 DDL 和行锁复核。兼顾新装无旧列、空表、失败重试；原执行内容损坏或无法无损保全则中止回滚。
3. 同事务规范化现有助手事件与 `AgentTaskSnapshot` v2 压缩快照。提案事件以原标识查权威状态，缺失引用只能只读；已压缩旧任务无原始事件时按 D3 确定性映射转换；处理工具结果、安全原因、会话恢复和近期卡。保留正文、计费、任务 ID、序号、来源去重、时间及保留期，重算变化后的字节数。不得重发事件或回填已清空的代。数据库、外键约束和 `schema_migrations` 标记一致才提交。迁移失败回滚并停止新写入。
4. 同窗部署匹配的 Web 与 API，旧客户端提示刷新。浏览器按用户一次性转换可证明归属的草稿和历史正文，丢弃旧派生工具及按钮状态，经会话与快照重建，拒绝读写 `'guest'` 或共享旧键，不清长期偏好。旧页不得污染新缓存。旧消息号、旧选项或旧会话均不得授权。核验原任务延续、意图、守护与原订单，对不同渠道新建测试卡并重启确认原期限不变。
5. 失败恢复先隔离写者。事务未提交回滚原结构，恢复服务前阻断旧待确认卡。**保留既有 `store.CheckRollbackSafety` 供原策略恢复调用方使用，本次升级回退不复用该函数，而是新增 `CaptureUpgradeWatermark` / `VerifyUpgradeWatermark`** 对照步骤 1 记录的**升级前基线水位清单**核验备份后是否存在新增写入、新执行意图、已切换授权或交易所变化；有任意新写、新授权或不可证明时只向前修复，禁止覆盖或降版。仅在隔离副本且水位零差异、旧授权已封禁、恢复演练与核验通过时允许恢复备份。代码切回须同版本数据库和界面配套，不恢复过时按钮，不把回滚当作撤单。
