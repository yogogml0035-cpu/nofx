# NOFX 开发与交付

以下规则适用于功能、修复和文档开发。操作命令见 [Git 工作流规范](docs/Git工作流规范.md)。

## OpenSpec 规格驱动开发

**新功能、缺陷修复、接口变更、数据结构变更、架构改动，在 `openspec/changes/<变更名>/` 下有对应变更之前，不得修改任何代码。**

用户说"开个分支做 X""开始做""实现一下""修一下"时，先检查有没有对应的变更；没有就先建，再写代码。

| 步骤 | 做什么 | 命令（Claude Code） |
| --- | --- | --- |
| 0 | 需求不清楚时先探索，不写代码 | `/opsx:explore` |
| 1 | 生成变更：proposal、specs、design、tasks | `/opsx:propose` |
| 2 | 方案调整时修改变更，保持各产物一致 | `/opsx:update` |
| 3 | 按 tasks.md 逐项实现并勾选 | `/opsx:apply` |
| 4 | 完成后归档，规格增量合入 `openspec/specs/` | `/opsx:archive` |

其他 agent（Codex、Antigravity 等）没有斜杠命令时，读取 `.claude/skills/openspec-*/SKILL.md` 按其中步骤执行，或直接使用 `openspec` CLI。

**变更要求**
- 缺陷修复同样要建变更，并在 `specs/` 下修正或补充原有规格；只有不改变任何可观察行为的内部重构，才在 `.openspec.yaml` 中设置 `skip_specs: true`。
- 生成产物时的其余约束写在 `openspec/config.yaml`，由 OpenSpec 自动注入。
- 归档时机跟随「集成、人工测试与生产合并」的节奏：用户明确要求开正式 PR 或合入 `main` 时，在源 feature 上归档并随同一次交付提交；送测和验收通过都不触发。

**可以不建变更**：文案、注释、纯文档修改，配置值调整，依赖小版本升级。拿不准时先问用户。

OpenSpec CLI：`npm i -g @fission-ai/openspec@latest`（项目技能由 1.16.0 生成，CLI 版本不强制统一）。

## 分支、worktree 与环境

| 分支 | 起点 | 用途 |
| --- | --- | --- |
| `main` | 长期分支，接收用户选定并通过测试的源 feature | 生产环境从远端 `main` 指定提交构建或部署 Docker，发布由用户操作 |
| `dev-offline` | 初始化时取最新 `origin/main`，之后接收最新 `main` 和待测 feature | 可包含多条功能与测试集成修正。测试环境从用户推送的 `dev-offline` 指定提交构建或部署 Docker，发布由用户操作 |
| `feat/YYYY_MMDD_slug` | `git fetch origin` 后最新的 `origin/main` | 独立 feature，有专属 worktree，阶段性提交和最终候选推送同名远端留档 |

**`dev-offline` 永远不反向合入任何分支，也不得用作切分支的基线。** 测试集成的合并提交和冲突修复只留在 `dev-offline`。生产候选从已验收的 feature 分支取得。

日期是需求开始日，使用有效日期。slug 由小写英文字母、数字和单连字符组成。主工作区 `main` 固定在 `/Users/hsikey/Trading/nofx`。

**所有分支开发都必须创建独立 worktree（分支树），不得在主工作区或其他 worktree 里切换分支开发。** worktree 根目录固定为 `/Users/hsikey/Trading/nofx-wt`，目录名把完整分支名中的 `/` 换成 `-`：`dev-offline` 固定在 `/Users/hsikey/Trading/nofx-wt/dev-offline`，`feat/2026_1202_model-context-window` 对应 `/Users/hsikey/Trading/nofx-wt/feat-2026_1202_model-context-window`。新建 worktree 一律落在该目录，禁止放在 `~/orca/workspaces` 或其他位置；用 Orca 派 worker 时复用该 worktree（`--worktree path:/Users/hsikey/Trading/nofx-wt/<目录>`），不要用 `new-child` 让 Orca 在默认路径另建。接手已有开发时用 `git worktree list` 定位原工作区并继续。

## 开发与验收

1. 开工前 fetch，核对最新 `origin/main` 提交，从该提交建立 feature 分支和 worktree。首次写入前核对当前目录、检出分支和工作区状态。
2. 在 feature worktree 直接实施需求并维护清晰的验收范围；功能或修复完成后，在同一个 feature worktree 收敛提交。
3. 候选完成后在 feature worktree 组织多智能体对抗式审查，修正发现的问题，再运行完整项目门禁和必要的端到端验收。最终候选提交后先推送同名远端 feature，再进入 `dev-offline`。

## 集成、人工测试与生产合并

