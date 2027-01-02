# Design

## Context

跨环境归属拒绝（A2d）在最终授权时工作正常，问题在预检不一致与文案不含归属环境。独立审查核实了四处容易踩坑的代码事实：

1. `start-context` 除了普通启动按钮调用外，还被 `WorkspacePage` SWR 每 30 秒预取、持仓表 `WorkspacePositionsTab` 用于取 `lifecycleIndex`/`accountKey`（决定生命周期/限制徽标、补保护/仅人工菜单、平仓 `position_ref` 构造、Ask NOFXi `positionRef`）、`StartHandoverModal.onRefreshContext` 和 `useCopilotChat.rebindDraftTarget` 使用。裸接口一律 409 会让持仓徽标消失、平仓误报「请刷新」、草稿重绑静默失败后 `positionRefIssue` 卡住 Send 按钮。
2. `prepareTraderStart` 被 `proposeTraderStart`（建卡）、`prevalidateTraderStart`（确认前复核，`ClaimExecuting` 前）与 `startTraderRuntime`（执行）三处共享。在 `prepareTraderStart` 内拦截会在确认前复核返回 `ErrProposalValidation` -> HTTP 400 `PROPOSAL_VALIDATION_FAILED`（前端显示「请求参数不合法」并置 `reconcileRequired` 锁按钮），违反既有「预期领域拒绝返回稳定领域码」与「`failed` 终态幂等」契约。
3. `accountlock.Open` 内部调 `RegisterDeployment`，当 `deployments/<id>.json` 不存在时会写共享卷，在只读目录上还会失败；因此纯读预检不能调 `Open`。
4. 工具出口 `ExecuteHarnessAssistantTool` 在 `origin/main` 直接返回 `OK: true` + 原始 JSON，而在 `dev-offline`（含未合 `main` 的 `unify-shadcn-ui-and-nofxi`）经 `NormalizeBusinessToolResultForHarness` 把带非空 `error` 的 JSON 归一化为 `OK: false` 且载荷只保留 `error`（经凭证清洗、截断 240 rune）和 `code`（若 `code`/`error_key` 为安全字符串）。工具行可因此显示一次业务拒绝（与模型停用/参数拒绝等既有工具结果一致），模型仍收到载荷并继续生成对话回复。

## Goals / Non-Goals

**Goals:**

- 普通启动点击与 NOFXi 启动请求都在产生确认弹窗/确认卡前明确告知「归属哪个环境（如 `nofx-main`）、本环境不能启动、去哪启动或如何交接」，不再白点确认。
- 零回归保住持仓页只读上下文、平仓交互、`positionRef`、草稿重绑以及存量 pending 卡的原子终态失败与幂等契约。
- 归属判定单点复用 `domain.CheckOwner`，与授权时 `checkEnvironmentOwner` 永不漂移；预检零写卷、零 flock。

**Non-Goals:**

- 不改 `ACCOUNT_HANDOFF_REQUIRED` / `ACCOUNT_BUSY` / flock / 显式交接的安全语义；不自动交接真实账户。
- 不改 `proposal_executor.go`、`proposal_v2.go`、`agent/tools.go`、`store/result_sanitize.go`、`proposalV2Labels.ts`、`translations.ts`（零合并冲突面，且运行时失败路径的既有契约已正确落 `failed` + 409）。
- 不改默认 `GET /start-context`（不带 `purpose=start`）的 200 只读返回结构，因此不需要 `position-management-handover` 的 MODIFIED 块。
- 不新增或修改任何配置项、环境变量或 docker compose 配置，无需同步 `.env.example`；仅只读使用既有 `NOFX_EXECUTION_VOLUME` 与 `NOFX_DEPLOYMENT_ID`。

## Decisions

### D1 纯只读 `CheckEnvironmentAssignment` 与共用 `checkDomainOwner`

在 `manager/account_authority.go`：

