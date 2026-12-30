# Tasks

全部待实施。按同一 feature 内的依赖顺序分层提交，统一送测。每项连同自身测试、调用方、翻译、夹具与文档交付。第 2 组为不可拆分的格式切换提交层（组内按 2.1–2.9 顺序实现，连同最小可用 Web 消费端切换一起合入同一可编译层，确保每层 `npm --prefix web run build` 绿灯且零双格式兼容）。验证组见 [设计](design.md) D5。Go 命令可用项目 `./scripts/go` 等价执行，数据库与外部依赖须隔离。中间层不得单独部署。

## 1. 组件基础和规则

- [ ] 1.1 接入官方 shadcn CLI、配置 `web/components.json`（显式 `"utils": "@/lib/cn"`）、补齐 `tsconfig.json`/`vite.config.ts`/`vitest.config.ts`（`mergeConfig`）统一 `@/` 别名、固定单一 Tailwind v4 管线与 `tw-animate-css`（按需）及语义色，迁出品牌基线，补齐依赖锁定与团队使用说明。用 `npm --prefix web ci`、`npm --prefix web run build` 和 `npm --prefix web run test -- src/components/ui` 核对 U1–U2 的渲染与焦点。
- [ ] 1.2 用同一套表单、弹层、选择器、按钮、提示和表格承接已有控件，在替换 `web/src/components/ui/select.tsx`（`NofxSelect`）的同一提交内同步迁移全部调用方与 `select.test.tsx`，保留可搜索选择器的输入过滤、普通选择器的键盘语义、命名、加载、错误与禁用状态。用 `npm --prefix web run build`、`npm --prefix web run test -- src/components/ui src/components/common` 及 V1 中英文键盘、触屏用例验证。

## 2. 业务事实、确认与升级（格式切换层）

