# Tasks

## 1. 领域文档与架构决策同步

- [ ] 1.1 更新 `GLOSSARY.md`（新增「模型通信协议」术语，补充「工作台」账户去重汇总与「NOFXi」显式模型绑定语义），新增 `docs/adr/0004-explicit-model-protocol-account-dedup-and-nofxi-model-selection.md` 记录三项架构决策；验证：核对两份文档符合项目术语与 ADR 格式且无实现细节污染术语表。

## 2. 工作台总览按交易所账户去重汇总

- [ ] 2.1 重构 `manager/workspace_summary.go` 的 `BuildWorkspaceSummary`：加载用户交易所列表，删除按交易员直接累加 `TotalEquity`/`TotalPnL` 的旧逻辑，实现按 `exchange_id` 去重汇总（当前净值取最新时间戳快照、基准本金取最早创建交易员有效 `initial_balance` 或回退最早快照余额），并输出 `account_count`、`exchange_name`、`shared_account`；补齐 `manager/workspace_summary_test.go` 与 `api/handler_workspace_test.go`（覆盖共享账户去重、跨创建时间基准稳定、冷启动与持仓归属不双计）；验证：`./scripts/go test -v ./manager ./api -run 'TestWorkspaceSummary|TestBuildWorkspaceSummary'`。
- [ ] 2.2 更新前端 `web/src/types/workspace.ts`、`web/src/components/workspace/WorkspaceOverviewView.tsx` 与 `web/src/i18n/translations.ts`：总净值卡片展示账户口径副标，「全部交易员状态」表格展示所属账户与共用标识，并补充 `WorkspaceOverviewView.test.tsx` 与 `WorkspacePage.test.tsx` 断言；验证：`cd web && npm run test -- WorkspaceOverviewView.test.tsx WorkspacePage.test.tsx`。

## 3. 模型通信协议（api_protocol）、无状态 OpenAI Responses API 与零降级思考强度

- [ ] 3.1 在 `mcp/config.go`、`mcp/options.go` 与 `store/ai_model.go`、`store/model_capability.go` 新增一等 `api_protocol` 枚举（`openai_responses`、`openai_chat_completions`、`anthropic_messages`）、SQLite/PostgreSQL 列迁移与一次性默认值回填、合法性校验（含拒绝 Claude 跨协议）及 `ClientOptions()` 透传；补齐 `store` 迁移与校验单测；验证：`./scripts/go test -v ./store -run 'TestAIModel|TestModel'`。
- [ ] 3.2 新增 `mcp/responses.go` 并清理 `mcp/reasoning.go`、`mcp/client.go`、`mcp/provider/openai.go`：彻底删除 `clampReasoningEffort` 封顶 `high` 旧降级逻辑与 `ProviderOpenAI` 散落特判，实现完整无状态（`store: false`）OpenAI Responses API（覆盖 `CallWithMessages`、`CallWithRequest`、`CallWithRequestFull`、`CallWithRequestStream`、多轮 `function_call`/`function_call_output`、`tool_choice: "none"` 修复轮、`incomplete` 截断判定、usage 明细与 >=2MB 缓冲 SSE 解析）；补齐 `mcp` 与 `kernel` 单测；验证：`./scripts/go test -v ./mcp ./mcp/provider ./kernel`。
- [ ] 3.3 贯通 `api/handler_ai_model.go`、`trader/auto_trader.go`、`agent/tools.go`：接口与 Agent 工具读写 `api_protocol`、仅修改 `api_protocol` 时热重载运行中交易员，并在 `GET /api/models` 暴露与后端同源的 `usable` 字段；补齐 `api` 与 `trader` 单测；验证：`./scripts/go test -v ./api ./trader -run 'TestModel|TestReload|TestAIModel'`。
- [ ] 3.4 更新前端 `web/src/types/config.ts`、`web/src/lib/modelConfigPayload.ts`、`web/src/components/trader/ModelConfigModal.tsx`、`web/src/pages/SettingsPage.tsx` 与 `web/src/i18n/translations.ts`：非 Claude 模型支持切换并回显 `api_protocol`，模型列表展示当前协议徽标，同时让 `SettingsPage` 支持 `?tab=models` 定位；补齐对应前端单测；验证：`cd web && npm run test -- ModelConfigModal.test.tsx SettingsPage.test.tsx modelConfigPayload.test.ts`。