1. 新增 `OwnerDeployment string` 到 `ExecutionError`（全部现有字面量均为具名字段，兼容；`Error()` 字符串格式不变）。
2. 抽取 `checkDomainOwner(domain *accountlock.Domain, key string) error`：
   - 首行 `if domain == nil { return nil }`（与原 `checkEnvironmentOwner` 逐字等价，防 nil 解引用 panic）。
   - 调 `domain.CheckOwner(key)`：为 `nil` 则返回 `nil`；非 `ErrHandoffRequired` 返回 `&ExecutionError{Code: ExecutionLockUnavailable, Err: err}`。
   - 命中 `ErrHandoffRequired`：固定返回 `&ExecutionError{Code: ExecutionHandoffRequired, Err: err, OwnerDeployment: bestEffortOwnerDeployment(domain, key)}`，无论补充信息读取成败都不得降级为 `ExecutionLockUnavailable`。
3. `bestEffortOwnerDeployment`（best-effort 只读补充，判空防 TOCTOU nil）：读 `owner, err := domain.Owner(key)`（检查 `err == nil && owner != nil`）：`owner.State == accountlock.OwnerAssigned` 且 `owner.DeploymentID` 非空且不等于 `domain.DeploymentID` 时返回它（排除并发交接回自身的自相矛盾提示）；`owner.State == accountlock.OwnerReleased` 时读 `filepath.Join(domain.Dir, accountlock.OwnersDir, key+".handoff.json")` 的 `{"to": ...}`，`to` 非空且不等于 `domain.DeploymentID` 时返回 `to`；其余返回 `""`。
4. `accountHold.checkEnvironmentOwner()` 保持外层 nil 判断并改为 `return checkDomainOwner(h.domain, h.key)`。
5. 新增 `func CheckEnvironmentAssignment(accountKey string) error`：
   - `strings.TrimSpace(accountKey) == ""` 或未配置 `accountlock.SharedVolume()` -> `nil`。
   - `deploymentID := strings.TrimSpace(os.Getenv("NOFX_DEPLOYMENT_ID"))`；若为空 -> `&ExecutionError{Code: ExecutionLockUnavailable, Err: errors.New("deployment id is required on shared execution volume")}`（与 `Open` 拒绝空 deploymentID 一致）。
   - `marker, err := accountlock.ReadMarker(volume)`：失败 -> `&ExecutionError{Code: ExecutionLockUnavailable, Err: err}`。
   - 只读核对已存在的 `deployments/<deploymentID>.json`（`os.ReadFile`，绝不 `RegisterDeployment`）：文件不存在放行；读取失败或 JSON 损坏、`DeploymentID`/`VolumeID` 与 marker 不符 -> `ExecutionLockUnavailable`（与最终 `Open` 的 `RegisterDeployment` 校验口径一致，防「预检放行、确认 503」）。
   - 构造内存 `domain := &accountlock.Domain{Dir: volume, DeploymentID: deploymentID, Marker: marker}`（不调 `Open`/`RegisterDeployment`），返回 `checkDomainOwner(domain, accountKey)`。

备选方案：用 `Open` 取 domain。已否决（未登记部署写卷、只读目录失败变 503）。

### D2 `purpose=start` 显式启动预检意图 + 前端三处最小改动

后端 `handleStartContext` 在 `VerifyAndBindAccount` 得到 `accountKey` 之后、`buildStartContext` 之前插入：仅当 `c.Query("purpose") == "start"` 时调用 `manager.CheckEnvironmentAssignment(accountKey)`；返回非空错误则 `s.writeExecutionError(c, traderName, err)` 并 `return`（`writeExecutionError` 已把 `ExecutionHandoffRequired` 映射 409、把 `ExecutionLockUnavailable` 映射 503，且都写 `code`）。`traderName` 从 `fullCfg.Trader.Name` 取得（nil 兜底 `traderID`）。放在 `buildStartContext` 前避免构造交接快照与缓存。

