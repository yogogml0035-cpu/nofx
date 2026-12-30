# assistant-task-streaming Specification

## Purpose

让用户随时离开工作台并继续查看同一个助手任务。真实正文和工具进度可按序恢复，终止、清空、用户确认和已经产生的交易副作用各有明确边界。

## Requirements

### Requirement: 助手上下文包含当前会话确认卡真实结果
系统 SHALL 在构建 Web 助手任务模型输入（`BuildAssistantAcceptRequest`）时，按任务 `UserID`、`Channel`、`SessionGeneration` 注入最近至多 8 条确认卡（按更新时间倒序）的真实状态与可读原因。注入的每条标题与原因 MUST 先脱敏、按 rune 上限截断并再次脱敏复扫，MUST NOT 拼接账户密钥哈希、参数摘要或原始结果 JSON；会话代推进后 MUST NOT 携带旧代卡片。

#### Scenario: 卡片失败后追问原因可直接依据上下文回答
- **WHEN** 「长线」启动卡已 `confirmed`、「短线」启动卡因账户占用 `failed`，用户紧接着问「为啥报错了」
- **THEN** 发给模型的系统上下文包含这两条卡的 `confirmed`/`failed` 状态标识、卡片标题及「短线」的可读占用原因

#### Scenario: 清空会话、跨用户或跨渠道提案不进入上下文
- **WHEN** 存在其他用户、其他渠道或非当前 `SessionGeneration` 的提案（含清空会话代推进前的旧代卡），助手构建当前任务输入
- **THEN** 这些提案的标题与原因均不出现在模型系统上下文中，当前新会话代的新提案正常出现

#### Scenario: 敏感样式与超长字段在注入前脱敏截断
- **WHEN** 最近提案的标题超长（如 320 rune，或含 65 个连续十六进制字符截断后恰好剩 64 个）或失败原因包含 64 位十六进制串/凭证样式文本
- **THEN** 最终序列化的 `Accept` 输入通过凭证扫描（不残留完整 64 位十六进制串或明文凭证）、标题不超过设定 rune 上限，不产生反复被拒的 `submit_unknown`

### Requirement: 确认卡失败终态在前端同步且不伪造状态
前端在确认响应附带 `proposal.status === 'failed'`、返回 `ACCOUNT_BUSY` 错误码（含响应无 proposal 时）或收到 `status === 'failed'` 的幂等成功响应时，MUST 将对应卡片更新为 `failed` 并展示可读原因，MUST NOT 保留确认/取消按钮或有效期倒计时。仅有无 `proposal` 的 `PROPOSAL_EXECUTION_FAILED` 错误码时，前端 MUST NOT 伪造 `failed` 终态（因为交易派发等路径可能已 `confirmed`），应保持原状态并展示错误提示。

#### Scenario: 收到带失败卡或 ACCOUNT_BUSY 的响应
- **WHEN** 启动卡确认接口返回 `proposal.status` 为 `failed` 的错误响应（或 `ACCOUNT_BUSY` 响应）
- **THEN** 卡片状态变为 `failed`，展示友好原因且不渲染确认/取消按钮与到期时间

#### Scenario: 收到无提案的通用执行错误
- **WHEN** 确认请求返回裸 `PROPOSAL_EXECUTION_FAILED` 且响应中没有 `proposal`
- **THEN** 卡片本地状态保持原状态（不伪造 `failed`），并展示该错误信息供用户判断

### Requirement: 会话恢复与流式合并不产生僵尸待确认卡
会话接口 SHALL 返回当前会话代的 `pending_proposals` 与 `recent_proposals`；提案查询失败时 MUST 返回非 2xx 而非空列表。前端加载后 MUST 对账本地卡且只收敛请求前已存在的本地 `pending` 卡（不臆造终态）；请求在途新卡或在途确认终态 MUST NOT 被旧快照误标或降级。流式合回也 MUST NOT 抹掉本地终态、`alreadyResolved`/`errorMessage`/停止字段或丢弃流外本地卡。

#### Scenario: 刷新页面收敛 localStorage 中已过期的假 pending 卡
- **WHEN** 浏览器 localStorage 存有 `pending` 卡，但服务端该卡已是 `failed`（或已不在服务端待确认列表），页面重新加载会话
- **THEN** 即使服务端 `pending_proposals` 为空数组，本地卡也在会话对账后与服务端一致或不再可点击确认，服务端 `failed` 的卡同时显示友好失败原因

