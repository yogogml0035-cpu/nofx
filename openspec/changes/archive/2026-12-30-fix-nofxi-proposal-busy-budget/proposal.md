# Proposal

需求来源（用户原话要点，2026-12-30）：“为什么在右侧的工作台运行直接就报错了，然后我回复报错了，直接任务失败，这是一个非常明显的 bug 啊，帮我修复，就直接在开发分支上 `/Users/hsikey/Trading/nofx-wt/feat-2026_1226_unified-harness-trader-attribution` 进行修复，修复没什么问题就直接合入测试分支，并也同步合入 main 分支，直接判断开发完成并清空对应的分支树和对应的资源，请从第一性原理出发，找到最本质的问题，先拆解目标、约束和底层假设再进行修复，完成后，请开启一轮对抗式审查，主动寻找漏洞、边界条件、反例和隐藏风险，并修正。”用户同时显式调用 `$pstack:tdd`。

现场证据：2026-12-30 13:21–13:22 主栈（`origin/main` `5478d16f`）任务 `809327fa-8caf-4036-95bd-ff738d07f619`（“帮我启动两个交易员”）与 `7e7ae909-31a3-450e-9720-737df063d25d`（“为啥报错了”）。源 feature 提交 `3b5192c7` 已全部包含在 `origin/main` 中（远端同名分支已删除）；本次在同一 feature 分支/worktree 上返修。

## Why

1. 同账户两名交易员的启动卡没有任何互斥提示，看起来像都能启动；第二张确认时因账户独占保护（`ACCOUNT_BUSY`）失败并已在数据库落 `failed`，但接口返回 500 且不附带失败卡，前端仍显示“待确认”和可点击确认/取消按钮及有效期，错误文本暴露内部 trader ID（跨用户场景 `AccountBusyError.Error()` 还会拼出 `held by trader <对方ID>`）。用户现场 localStorage 里的假 `pending` 卡刷新后也不会与服务端收敛，流式状态合回消息时还会把已失败卡覆盖回 `pending`。
2. 确认卡执行结果从不进入对话历史或模型上下文，也没有查询提案结果的工具；用户追问“为啥报错了”时模型只看到上一轮“卡片已发出、尚未生效”的话，盲查 12 个工具（其中多次查日志均找不到卡失败原因）后撞上 `MaxToolCalls=12`，`RunTask` 丢弃全部已获证据直接报 `TaskFailed / budget_exhausted`（实测累计 token 已达 120504/96000），正文与 `snapshot.text` 为空。旧进程内循环的“预算耗尽后无工具收口”规则在迁移到 Harness `RunTask` 时丢失。

## What Changes

