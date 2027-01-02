# Proposal

## Why

需求来源：用户原话「[$pstack:tdd] 帮我修复这个 bug」，以及 2027-01-02 用户在 `http://127.0.0.1:1188/workspace` 页面的三条批注：① 失败提示「该交易所账户当前归属另一个运行环境…」上的「为什么失败了」；② 「错误码 ACCOUNT_HANDOFF_REQUIRED 操作号 op_c10d33a6cf9efd886d9fcced」上的「为什么我正常启动都不报错了」；③ 「守护状态未知」标签上的「这个标识符有必要让用户知道吗」。

实测证据：1188 测试栈交易员「短线交易员」与 8888 主栈交易员「短线」绑定同一个真实 Gate 子账户（`account_key` 摘要 `6033e1f3…`）。共享执行卷 `nofx-execution` 中该账户归属记录为 `deployment_id: "nofx-main"`、`state: "assigned"`（2026-12-30 由主栈写入，停止后按设计保留归属）。跨环境归属拒绝是规格 `account-execution-authority` A2d 的安全边界，本身不能删；但网页普通启动的预检和 NOFXi 建卡前都不检查它，导致预检返回 200「可启动」、NOFXi 生成「高风险确认卡」让用户白点确认后才失败，且 `ACCOUNT_HANDOFF_REQUIRED` 文案不指明归属环境。

独立规格审查（需求覆盖与设计反例）指出的关键修正：不能对 `start-context` 默认只读调用一律 409（会破坏持仓页生命周期/限制信息、平仓交互、持仓引用与草稿重绑）；不能把预检放进建卡与确认前复核共用的 `prepareTraderStart`（会让存量 pending 卡确认掉进 `400 PROPOSAL_VALIDATION_FAILED`「请求参数不合法」锁定分支）；只读归属检查不能调用会写 `deployments/` 注册文件的 `accountlock.Open`；模型可见工具结果在 `dev-offline` 归一化后只保留 `code` 与前 240 rune `error`。

## What Changes

- `manager` 提供纯只读环境归属检查（`accountlock.ReadMarker` 校验卷标识后构造内存 `Domain`，不写 `deployments/`、不取 flock），与授权时 `checkEnvironmentOwner` 共用同一判定函数；`ExecutionError` 增加 `OwnerDeployment`（`assigned` 时取归属部署名，`released` 交接给其他部署时取 `.handoff.json` 的接收方 `to`）。
- 网页普通启动按钮点击调用 `GET /api/traders/:id/start-context?purpose=start`：身份核验后检查环境归属，非归属环境返回 HTTP 409、`code: "ACCOUNT_HANDOFF_REQUIRED"` 且文案点名归属/接收环境，锁卷不可用返回 HTTP 503 `ACCOUNT_LOCK_UNAVAILABLE`；前端启动点击直接 toast 明确原因，不开交接弹窗、不发 `POST /start`。
- `start-context` 不带 `purpose=start` 的默认只读调用（SWR 30 秒轮询、持仓表上下文、`onRefreshContext`、草稿重绑）保持原 200 行为；前端 `api.getStartContext` 增加可选第三参数 `purpose?: 'start'`，仅普通启动点击传 `purpose: 'start'`。
- `POST /api/traders/:id/start` 授权失败文案在归属可核实时包含归属部署名并明确「本次未启动任何交易员」。
- NOFXi 仅在**建卡入口**（`proposeTraderStart`）对已持久化 `AccountKey` 非空的启动请求做归属预检（不改共享 `prepareTraderStart` 与确认路径）：返回工具错误 JSON（`error` 本地化且总长 <240 rune 并前置归属部署名、`code` 为 `ACCOUNT_HANDOFF_REQUIRED` 或 `ACCOUNT_LOCK_UNAVAILABLE`、原始结果另含 `blocked: true` 与可核实的 `owner_deployment`），不落库提案、不发 `action_proposal` 事件。模型拿到 `code` 与 `error` 后直接回复用户。

### 本次不在范围内

- 不删除、不绕过 `checkEnvironmentOwner` / `ACCOUNT_BUSY` / `HANDOVER_REQUIRED` 安全边界，不自动执行跨环境交接（不调用 `accountlock.Handoff` 改变任何真实账户归属）。修好后 **1188 对该归属 `nofx-main` 的子账户仍不能启动自主交易员**，修复的是「提前拒绝、不弹必败卡、明确说清归属 `nofx-main` 和去哪操作」。
- 不改历史已 `failed` 提案卡的数据库终态与冻结文案（重确认按既有幂等契约返回原结果）；屏幕上既有的两张 `failed` 卡保持历史原貌。
- 不改 NOFXi 确认时运行期失败卡片的结构化 `reason_key` 与前端卡片渲染（避免改 `proposal_executor.go`/`proposal_v2.go` 与在测 `unify-shadcn-ui-and-nofxi` 冲突）；存量 `pending` 卡或 `AccountKey` 未绑定/归属竞态导致确认时落入运行期失败的，仍走既有 `ClaimExecuting` → `FinalizeExecuting` 落 `failed` 终态并返回 409 `ACCOUNT_HANDOFF_REQUIRED`（既有确认文案）。
- 不处理 `HANDOVER_REQUIRED`（持仓交接）建卡预检（本次用户账户持仓为 0，不在报障范围）；不补非归属环境手动平仓的环境归属门禁（既有独立问题，见 design Risks）。
- 第三条批注「守护状态未知」标签在原 feature `feat/2026_1230_nofx-shadcn-ui` 的未归档变更 `unify-shadcn-ui-and-nofxi` 中返修，本变更不改 `protectionRuntimeDisplay`。
- 不修改数据库 schema、配置项、环境变量或 docker compose，不开 PR/MR，不推送远端 `dev-offline`，不合入 `main`，不重启或改动 8888 主栈。

## Capabilities

### New Capabilities

无。

### Modified Capabilities

- `account-execution-authority`: 新增 Requirement 规定跨环境归属在 `purpose=start` 启动预检、最终启动文案与 NOFXi 建卡前的明示与拒绝语义。
- `position-management-handover`: 新增 Requirement 规定 `start-context` 默认只读上下文查询与 `purpose=start` 启动预检意图的区分，保证持仓只读上下文不受跨环境启动拒绝影响。

## Impact

- 影响面：Go 后端 + web 前端（前端仅三处小改动：`api.getStartContext` 可选参数 `purpose`，以及 `WorkspacePage.handleToggleTrader`、`AITradersPage` 启动点击传 `'start'`，附带 Vitest 用例更新；持仓轮询/重绑等其余调用零改动）。
- Go 代码与测试：`manager/account_authority.go`、`api/account_authority.go`、`api/handler_trader.go`、`agent/proposal_builders.go` 及对应包测试；测试基座 `newAuthorityAPIEnv`、`newProposalTestEnv` 默认 `t.Setenv("NOFX_EXECUTION_VOLUME", "")` 防宿主环境变量泄漏。
- 前端代码与测试：`web/src/lib/api/traders.ts`、`web/src/pages/WorkspacePage.tsx`、`web/src/components/trader/AITradersPage.tsx`；`web/src/lib/api/traders.test.ts` 新增 `purpose` 透传用例，`web/src/pages/WorkspacePage.test.tsx` 第 1266 行精确参数断言同步更新为启动意图参数。
- 接口契约变化：`GET /start-context` 默认（无 `purpose`）行为不变；`GET /start-context?purpose=start` 在账户归属其他环境时返回 409 `ACCOUNT_HANDOFF_REQUIRED`（锁卷不可用时 503 `ACCOUNT_LOCK_UNAVAILABLE`）。