#### Scenario: 流式任务状态合回不覆盖本地已失败卡
- **WHEN** 某卡片在本地已更新为 `failed`，任务流状态里仍存有创建时的 `pending` 提案快照，随后触发 `applyTaskStreamStateToMessages` 合并
- **THEN** 合并后的消息中该卡仍为 `failed` 并保留其失败原因

#### Scenario: 会话旧 pending 不覆盖在途确认终态、流合并不抹本地提示
- **WHEN** 会话请求在途时用户已在本地确认成功，或流仍在输出时卡片刚带上 `alreadyResolved`/`errorMessage`/停止警告字段，随后旧会话响应或流合并到达
- **THEN** 本地非 `pending` 状态保持不被降级，本地 `alreadyResolved`、`errorMessage` 与停止字段保留；若服务端提案查询出错则接口返回非 2xx 且前端保留原卡

### Requirement: 助手工具或轮次预算耗尽时无工具收口
当 Web NOFXi（`Channel` 非 `telegram`）的 `RoleAssistant` 因工具次数、轮数或累计 token 预算耗尽（非 wall timeout 且未过任务 deadline/wall 截止）时，系统 MUST 先补齐未执行工具的占位 `tool` 配对消息（不伪造工具执行事件），再至多一次无工具、禁重试、有界超时的非流式上游调用生成总结，并将正文以单条 `delta` 与 `terminal.content` 原子提交。Telegram 的 `RoleAssistant` 保持既有总模型调用硬上限（10 次），预算耗尽不追加收口模型调用；`RoleTrader` 与 `RoleGrid` 预算耗尽失败语义不变。已完成模型步恢复重放不重新计费，收口步仅按相同请求摘要复用已完成结果。

#### Scenario: 批次中途超工具次数上限后配对并收口
- **WHEN** `RoleAssistant` 工具额度将满，模型一轮返回多个工具，只有前几个额度内工具被执行，其余触发预算拒绝
- **THEN** 超额工具均未在后端执行且不产生伪 `tool_result` 事件，收口模型请求里每个 `tool_call_id` 恰有一个配对 `tool` 消息，且收口请求 `Tools` 为空

#### Scenario: 累计 token 或轮数预算耗尽后仍交付收口正文
- **WHEN** `RoleAssistant` 在 `RunStep` 入口（`max_rounds`/`max_total_tokens`）或工具阶段（`max_tool_calls`/`max_total_tokens`）预算耗尽
- **THEN** 系统仅追加一次上游收口调用（无自动重试放大）并提交 `completed`，最终正文经 `delta` 与 `terminal.content` 一致交付且进入后续对话历史

#### Scenario: 前序轮有非空正文时收口正文不丢失不重复
- **WHEN** 前序工具轮模型曾输出过非空前言，随后预算耗尽并生成收口正文
- **THEN** 收口正文完整出现在最终 `delta` 流中且只出现一次，不被任务级 `sawText` 抑制，也不重复追加

#### Scenario: 交易与网格角色预算耗尽不改为完成
- **WHEN** `RoleTrader` 或 `RoleGrid` 触发预算耗尽路径
- **THEN** 任务仍按原有 `TaskFailed` 预算失败路径终止，不进入助手收口且不多发收口模型调用

#### Scenario: Telegram 助手预算耗尽保持原模型调用次数硬上限
- **WHEN** 渠道为 `telegram` 的 `RoleAssistant` 达到其 10 轮模型调用上限仍返回工具调用
- **THEN** 系统不追加第 11 次收口模型调用，按 Telegram 原有预算失败兜底语义返回非空说明且总 LLM 调用次数不超过 10（保持 `TestMaxIterations` 通过）

#### Scenario: 重启恢复复用已完成收口且不重复付费
- **WHEN** 上次运行已完成收口模型步但终态未提交即崩溃，重启后 `RunTask` 恢复且累计轮数/token 已超常规预算
- **THEN** 已完成模型步按持久结果重放，收口步以相同请求摘要匹配后直接交付原收口正文，不产生新模型调用也不退化成兜底文本

#### Scenario: 崩溃残留的未完成收口步落受理未知
- **WHEN** 重启恢复发现本次收口步骤在持久层处于 `dispatching` 等非完成状态或请求摘要不匹配
- **THEN** 任务落为 `interrupted`、`reason` 为 `acceptance_unknown`，绝不提交 `completed` 或写兜底结论入历史