前端（仅启动点击传参）：
- `web/src/lib/api/traders.ts`：`async getStartContext(traderId: string, silent?: boolean, purpose?: 'start')`，请求参数为 `{ silent, ...(purpose ? { params: { purpose } } : {}) }`——默认不传 `purpose` 时请求对象形状与现状逐字一致，不破坏 `traders.test.ts` 现有 `{ silent: true }` 精确断言。
- `web/src/pages/WorkspacePage.tsx` `handleToggleTrader` 与 `web/src/components/trader/AITradersPage.tsx` 启动点击分支：改为 `api.getStartContext(traderId, false, 'start')`。SWR 轮询（`api.getStartContext(selectedTraderId!, true)`）、`handleRequestAddProtection`、`onRefreshContext`、`useCopilotChat.rebindDraftTarget` 全部保持不传 `purpose`。
- 结果：用户点启动按钮时 `getStartContext` 409 抛错 -> 按钮 `try/catch` `toast.error(message)` 一次（含归属环境名），不开交接弹窗、不发 `POST /start`；其余只读消费方照旧 200。

备选方案：裸 `start-context` 一律 409（已否决，破坏持仓上下文/平仓/重绑）；返回 200 加新字段（已否决，改动面大且预检不再由后端统一裁决）。

### D3 NOFXi 只在建卡入口 `proposeTraderStart` 预检

在 `proposeTraderStart` 内：`lang = normalizeProposalLang(lang)` 后先跑既有 `prep, errPayload := a.prepareTraderStart(uid, traderID)`（完成参数、模型启用、交易所启用、token 门禁检查），若 `errPayload != ""` 原样返回；随后取 `prep.fullCfg.Exchange`（已确保非 nil 且 enabled）的 `AccountKey`，非空时调用包内小 helper `traderStartEnvironmentBlock(accountKey, lang string) string`：
- 调 `manager.CheckEnvironmentAssignment(accountKey)`，返回 `nil` 则返回 `""`（继续建卡）。
- 返回 `*manager.ExecutionError`：
  - `Code == ExecutionHandoffRequired`：序列化 JSON `{"error": localizedMsg, "blocked": true, "code": "ACCOUNT_HANDOFF_REQUIRED"}`；`execErr.OwnerDeployment` 非空时另加 `"owner_deployment": execErr.OwnerDeployment`。不填 `error_key`（避免与 `code` 两套口径，且 `NormalizeBusinessToolResultForHarness` 优先取 `code`）。
  - 其他 `ExecutionError`（如 `ExecutionLockUnavailable`）：序列化 `{"error": lockUnavailableMsg, "blocked": true, "code": "ACCOUNT_LOCK_UNAVAILABLE"}`。
- 非 `ExecutionError` 的非 nil 错误：fail-closed 返回 `code: "ACCOUNT_LOCK_UNAVAILABLE"` 的 blocked JSON，绝不落入建卡。

`owner_deployment` 字段与 `error` 文案要求（同时满足 `origin/main` 原文透传与 `dev-offline` 240 rune 截断后的模型输入）：
- `owner_deployment` 字段给原始 `strings.TrimSpace(execErr.OwnerDeployment)` 去掉控制符后的值并限长 128 rune（防超长卷文件撑破 12288 字节工具结果上限），绝不改写成另一个标识符；`error` 文案内的展示名 `owner` 仅剔除控制字符（含换行/ANSI）并截断至最多 64 rune（中文/非 ASCII 名称原样保留），保证 `未启动`/英文提示稳在 240 rune 内且不产生假环境名。
- 序列化后过 `harness.ScanToolResultJSON` 自检：若命中的归属值呈凭证样式（如恰好 64 位 hex 或 `sk-` 长 token），回退为不含 `owner` 原文、仍带 `blocked: true`、`code: ACCOUNT_HANDOFF_REQUIRED` 与「本次未启动/未生成确认卡/请核对归属或显式交接」的本地化安全文案，避免 Harness 将业务拒绝降级或中断。
- 中文（有 `owner`）：`fmt.Sprintf("该交易所账户归属或交接至环境「%s」。当前环境不能启动，本次未启动，也未生成确认卡。请向用户明确说明归属环境名称为「%s」，并告知可前往该环境启动，或先完成显式跨环境交接。", owner, owner)`（显式要求模型转述归属环境名，避免只泛称「另一个运行环境」；`owner` 达 64 rune 上限时全串 210 runes < 240）。无 `owner` 时用「另一个环境」替代「环境「%s」」且不含伪造名称。
- 英文（有 `owner`）：`fmt.Sprintf("Account is owned by environment %q. Nothing started, no card created. Tell the user this environment name; start it there or complete an explicit handoff first.", owner)`（同样显式要求模型转述环境名；`owner` 达 64 rune 上限时实测 224 runes < 240，单测以 100 rune 原值验证截断后全串 < 240 且含该指引）。无 `owner` 时用 `another environment` 替换 `environment %q`。
- 绝不写入 `account_key`（64 位 hex 摘要会触发凭证扫描器）。