## 4. NOFXi 显式模型绑定、热切换、无模型硬门禁与一体化 Composer

- [ ] 4.1 重构 `agent/agent.go`、`agent/web.go`、`agent/agentic_loop.go`、`agent/memory.go` 及关联调用点：彻底删除 `EnsureAIClient` / `ensureAIClientForStoreUser` / `loadAIClientFromStoreUser` 全局盲选、`"default"` 跨用户回退与 `handleFallback` 无模型关键词兜底代码；强制 `/api/agent/chat` 与 `/api/agent/chat/stream`（`/clear` 除外）校验请求 `model_id` 归属与 `usable`，按请求构造独立 `mcp.AIClient` 经 `ctx` 注入（保留单测 `SetAIClient` 桩），非法/失效返回 `400`/`422`（`MODEL_NOT_CONFIGURED` / `MODEL_UNAVAILABLE`）；更新并补齐 `agent` 与 `api` 单测；验证：`./scripts/go test -v ./agent ./api -run 'TestAgent|TestWorkspaceContext|TestActionProposal|TestNOFXi'`。
- [ ] 4.2 更新前端 `web/src/lib/api/agent.ts`、`web/src/components/workspace/useCopilotChat.ts`、`web/src/pages/WorkspacePage.tsx`：透传模型列表并过滤 `usable`，按用户 ID 持久化上次选中 `model_id` 于 `localStorage`（失效自动回落，无可用模型锁定交互），每次发消息显式携带 `model_id` 支持同会话热切换，并处理 `MODEL_NOT_CONFIGURED` / `MODEL_UNAVAILABLE` 错误；验证：`cd web && npm run test -- agent.test.ts WorkspaceCopilotPanel.test.tsx WorkspacePage.test.tsx`。
- [ ] 4.3 重构 NOFXi 底部交互为一体化 Composer（`web/src/components/workspace/WorkspaceCopilotPanel.tsx`、`CopilotFocusBar.tsx`、`web/src/components/agent/ChatInput.tsx`、`web/src/i18n/translations.ts`）：删除旧灰底三段白底拼贴焦点条与常驻底部的快捷提问两行结构，改为单行紧凑焦点上下文条 + 输入框 + 内嵌底部工具栏（左下角向上展开的模型选择器，右下角发送/停止按钮），快捷提问仅空态展示，无可用模型时锁定输入并提供直达 `/settings?tab=models` 的「去配置模型」引导按钮；更新并补齐前端测试；验证：`cd web && npm run test -- WorkspaceCopilotPanel.test.tsx WorkspacePage.test.tsx`。

## 5. 集成门禁与端到端验收

- [ ] 5.1 运行完整项目门禁与 OpenSpec 严格校验，确认前后端单测、构建、静态检查全部通过；验证：`openspec validate workspace-dedup-responses-nofxi --strict && make ci-local`。
- [ ] 5.2 在真实浏览器中完成四项用户场景的端到端视觉与行为验收（工作台总览同账户净值/盈亏去重与共享标识、OpenAI Responses API 恢复执行与 `max` 思考强度透传、NOFXi 一体化 Composer UI 与空态快捷提问收起、NOFXi 模型热切换与无可用模型锁定直达 `/settings?tab=models`）并留存截图证据；验证：记录可访问地址、测试步骤与截图结果。

## Workflow follow-up

- 全部任务完成且通过多智能体对抗审查与 `make ci-local` 后，推送同名远端 feature 分支并按 AGENTS.md 流程集成到本地 `dev-offline` 送测栈验证。
- 待用户明确授权开正式 PR 或合入 `main` 时，在源 feature 分支执行 OpenSpec 归档（`openspec archive`）并随同一次交付提交。