- [ ] 2.1 补齐 `TraderManager` 单交易员守护遥测（含 `instance_generation`、`last_checked_at_ms`、`check_interval` 与超 2 周期转 `unknown`）、停机零 REST 静默断言、Gate 已观测部分保护价与两侧覆盖数量、跳过部分单 `amendProtection` 与业务原因，更新状态、摘要、持仓、交接与只读工具投影和 `/status`、`/positions` 完整 `trader_id` 校验。用 `go test -count=1 ./trader/... ./manager ./api ./agent` 验证 V2 P1–P5、未知不报安全、守护时效与摘要零实时请求。
- [ ] 2.2 完成模型及助手的安全错误映射（含 `reasoning_effort` 精确白名单分类、`max_tokens`/`context_length` 负例、`kernel/model_capability_check.go` 与 `api/handler_ai_model.go` 受限停机业务码及清理 `web/src/lib/modelConfigErrors.ts` 原始错误拼接）、同账户占用冻结归属复核（`occupant_owner_user_id`）、`toolGetBackendLogs` 去宿主路径与去名称子串匹配、双语回答样例、诊断约定、系统提示词和模型错误取代说明。用 `go test -count=1 ./mcp/... ./kernel/... ./agent ./api ./harness/...` 验证 V4、A9、S4–S6、M1–M2 和原协议场景，核对上游调用次数及无泄漏。
- [ ] 2.3 在现有任务回调、提案建卡器、Go 与 Web 类型及最小消费端（`web/src/lib/api/agent.ts`、`ActionProposalCard.tsx` 基础渲染）中实现 D3 的结构化差异、业务值、风险、选项与全状态白名单结果投影（剥离 `account_key` 和原始错误）。覆盖两个渠道、同名对象、共享分支和影响范围，更新夹具和接口示例。用 `go test ./agent ./telegram/... ./api`、`npm --prefix web run build` 与 `npm --prefix web run test -- src/lib/api/agent.test.ts ActionProposalCard` 核对 V5 C1–C3、A9 和全部原账户场景。
- [ ] 2.4 实现 D2 的存在性感知 `position_ref` 校验（含 `409 POSITION_REF_STALE`）、任务幂等、全部非开仓手动交易动作禁用 `findOpenPositionForSymbol`（覆盖 Web 与 Telegram，含追踪止损与 `update_stop_loss` 补全 `Principal`/`MaxLossPercent`），更新部分止盈调整价格与先撤部分再全仓替换披露，保留大额复核和保护门禁。用 `go test -count=1 ./api ./agent ./trader/gate ./telegram/...` 覆盖 V2、V5 的双方向、同量重开、249/250/1001、旧版次及模拟出站次数。
- [ ] 2.5 统一 `Create`/`Confirm`/`ClaimExecuting`/`Cancel`/`ClearSession` 的 `(agent_sessions -> action_proposals)` 锁序（`InvalidateSession` 并入 `ClearSession` 事务），移除 `if generation == 0` 哨兵回落并从回调上下文显式绑定 `(task_id, session_generation)`；将 Web 与 Telegram `trade.execute` 统一迁至 `ClaimExecuting` + `ExecutionIntent` + `FinalizeExecuting`（`context.WithoutCancel`），读回联查实时意图并移除无保护 `ActionProposalStore.Update` 与重入派发；支持 `ProposalStatusFailed` 幂等返回；仅在 Go `TaskService.Create` 拦截独立确认指令返回 `400 PROPOSAL_TARGET_REQUIRED`，彻底删除 `agent/proposal_text.go`。用 `go test -race -count=1 ./store ./api ./agent` 验证 V5 C4、C6–C10、崩溃与断连恢复、会话清空及幂等回读。
- [ ] 2.6 扩展 `telegram/bot.go` 消息封装，将权限校验前置到 `/lang`、`/help` 与 `awaitingLang` 之前，将回调与原卡回复路由前置到模型检查和 `⏳` 之前；实现 `bound_sender_id` 私聊唯一补证条件、`Unbind()` 清空 `bound_sender_id`/`bound_at` 与防抢绑门禁、发卡失败立即落 `failed`（`delivery_unconfirmed`）、Telegram 复用规范 `manualTradeSpec` 与 `ProposalStatusFailed` 幂等，更新渠道帮助与结果映射。用 `go test -race -count=1 ./telegram/... ./store ./agent` 覆盖 V5 C4–C10 的原卡回复与按钮竞态、未授权 `/lang`、转发拒绝和跨用户隔离。
- [ ] 2.7 统一工具结果（含真实回调传输 `OK: true` + 业务错误 JSON 映射为 `failed`）、`ReturnEvent` 剥离原始 `args`/`result`、`AgentTaskSnapshot` v2 结构与已压缩快照确定性回退、SSE、会话、失败卡及最小前端流式消费端（`ToolTraceBar.tsx`、`copilotStream.ts`、`useCopilotChat.ts`）解析，更新压缩、回放、权限与测试夹具。用 `go test -race ./api ./store ./agent ./harness/...`、`npm --prefix web run build` 和 `npm --prefix web run test -- copilotStream useCopilotChat` 验证 V3 S1–S3 与已存在的恢复、失败和预算场景。
- [ ] 2.8 用同一注册迁移完成跨进程锁（`pg_advisory_xact_lock` / `BEGIN IMMEDIATE` + 事务内复查）、公开 HTTP 与 mTLS Harness 回调 `MissingMigrations() == nil` 门禁、`telegram_configs.bound_sender_id`、两渠道旧 `pending` 作废、历史保全、v2 事件快照转换与 `title`/`summary`/`data_reliability`/`lang` 列删除（SQLite 含 `PRAGMA foreign_key_check`），同步清理两端旧读写。用升级前基线水位清单替代 `store.CheckRollbackSafety` 写明部署窗口、回退条件与演练步骤。按 V6 C11–C13，配置专用 `NOFX_TEST_PG_*` 后运行 `go test -json -count=1 ./store ./api ./agent ./telegram/...`，核实两库用例命中（含 Postgres 屏障竞争与迟到 Harness 回调）且迁移用例零跳过。
- [ ] 2.9 完成客户端会话、旧页、草稿和缓存隔离（`agentChatStorage` 无 `userId` 时拒绝读写且移除 `'guest'` 回退，退出登录同步清空内存状态），更新切换说明。用 `npm --prefix web run build`、`npm --prefix web run test -- agentChatStorage useCopilotChat agent.test` 和 `go test ./api ./store` 核对 V3/V6 旧事件、旧页、失败恢复及切换后新卡原期限。

## 3. 工作台与 NOFXi