- 启动卡互斥预警（保留建卡选择权，不硬拦建卡、不自动停占用方）：`proposeTraderStart` 检测到本进程存活账户占用者或同会话同渠道同代其他交易员的待确认启动卡时，仍在确认期由 `AcquireExecutionIfFlat` 原子裁决，但在卡片 `Summary`、`Warnings` 与工具结果中写入明确的“同一账户只能一名交易员运行/互斥”提示（同用户给占用者或另一卡交易员名称，跨用户只给通用占用提示、零名称零 ID）。这避免硬拦建卡导致用户改主意时被 5 分钟未过期卡锁死，也保持既有 `TestWaveC_StartRoutesThroughAcquireExecutionIfFlat` 契约。
- 启动确认失败的终态、错误与幂等契约：`AcquireExecutionIfFlat` 返回的 `*manager.ExecutionError` 保留 `code` 与已按同用户过滤的 `Occupant.TraderID`（绝不把 `execErr.Error()` 原文写入结果）；在 `FinalizeExecuting` 之前构造成带本地化友好文案和稳定 HTTP 状态/错误码的 `proposalRuntimeFailure`，失败原因以 `Payload["error"]` 落库并标记 `error_user_safe: true`、`error_code`，同时填充 `RefreshScopes`（`FinalizeExecuting` 与 `store.Confirm` 失败分支均保留 `RefreshScopes`）。`finalizeErr` 优先于执行错误返回，落库失败不谎称 `failed`。
- 预期领域拒绝映射对应 HTTP 状态与稳定 code：`ACCOUNT_BUSY` 返回 HTTP 409；`HANDOVER_REQUIRED` 409、`ACCOUNT_IDENTITY_*` 400、`ACCOUNT_*_UNAVAILABLE` 503 等，均附 `status: "failed"` 的 wire `proposal`（含 `error_message`）。同账户有持仓且本进程有存活同用户占用者时优先识别为占用冲突并说明占用者与持仓交接原因。
- 幂等与已落 `failed` 卡的重复确认：对已 `failed` 卡重复确认返回 HTTP 200 幂等结果（`status: "failed"`、`already_processed: true`、原友好失败原因 `message`），不再次执行副作用（交易卡也不重新 dispatch）。纯 DB `Confirm` 落 `failed` 的执行错误同样附带权威 `failed` 卡。
- 会话接口增加对账数据：`GET /api/agent/session` 新增当前用户当前渠道当前会话代最近 20 条确认卡（按 `updated_at DESC, created_at DESC`）`recent_proposals`（含清洗后 `error_message`，空时返回 `[]`）。
- 前端卡片终态一致：`readAgentError` 解析任意错误响应中合法的 `proposal`，`parseActionProposal` 解析可选 `error_message`；确认收到 `proposal.status === 'failed'` 或 `ACCOUNT_BUSY`（或 `status === 'failed'` 的成功幂等响应）时本地卡切为 `failed` 并展示原因、触发范围刷新；裸 `PROPOSAL_EXECUTION_FAILED` 无权威 `failed` 提案时不伪造 `failed`。
- 前端会话与流式合并防僵尸卡：会话 hydrate 无条件按 `pending_proposals` + `recent_proposals` 对账本地卡（服务端已知状态以服务端为准；本地 `pending` 不在服务端待确认列表中的卡保守标记 `alreadyResolved` 不可点击而不猜终态）；`upsertProposal` 与 `applyTaskStreamStateToMessages` 禁止用旧 `status: 'pending'` 数据把本地非 `pending` 卡降级回 `pending`。
- 助手上下文注入本会话确认卡真实结果：`BuildAssistantAcceptRequest` 按 `task.UserID`、`task.Channel`、`task.SessionGeneration` 查询最近 8 条提案（`updated_at DESC`），输出 `[status] title` 及清洗后的失败原因/状态说明；每条先经 `harness.ScanCredentials(...).Redacted` 脱敏再按 rune 截断（标题 ≤120 rune、原因 ≤240 rune），绝不拼接 `AccountKey`、`ParameterDigest` 或原始 `result` JSON。
- Web NOFXi 的 `RoleAssistant` 预算耗尽无工具收口（Telegram 保持既有 `maxIterations=10` 模型调用硬上限，不追加收口模型调用，满足 `TestMaxIterations` 契约；Harness 由 `NewAssistantTaskRunner` 对 `input.Channel == "telegram"` 设置 `TaskRunConfig.DisableBudgetWrapUp: true`）：当 `RunStep` 或 `ExecuteTool` 因工具次数、轮数或累计 token 预算耗尽（非 wall timeout），且未过 `task.Deadline` 与 `CreatedAt + WallTimeout` 时停止继续执行工具；工具循环内中断时从失败索引 `idx`（含）起补齐剩余占位 `tool` 消息（只进模型 `messages`，不写伪 `tool_result` 事件、不重复已执行部分），保证每个 `tool_call_id` 恰有一个配对 `tool` 消息。
- 收口模型请求硬约束：用 `StepNonStream`、`Tools: nil`、`ToolChoice: ""` 发起恰好一次上游模型调用（`StepRequest` 非导出 `skipModelBudget: true` 跳过入口 `CheckModelStep` 且强制 `canRetry = false` 禁用自动重试），超时取 `min(60s, 剩余 wall, 剩余 deadline)`，不执行收口返回的任何 `ToolCalls`。
- 收口提交与栅栏：收口 `RunStep` 返回后必须先 `settleAfterStep`（按 `ferr != nil || settled` 处理）过取消/清空/deadline 栅栏；成功后非 Replay 时调用 `emitUsage` 并将最终正文作为单条 `delta` 事件放进 `before` 与 `terminal.content` 同事务提交，保证可见 `delta`（无前序正文增量时）、`snapshot.text`、终态 `content` 与后续 `chatHistory` 一致且不重复。
- 收口错误分类：收口遇到 `CredentialDetectedError`、`ErrAcceptanceUnknown`、`ErrActionNotExecutable` 时分别保持 `credential_detected`（`failed`）、`acceptance_unknown`（`interrupted`）或对应栅栏终态，绝不吞成 `completed`；普通模型/网络错误、空正文、截断或仍带 `ToolCalls` 时经栅栏复检后以 `completed` 交付诚实本地化兜底文本（同样单条 `delta` 交付）。wall timeout 预算耗尽不做模型收口，保持失败。`RoleTrader` 与 `RoleGrid` 预算失败语义完全不变。
- Claude 多 system 消息合并修复：`mcp/provider/claude.go` 当前对每个 `role=="system"` 覆盖赋值 `systemPrompt`，导致 NOFXi 已有的多条 system 提示词只剩最后一条；改为收集全部 system 段用 `"\n\n"` 连接，防止新增提案上下文与收口指令挤掉主安全提示词（同时修复既有 Claude 主提示丢失缺陷）。