**不改 `prepareTraderStart`、`prevalidateTraderStart`、`startTraderRuntime`、`proposal_executor.go`：**
- 存量 `pending` 卡、`AccountKey == ""` 建出的卡、或建卡后归属被改为 `owner-a` 的卡，确认时 `prevalidateTraderStart` 原样通过 -> `ClaimExecuting` 占为 executing -> `startTraderRuntime` -> `AcquireExecutionIfFlat` 实时核验身份并检查归属失败 -> `buildStartRuntimeFailure` 既有 `ExecutionHandoffRequired` 分支 -> `FinalizeExecuting` 落 `failed` 终态并返回 HTTP 409 `ACCOUNT_HANDOFF_REQUIRED`（重复确认幂等 `already_processed`）。这完全符合既有 Requirement「启动提案执行失败落定终态与幂等契约」，不会出现「请求参数不合法」。
- 代价与已知边界：这类罕见兜底失败卡的卡片正文在 `dev-offline` 仍是既有通用归属文案（不含 `owner-a`），且「详情」折叠区仍保留机器码 `ACCOUNT_HANDOFF_REQUIRED` 与 `op_...`（折叠区默认收起）；历史已 `failed` 卡不变。新建 NOFXi 请求在已绑 `AccountKey` 下不会再产生这种卡。
- 基于已持久化 `AccountKey` 的窗口：若用户刚换 API 密钥而 DB `AccountKey` 未刷新，建卡预检可能漏拦或误拦；漏拦由最终 `AcquireExecutionIfFlat` 实时 `VerifyAndBindAccount` 强制归属检查兜底（安全不破），误拦窗口极小，最终以授权裁决为准。

### D4 API `accountHandoffRequiredMessage` 文案

`api/account_authority.go` 改为 `accountHandoffRequiredMessage(lang, ownerDeployment string) string`，唯一调用点 `writeExecutionError` 传 `execErr.OwnerDeployment`：
- `ownerDeployment` 非空：
  - zh：`fmt.Sprintf("该交易所账户当前归属或已交接至环境「%s」，本环境不能启动它。请前往该环境启动，或先在该环境停止相关交易员并完成显式跨环境交接；本次未启动任何交易员。", ownerDeployment)`
  - en：`fmt.Sprintf("This exchange account belongs to or has been handed off to environment %q. Start it in that environment, or complete an explicit cross-environment handoff first. Nothing was started.", ownerDeployment)`
- `ownerDeployment` 为空：中文「该交易所账户当前归属另一个运行环境，本环境不能启动它。请先由归属环境停止相关交易员并完成显式跨环境交接后再启动；本次未启动任何交易员。」，英文 `This exchange account is assigned to another environment and cannot be started here. Stop its traders there and complete an explicit cross-environment handoff before starting here. Nothing was started.`

### D5 测试基座环境变量隔离与 TDD 红灯口径

`scripts/go` 会把宿主机全部 `NOFX_*` 环境变量转发进 Go 测试容器。为防止宿主机意外带有 `NOFX_EXECUTION_VOLUME` 让既有测试打到只读/不存在的卷：
- `newAuthorityAPIEnv` 与 `newProposalTestEnv` 各加一行 `t.Setenv("NOFX_EXECUTION_VOLUME", "")`（与既有 `t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())` 并列；需要共享卷的测试在其后 `t.Setenv("NOFX_EXECUTION_VOLUME", volDir)` 覆盖，`t.Setenv` LIFO 恢复不串扰其他测试）。
- 新测试统一先 `accountlock.InitVolume(volDir, "vol-test", ...)` 保证 marker 合法，再写 `Owner`，避免「缺 marker 503」伪装成断言红灯。

**TDD 红灯口径（遵守 pstack:tdd）**：