1. feature 分支验收通过后默认集成到本地 `dev-offline`。在其专属 worktree fetch `origin`，获得最新 `origin/dev-offline` 和 `origin/main`。本地落后时只做快进，开始集成时本地提交必须与 `origin/dev-offline` 完全一致。已有未推送候选或历史分叉时保留现场，等该候选同步到远端后再接下一条 feature。
2. 在 `dev-offline` 先合入本次 fetch 得到的最新 `origin/main`，再合入已推送的源 feature 提交。冲突直接在 `dev-offline` worktree 修复并验证，功能本身的问题回原 feature 修复、验收、推送，再按同一流程重新集成。
3. 集成完成后必须在 `dev-offline` worktree 执行 `make up` 重建送测栈：先把 `.nofx-local/dev-offline/compose.override.yml` 的镜像 tag 更新为本次候选 SHA，重建通过健康检查后，交接源 feature SHA、`dev-offline` 候选 SHA、worktree 和已执行的验证。人工测试结论和 `dev-offline` 推送由用户操作。每次推送前先拉取并纳入最新 `origin/dev-offline`，候选变化时重验后正常推送。`dev-offline` 合入 `main` 并推送后，必须在主仓（`main` 工作区）执行 `make main-stack MAIN_STACK_SHA=<main 合并提交 SHA>` 重建 8888 主栈（该命令从 `git archive` 的干净检出构建并同步 `.nofx-local/compose.yml` 的镜像 tag），保证常驻容器反映最新 `main`。注意两个命令对应两套栈：`make up` 只重建 dev-offline 送测栈（`127.0.0.1:1188`，容器 `nofx-dev-offline`/`nofx-dev-offline-backend`），`make main-stack` 才重建主栈（`127.0.0.1:8888`，容器 `nofx-nofx-1`/`nofx-frontend-1`）；在主仓执行 `make up` 不会更新 8888。
4. dev-offline 送测栈固定复用同一组容器：前端 `nofx-dev-offline`（`127.0.0.1:1188`）与后端 `nofx-dev-offline-backend`（无宿主端口，经前端 nginx 代理），数据卷 `nofx-dev-offline_data` 与密钥沿用不换。重建统一走 worktree `make up`（worktree `docker-compose.yml` + `.nofx-local/dev-offline/compose.override.yml` 双文件 compose，镜像 tag 带候选 SHA），禁止另起 compose project、容器名或镜像名产生第二套送测栈。
5. 测试环境通过后，记录实际部署的 `dev-offline` SHA 和对应源 feature SHA。保留源 feature 的本地分支、远端分支和 worktree。由用户选择经测试的源 feature 合入最新 `main`。确认远端 `main` 已包含该 feature 的全部交付提交后，由用户清理这条 feature 的本地和远端分支及 worktree。
6. 每条 feature 收口（删除分支与 worktree）时，同步清理该 feature 开发期间产生的 Docker 资源：临时容器、带该 feature 或其候选 SHA tag 的镜像、测试用数据卷。dev-offline 常驻送测栈的容器、镜像与数据卷不在清理范围。

## 本地 scratch 工具

`scratch/` 是 gitignore 的本地工作区，`.dockerignore` 与 Docker 构建上下文同样排除它；一次性验证脚本、日志和截图放在这里，不进入提交与镜像。

`scratch/gate-livecheck/contract-math/main.go` 是 2026-11-24 合约张数与最小可交易额的只读实盘核验脚本，按当时的 Gate 适配层 API（`SizeForNotional` 三参数、`SizeQuote.MinOrderValue`）编写。适配层后续演进后它已不能编译；为在保留文件的前提下让 `go test ./...` 在文件存在时通过，文件首行加了 `//go:build ignore` 做可逆隔离（显式 `go run <文件>` 仍会编译该文件，重新使用前需先按当前 API 更新脚本）。不要把该未跟踪文件加入提交。


# NOFXi 交易智能助手规范

## 定位与职责

NOFXi 是位于工作台（`/workspace`）右侧、常驻可折叠的交互式助手。按 `ADR 0005`，普通交易、网格、NOFXi 与 Telegram 共用独立 Agent Harness 服务，按角色开放工具与权限，但绝不替代 Go 确定性执行引擎的下单与保护逻辑。

NOFXi 负责以下任务：

- 分析当前工作台视角下的交易员状态、持仓、有效保护快照、决策日志与跨周期交易记忆
- 排查模型 API、交易所 API、交易员启动失败、保护告警与未开单原因
- 管理交易员、策略模板、交易所配置、模型配置与长期偏好
- 在风控与保护不变量约束下完成下单模拟与手动交易交互

## 运行时架构