不在范围内：

- 不自动停止/抢占账户占用者，不把停止+启动合并成一张卡，不改变账户独占锁与 epoch 授权算法；不把占用检查塞进 `prevalidateTraderStart` 导致确认前失败仍留 `pending`。
- 不修改 `RoleAssistantBudget` 数值（12/12/96000/10m）与 `AssistantBudgetPolicy`；不改变 `RoleTrader` / `RoleGrid` 预算与工具失败语义。
- 不处理日志中顺带观察到的交易员自主决策协议问题（`gpt-6.2-sol` 在 `/v1/chat/completions` 携带 `reasoning_effort` 与 function tools 返回 400，以及 `harness: task not found`），另在交付报告中提示用户。
- 不补勾历史 `unified-harness-trader-attribution` 的 0/21 OpenSpec 任务或私有 35 票未核 AC，不提前关闭私有工单。

## Capabilities

### New Capabilities

以下 capability 目录与尚未归档的在途变更 `unified-harness-trader-attribution` 同名对齐；两份 delta 的 `## Purpose` 与在途对应规格逐字一致，仅使用 `ADDED Requirements` 且 Requirement 名与在途全部不重名，因此任意归档先后顺序都不会丢失或窄化主规格 `Purpose`，也不会产生 ADDED 重名冲突。

- `account-execution-authority`: 补充 NOFXi 启动卡同账户互斥预警、确认失败终态与 HTTP/幂等契约。
- `assistant-task-streaming`: 补充确认卡结果对模型与前端的状态一致性（含刷新/流式合并收敛），以及 `RoleAssistant` 预算耗尽的安全无工具收口。

### Modified Capabilities

无（不修改 `openspec/specs/` 现有三条 capability 的既有 Requirement）。

## Impact

- 影响面：Go 后端（`manager`、`store`、`agent`、`harness`、`mcp/provider`）与 `web` 前端（`lib/api/agent`、`types`、`useCopilotChat`、`copilotStream` 及对应测试），无数据库表结构迁移，无新增环境变量或依赖。
- 接口变化：`POST /api/agent/proposals/:id/confirm` 运行时领域失败返回对应状态码与 `code`（`ACCOUNT_BUSY` 为 409）并附 `proposal`（`status: "failed"`、`error_message`）；对已 `failed` 卡重复确认改为 HTTP 200 原失败结果（幂等）。`GET /api/agent/session` 新增 `recent_proposals`（`[]` 非 null），`pending_proposals` 保持兼容。
- 模型与上游：助手 `Messages` 增加一条有界提案状态 system 上下文；`RoleAssistant` 预算耗尽时增加至多一次无工具非流式上游请求；Claude 协议多条 system 消息改为合并而非互相覆盖。
- 授权与交付：用户本轮已明确授权在指定 feature worktree 修复、合入测试分支（`dev-offline` 本地集成与 1188 重建）及正式合入 `main` 并清理对应分支/worktree/资源；不创建任何 GitHub PR/MR。`dev-offline` 远端推送按项目约定保留给用户操作。