- [ ] 3.1 实现双层顶栏、可调悬浮分栏与窄屏抽屉，保留输入、选模、偏好和任务，去掉多余常驻元素。用 `npm --prefix web run test -- WorkspacePage WorkspaceCopilotPanel ChatInput`、V3 的 1023/1024、125%–200% 缩放和手机键盘验证 N3–N5。
- [ ] 3.2 完成逐仓预填、草稿冲突处理、`409 POSITION_REF_STALE` 保留草稿并提示重绑/清除目标，彻底移除 `AskNofxiPayload.autoSend` 并补负例测试。用 `npm --prefix web run test -- WorkspacePositionsTab WorkspaceTraderView useCopilotChat` 验证 N6–N7、P4，以及换人、决策预填、解除焦点和无模型无请求。
- [ ] 3.3 用 shadcn 组件完成工具折叠行、回答、可读确认卡、错误详情、倒计时及结果回查的视觉与交互收敛。用 `npm --prefix web run test -- ActionProposalCard WorkspaceCopilotPanel copilotStream useCopilotChat` 对照 V3–V5，验证状态、语言、失败防重与原卡刷新。
- [ ] 3.4 迁移总览、图表、交易员、持仓、决策、历史、交接、冲突与停止视图，保护异常精确到侧并保留部分止盈价，移除误导入口。用 `npm --prefix web run test -- src/components/workspace src/components/trader src/components/charts` 和 V1/V2 核对 U6、P1–P7、C10 与持仓管理读回。

## 4. 其余页面与删除

- [ ] 4.1 迁移配置、设置各标签、账户与凭证表单，覆盖保存失败与强制模型能力受限告警（无原始错误拼接）、停机影响、密钥不回显、Telegram 绑定及设置页直达 `/faq` “关于与声明”。用 `npm --prefix web run test -- SettingsPage src/components/trader`、`go test ./api` 验证 U1–U3、U7、M1。
- [ ] 4.2 迁移策略编辑、参考、导入、只读模板、共享保存和待生效展示，确保干净与已修改状态下切换界面语言均保留脏标志、已编辑字段及未改动的 `config.language`。用 `npm --prefix web run test -- StrategyStudioPage src/components/strategy`、`go test ./api ./store` 验证 U3、C1、C8 的双语和版本冲突。
- [ ] 4.3 迁移首页、帮助与声明、认证、初始化、恢复和 404，落实已初始化时 `FlowLanding`/`LoginRequiredOverlay` 隐藏注册入口及 `useSystemConfig` 失败可重试；清理旧哈希、路径、名称和前缀匹配，更新 `web/scripts/shots/capture.mjs` 路由断言与负例并新增未初始化夹具覆盖 `/setup` 与 `/register`。用 `npm --prefix web run test -- src/router src/components/auth src/components/landing FAQPage PageNotFound`、`go test ./api` 验证 U4–U7，检查署名及链接。
- [ ] 4.4 核对 D1、D3、D4 的旧实现、术语、指引、接口文档、测试、脚本、样式、图标与依赖。删除无调用项、`agent/proposal_text.go`、`AskNofxiPayload.autoSend` 和历史分支，保留运行所需的内部字段及负例。用 `npm --prefix web run build`、`make test` 和逐项引用检索，证明 V1–V6 没有旧语义回流。

## 5. 同一候选的跨层验收

- [ ] 5.1 在隔离环境贯穿 V1–V6。运行 `go test -race -count=1 ./agent ./api ./manager ./store ./telegram/... ./trader/...`，核对双库、并发锁序与屏障竞争、权限、订阅重建、崩溃/断连恢复、原操作终态与零多余出站。核实命中和未测项，外部替身不能代替实盘结论。
- [ ] 5.2 按 V1 多视口矩阵（`--viewport 390x844`、`1023x900`、`1024x900`、`1506x1580`）与 125%–200% 缩放运行 `npm --prefix web run shots -- --base-url "$ISOLATED_WEB_URL" --out "$EVIDENCE_DIR" --lang zh --mock scripts/shots/fixtures --email "$FIXTURE_EMAIL" --password "$FIXTURE_PASSWORD"`（英文与未初始化 `/setup`、`/register` 夹具另跑）；对照 Q6 改版前后同数据基线截图、独立真实后端浏览器回归、四处批注及原卡样例，核对 U1–U7、P1–P7、N3–N7、S1–S6 和 C1–C13。
- [ ] 5.3 在同一完整候选执行 `openspec validate unify-shadcn-ui-and-nofxi --strict`、`make test`、`npm --prefix web run build`、`make ci-local`。逐项回查 V1–V6 的正反例、日志、缺口和代码版本，区分模拟、自测、独立复验及待送测项目。