### 1. 主路径：独立 Harness 任务入口与原生有界循环

Web NOFXi 与 Telegram 通过 `POST /api/agent/tasks`、`GET /api/agent/tasks/:id/events` 及内部 Harness 客户端提交和订阅 `RoleAssistant` 任务（按 `ADR 0005`，模型连接与有界循环运行在独立 Harness 服务：`cmd/harness` 同时启动普通交易、网格与 `RoleAssistant` runner，`api/agent_routes.go` 按任务渠道将工具与凭证回调路由至 Web NOFXi 或 Telegram 执行器；Go 后端 `agent/agentic_loop.go` 定义单轮原生 function-calling 边界）。单轮循环边界如下：

- 单轮最多执行 12 次工具调用循环，回放最近 12 条会话历史
- 单个只读工具超时上限为 20 秒，单次工具输出截断上限为 12288 字节
- 同轮多个只读工具并发执行，并按规范化参数在单轮内去重
- 出现写工具时转为串行执行，并清空本轮只读缓存以保证后续读取拿到最新状态
- 轮次预算耗尽后禁止继续调用工具，强制基于已获取的取证结果收口回复

旧版 skill dispatcher、DAG、planner、scheduler 及其环境变量回退开关已删除。绑定模型后的模型或协议失败直接作为错误返回，不再路由到无工具的旧路径；新增能力只扩展原生循环及其工具。

### 2. 工作台焦点上下文与后端校验

前端通过 `POST /api/agent/tasks` 请求体透传结构化 `workspace_context`，并通过 `GET /api/agent/tasks/:id/events` 订阅事件；会话与任务控制端点为 `GET/DELETE /api/agent/session`、`POST /api/agent/tasks/:id/cancel`、`POST /api/agent/proposals/:id/confirm` 与 `POST /api/agent/proposals/:id/cancel`：

```json
{
  "view_mode": "trader",
  "trader_id": "trader-id",
  "trader_name": "Alpha",
  "strategy_id": "strategy-id",
  "strategy_name": "Momentum",
  "active_symbol": "BTCUSDT"
}
```

`agent/workspace_context.go` 在进入模型前执行确定性校验：

- 只接受归属当前登录用户的 `trader_id` 与 `strategy_id`，并用数据库真实名称覆盖客户端传入名称
- `active_symbol` 必须满足币种白名单正则，非法值丢弃
- 若未传 `strategy_id` 但焦点交易员归属合法，后端自动补齐其绑定策略
- 焦点上下文只用于消歧隐式指代（如“这个交易员”“当前策略”“当前币种”），绝不覆盖用户消息中明确点名的对象

工作台右侧支持一键解除焦点绑定（请求省略 `workspace_context` 进入全局视角）；切换左侧交易员时自动重新绑定新焦点，并保留同一条连续对话线程。

### 3. 有界只读诊断与行情工具

工具定义集中在 `agent/tools.go`、`agent/workspace_tools.go` 与 `agent/harness_tools.go`：

- 工作台与运行态诊断：`get_workspace_summary`、`get_trader_protection_status`（输出保护监控健康态与有效保护快照）、`get_trader_memory`（输出跨周期交易记忆与观察点位）、`get_decisions`、`get_backend_logs`
- 账户与配置只读查询：`get_positions`、`get_balance`、`get_trade_history`、`get_strategies`、`get_exchange_configs`、`get_model_configs`、`get_candidate_coins`、`get_watchlist`、`get_preferences`
- 行情、微结构与下单预检：`get_market_price`、`get_market_snapshot`、`get_kline`、`get_order_book_and_flow`、`get_market_intelligence`、`analyze_trade_setup`、`simulate_trade_plan`、`search_stock`

单交易员诊断工具（如 `get_trader_protection_status`、`get_trader_memory`）解析目标的顺序固定为：显式参数优先，其次已校验的 `workspace_context.trader_id`，再次单交易员用户自动回退；多交易员且无焦点时返回明确校验错误，不猜测执行。

### 4. 写操作持久化确认门禁

`store/action_proposal.go` 用 `action_proposals` 表持久化每一张确认卡；`agent/proposal_store.go`、`agent/proposal_builders.go`、`agent/proposal_executor.go` 与 `agent/proposal_text.go` 负责建卡、确定性执行与文本确认：