### Requirement: 助手收口尊重时间预算与取消清空及安全栅栏
wall timeout 预算耗尽或当前已超过预算 wall timeout 时 MUST NOT 发起收口模型请求。收口开始前与收口 `RunStep` 返回后（提交前）MUST 执行 `settleAfterStep` 栅栏检查：若取消、清空、会话代失效、任务 deadline 到期或任务已被终结，MUST 按对应栅栏终态结束且不发布收口正文。收口遇到凭据阻断、受理结果未知或动作不可执行错误时，MUST 按 `credential_detected`（`failed`）、`acceptance_unknown`（`interrupted`）或对应栅栏终态结束；仅普通模型/网络错误、空正文、截断或仍返回工具调用时才以 `completed` 交付诚实兜底文本。协议层 MUST 保留全部 system 提示段而非相互覆盖。

#### Scenario: wall timeout 不追加收口模型调用
- **WHEN** `RoleAssistant` 预算耗尽原因是 `wall_timeout` 或收口前复查发现已超过预算 wall timeout
- **THEN** 系统不再调用模型，任务按失败终态结束且不会绕过超时发出无 deadline 的模型请求

#### Scenario: 收口期间取消、清空或超过截止时间
- **WHEN** 收口模型请求在途期间任务被取消、被清空或超过任务 deadline
- **THEN** 提交前栅栏复检将任务落为对应的 `cancelled`、`cleared` 或中断终态而非 `completed`，收口正文不作为成功结论发布或写入后续对话历史

#### Scenario: 凭据阻断与受理未知不被兜底吞没
- **WHEN** 收口响应触发凭证扫描命中，或收口模型调用返回受理结果未知（`acceptance_unknown`）类错误
- **THEN** 任务分别落为 `failed`（`reason: "credential_detected"`，不泄露密钥）或 `interrupted`（`reason: "acceptance_unknown"`），绝不交付为 `completed`

#### Scenario: 普通模型错误、空正文、截断或仍带工具调用返回诚实兜底
- **WHEN** 收口请求发生普通非重试模型/网络错误、返回空白正文、被截断或仍返回 `ToolCalls`，且安全/取消/清空/截止时间栅栏均未触发
- **THEN** 系统不执行返回的工具也不追加模型重试，以 `completed` 交付说明已执行后端工具次数与预算/模型受限事实的本地化兜底文本，`delta` 汇总与 `terminal.content` 一致且不含业务成功承诺

#### Scenario: Claude 协议保留多条 system 提示
- **WHEN** 使用 Claude/Anthropic 协议的请求包含多条 `role: "system"` 消息（主提示、提案结果上下文、收口指令等）
- **THEN** 请求体的顶层 `system` 字段按原顺序包含全部 system 段内容，主安全与确认提示词不被后续 system 消息覆盖丢失

### Requirement: 后端工具账户摘要字段不误判为凭证
后端只读工具结果 JSON 中键名为 `account_key` 的字符串是 `DeriveAccountKey` 生成的 SHA-256 账户身份摘要（非 API 凭证），系统 MUST 允许该键携带 64 位十六进制摘要而不触发 `credential_detected` 工具拒绝或任务失败；该豁免 MUST NOT 应用于 `ScanCredentials`（用户输入、模型正文与工具参数扫描），且 MUST NOT 豁免非白名单键下的 64 位十六进制串或任意字段值中的真实密钥样式（如 `sk-` API Key）。

#### Scenario: 工作台摘要含 account_key 时正常取证不中断
- **WHEN** 助手在排障任务中调用 `get_workspace_summary`，返回 JSON 的账户覆盖、交易员或持仓项包含 64 位十六进制 `account_key`
- **THEN** `ScanToolResultJSON` 不判定命中凭证，`ExecuteTool` 正常返回并持久化该结果，任务不因 `credential_detected` 失败

#### Scenario: 真实密钥与非白名单哈希仍被拦截
- **WHEN** 工具结果 JSON 中出现以下任一内容：非 `account_key` 键（如 `digest` 或 `api_key`）携带 64 位十六进制串，或 `account_key` 字段值本身是 `sk-` 开头的 API Key 样式串
- **THEN** `ScanToolResultJSON` 判定凭证命中并拒绝该工具结果；对同一 64 位十六进制串调用面向用户/正文的 `ScanCredentials` 仍判定命中