- 正式红灯全部来自**只调用既有公开入口与既有字段的黑盒测试断言失败**：
  - `api` `TestStartContextEnvironmentHandoffPrecheck`：实现前 `GET .../start-context?purpose=start` 实际返回 200（期望 409）、默认无参仍 200（基线对照）、`POST /start` 409 文案不含 `owner-a`（期望含）。
  - `web` `traders.test.ts` 新 `purpose` 透传用例：实现前 `httpClient.request` 未收到 `{ params: { purpose: 'start' } }`（期望与实际 diff）。
  - `agent` 公开边界测试（经 `ExecuteHarnessAssistantTool`）：实现前返回 `pending_confirmation` 且产生提案事件（期望非 `pending_confirmation`、`code: ACCOUNT_HANDOFF_REQUIRED`、`error` 含 `owner-a` 且无新增提案/事件）。
- `manager` 新导出函数 `CheckEnvironmentAssignment` 与新字段 `OwnerDeployment` 的白盒单测在实现前必然 `[build failed]`（新符号未定义），如实记录为编译失败，不冒充行为断言红灯，在实现后与上述黑盒测试一起转绿。
- S7（存量卡确认原子终态保护）与 `position-management-handover` P1（默认只读 200）属基线正确行为的锁定保护，允许在修复前先绿并记录基线绿，以证明修复没有改变它们。

### 合并与跨分支边界

- A 不改 `proposal_executor.go`/`proposal_v2.go`/`tools.go`/`proposalV2Labels.ts`；`proposeTraderStart` 开头 `uid`/`lang` 与 `prepareTraderStart` 调用及早退块两侧一致（仅中间空行与后续 `warnings` 块有差异），A 只在 `prepareTraderStart` 调用块后插入纯字符串 `errPayload` 提前 return，不碰 `warnings` 与卡片字段。即使 `proposal_builders.go` 合并出现文本冲突，也在 `dev-offline` worktree 按「保留 `dev-offline` 卡片结构 + A 的前置拦截块」解决并跑测试。
- `agent` 的公开边界测试 `ExecuteHarnessAssistantTool` 在 A（无归一化）与合并后 `dev-offline`（有 `NormalizeBusinessToolResultForHarness`）下断言交集：`Payload` 中 `code == "ACCOUNT_HANDOFF_REQUIRED"` 且 `error` 含归属标识与未启动说明、无 `pending_confirmation`。不断言 `ToolResult.OK` 和 `blocked`（因两边 `OK` 与字段保留策略不同）。这样同一份提交进 `dev-offline` 的测试自动验证真实模型可见结果。

## Risks / Trade-offs

- [1188 修好后仍不能启动该共用实盘子账户，且屏幕旧 failed 卡仍显示旧文案] → 属 A2d 安全契约与历史不可改写契约；交付第一句向用户讲清，并在 1188 实测「新发起 NOFXi 启动」和「点普通启动按钮」展示新提示，明确去 8888 主栈启动或经用户授权做运维显式 handoff 的路径。
- [`purpose=start` 参数若被直接手敲 URL 不带该参数，预检不拦] → 最终 `POST /start` 仍强制授权拒绝并带新文案，安全边界不破；前端按钮已固定传参。
- [非归属环境下用户手动平仓入口的既有张力] → 审查发现 `handleClosePosition` / `IntentAuthUserConfirmed` 原本就不查环境归属（本次 `start-context` 保留只读上下文后行为与修复前完全一致，不扩大也不掩盖）。这属于独立的跨环境人工写边界问题，本次不在无授权下扩大改动，交付中作为残余观察向用户说明。

## Migration Plan

无数据库迁移、无配置变更。两源 feature 各自测试与独立审查通过后推送同名远端分支留档（不开 PR）；本地 `dev-offline` 先对齐 `origin/dev-offline`、合 `origin/main` 再合已推送源 feature，在 `dev-offline` worktree 重跑合并态测试与全量 OpenSpec 严格校验，再重建 1188（不动 8888、不推远端 `dev-offline`）。回滚：本地 `dev-offline` 回退对应合并提交即可，授权期归属检查始终生效。