- 纳入提案门禁的动作：`manage_strategy`（`create`、`update`、`delete`）与 `manage_trader`（`create`、`update`、`start`、`stop`、`delete`）。分步授权：创建策略、创建交易员（默认停止）与启动交易员分别成卡，展示完整目标、数据可靠性、影响范围与风险，不得合并为一次确认
- 每张卡记录真实用户、渠道、会话代、任务、对象类型/ID/版本、影响集合、参数摘要、风险、数据可靠性、字段级 `diff`、`warnings`、`options`、创建时固定的 `expires_at`（5 分钟，API 重建不延长）与状态（`pending → executing → confirmed | failed`，纯数据库确认可直达 `confirmed`，另含终态 `cancelled | expired | superseded`）
- 模型调用上述工具时，后端校验权限、字段合法性、风控夹紧与 Token 上限后落库，并通过 SSE `action_proposal` 事件推送给前端，同时向模型返回 `pending_confirmation`，不提前落库或启停
- 授权只来自确定性端点：模型自填的 `confirmed`、工具返回、新闻与历史消息均不构成授权；只有 `POST /api/agent/proposals/:id/confirm` 与确定性文本确认路径会调用 `Confirm`，确认不再请求模型
- 确认由 `store.ActionProposalStore` 单点裁决：纯数据库写入走 `Confirm`，锁定提案行与 `(user_id, channel)` 会话行，重验状态、期限、会话代、对象版本与影响集合，把配置写入与已处理状态放在同一事务提交，返回稳定 `operation_id`、实际阶段与 `refresh_scopes`；涉及运行时启停副作用的动作（`trader.start` / `trader.stop`）走 `ClaimExecuting` / `FinalizeExecuting`，在同锁下原子占为 `executing` 并在事务外执行副作用后落终态 `confirmed` 或 `failed`（不回退为 `pending`）；重复确认返回原结果（`already_processed`），确认与取消竞态只有一个结果
- 拒绝语义：他人提案 404；过期 `410 PROPOSAL_EXPIRED`；已取消或已取代 `409 PROPOSAL_ALREADY_RESOLVED`；对象版本、用户权限、运行实例或影响集合已变化 `409 PROPOSAL_STALE` 并重新展示当前卡片；清空会话推进会话代，迟到确认 409
- 修改被多个交易员共用的策略时，后端自动给出两个分支选项：`apply_shared`（更新共用策略，影响全部绑定交易员）与 `fork_for_trader`（复制独立策略并仅切绑目标交易员，原策略与其他交易员不变）
- 停止类提案复用停止持久化契约的非网格停止说明（`InFlightOrderStopWarning`）与结果字段，取消零撤单；交易类提案经 `TradeProposalExecutor` 类型化接缝返回稳定操作 ID
- 前端在对话流内渲染 `ActionProposalCard`，用户点击按钮直接调用确定性接口 `POST /api/agent/proposals/:id/confirm` 或 `POST /api/agent/proposals/:id/cancel`（零额外 LLM 往返，同时保留纯文本确认或取消兜底）
- 确认执行成功后返回 `refresh_scopes`（如 `workspace_summary`、`traders`、`strategies`、`status`、`account`、`positions`、`decisions`、`trader:<id>`），工作台前端即时刷新对应 SWR 缓存并派发 `agent-config-refresh`；存在多张待确认卡时，不带 ID 的文本确认只重新展示卡片，不猜测目标

其余写工具约束保持不变：

- `manage_strategy:create` 同样经确认卡执行，遵守风控参数夹紧、Token 门禁与系统内置模板（`is_default = true`）只读限制；每个交易员显式绑定各自策略，策略库不维护用户级全局开关
- `manage_exchange_config` 与 `manage_model_config` 不接受明文密钥，只编辑非凭证字段并返回 `credential_ref` 与 `has_*` 状态；API Key、Secret、Passphrase 只经受保护的配置表单写入
- `execute_trade` 遵守原有交易确认门禁、单笔名义上限与保护不变量约束

## 交互与输出要求

- 左侧持仓行、决策卡片与空态引导通过「问 NOFXi」将当前上下文与预填问题送入右侧面板；工具取证过程以可折叠取证条展示，长期偏好在右侧头部面板管理
- 清空对话按钮同步清理本地会话缓存与后端对话记忆及待确认提案
- API Key、Secret、Passphrase 等敏感凭证默认脱敏，不在对话中复述完整明文
- 排障回答先给出事实证据，再给原因判断与可执行下一步；行情与策略建议采用条件化表述，不作绝对方向承诺
- 详细诊断项见 `docs/agent-skills/diagnostic-skills.zh-CN.md`，核心术语与架构决策见 `GLOSSARY.md`、`docs/adr/0002-deterministic-execution-engine-and-bounded-trading-harness.md`、`docs/adr/0003-unified-workspace-and-remove-global-active-strategy.md`、`docs/adr/0004-explicit-model-protocol-account-dedup-and-nofxi-model-selection.md` 与 `docs/adr/0005-independent-agent-harness.md`
