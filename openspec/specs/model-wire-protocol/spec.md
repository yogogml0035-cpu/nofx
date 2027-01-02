# model-wire-protocol Specification

## Purpose

将模型通信协议（`api_protocol`）提升为模型配置的一等字段，提供完整的无状态 OpenAI Responses API 通信实现与热重载能力，并彻底取消 `reasoning_effort` 的静默降级截断。

## Requirements

### Requirement: 模型配置显式持久化并校验通信协议
系统 SHALL 为每条 `ai_models` 记录持久化显式 `api_protocol` 字段，合法值仅限 `openai_responses`、`openai_chat_completions` 与 `anthropic_messages`。新建、更新或迁移存量模型记录时 MUST 按厂商赋予明确默认值（`openai` 默认 `openai_responses`，`claude` 固定 `anthropic_messages`，其余厂商默认 `openai_chat_completions`），运行时 MUST NOT 依赖空值兜底或按 provider 名称猜测协议。

#### Scenario: 存量数据库升级一次性回填通信协议
- **WHEN** 升级后的后端启动并打开已存在旧 `ai_models` 记录的 SQLite 或 PostgreSQL 数据库
- **THEN** 系统自动添加 `api_protocol` 列并一次性回填默认值：`openai` 行写为 `openai_responses`，`claude` 行写为 `anthropic_messages`，其余厂商行写为 `openai_chat_completions`

#### Scenario: 非法通信协议或 Claude 跨协议配置被拒绝
- **WHEN** 客户端通过 `PUT /api/models` 或 Agent `manage_model_config` 提交未知的 `api_protocol`，或尝试将 `claude` 模型的 `api_protocol` 设置为非 `anthropic_messages`
- **THEN** 系统返回 `400` 校验错误且不修改数据库中的原有配置

#### Scenario: 非 Claude 模型在配置弹窗中切换通信协议并热重载运行中交易员
- **WHEN** 用户在模型配置表单中将某个非 Claude 模型（如 `openai` 或 `deepseek`）的 `api_protocol` 在 `openai_responses` 与 `openai_chat_completions` 之间切换并保存
- **THEN** 新协议落库持久化，`GET /api/models` 返回更新后的 `api_protocol`，且绑定该模型的运行中交易员在无需重启服务的情况下热重载为新协议客户端

### Requirement: 完整支持无状态 OpenAI Responses API 通信
系统 SHALL 在 `api_protocol == openai_responses` 时以无状态模式（`store: false`）向 `<base_url>/responses`（若配置 URL 末尾带 `#` 则保持完整 URL）发送请求，完整覆盖纯文本调用、结构化请求、多轮 function calling 以及 SSE 流式输出，并将上游响应、截断状态与 Token 用量映射为统一的内部响应模型。

#### Scenario: Responses API 带工具与思考强度执行多轮函数调用
- **WHEN** 决策循环 Harness 或 NOFXi 使用 `api_protocol == openai_responses` 模型发起带 `tools`、`tool_choice: "auto"` 与 `reasoning.effort` 的请求，并在收到 `function_call` 输出项后携带 `function_call` 与 `function_call_output` 继续下一轮
- **THEN** 请求使用 `instructions`、`input`、扁平 `tools` 定义、`max_output_tokens` 与 `reasoning: {"effort": "<level>"}`，多轮工具调用均成功完成并正确提取最终文本、请求 ID 以及 `input_tokens`/`output_tokens`/`reasoning_tokens`/`cached_tokens` 用量明细

#### Scenario: Responses API 修复轮禁用工具与截断判定
- **WHEN** 决策循环 Harness 使用 `openai_responses` 模型发起 `tool_choice: "none"` 的格式修复轮，或上游返回 `status: "incomplete"` 且 `incomplete_details.reason == "max_output_tokens"` 且无可见正文或工具调用
- **THEN** 修复轮正确透传 `tool_choice: "none"` 与扁平 `tools`；发生无正文截断时返回明确的输出预算截断错误，与既有预算诊断语义一致

#### Scenario: Responses API 流式 SSE 增量读取与大事件兼容
- **WHEN** 调用方通过流式接口请求 `openai_responses` 模型并接收 `response.output_text.delta` 与大于 64KB 的 `response.completed` SSE 事件
- **THEN** 系统持续向回调推送累计增量文本，正常解析 `response.completed` 中的最终用量，不触发 scanner token 超长失败

### Requirement: 思考强度五档原样透传且禁止静默降级
系统 SHALL 将用户配置的五档 `reasoning_effort`（`low`、`medium`、`high`、`xhigh`、`max`）按当前协议原样发送给上游（`openai_responses` 发送 `reasoning.effort`，`openai_chat_completions` 发送 `reasoning_effort`，`anthropic_messages` 映射为扩展思考预算），MUST NOT 按 provider 将 `xhigh` 或 `max` 静默降级或封顶为 `high`。上游拒绝时 MUST 保留错误事实和强度，不自动降低强度、切模型或换协议重试。用户可见响应和告警只给可核实的业务原因及安全诊断标识。

#### Scenario: Responses 与 Chat Completions 均原样发送 xhigh 与 max
- **WHEN** 用户为 `openai` 模型配置 `reasoning_effort = "max"`（或 `"xhigh"`）并发起推理请求
- **THEN** `openai_responses` 请求体携带 `reasoning.effort = "max"`（或 `"xhigh"`），`openai_chat_completions` 请求体携带 `reasoning_effort = "max"`（或 `"xhigh"`），不被静默改写为 `"high"`

#### Scenario: 上游网关拒绝某协议下的特定思考强度时直接暴露错误
- **WHEN** 用户在 `openai_chat_completions` 模式下对不支持 `max` 的上游模型发送 `reasoning_effort = "max"`，并收到上游 HTTP 400 且错误结构明确指出该强度参数不受支持
- **THEN** 保留失败及上游拒绝事实，界面显示不支持该强度的业务原因，错误详情仅含可公开且实际存在的错误码、操作号；上游原文脱敏后限受控诊断，原请求只发一次

#### Scenario: M1 不明原因与模型受限告警不得猜测或透传原文
- **WHEN** 上游在 `reasoning_effort = "max"` 时返回提及 `max_tokens`/`context_length` 的 HTTP 400、未分类 400、含内部地址的错误，或模型能力变更触发受限停机告警
- **THEN** 提及 `max_tokens`/`context_length` 或未分类 400 报告通用调用失败而不误判为强度不支持；模型配置、工作台、卡片、助手、工具、回放、缓存和 Telegram 均不出现上游原文、敏感参数或内部运行态字段，缺少安全标识时无空详情入口

#### Scenario: M2 切换语言与故障追问
- **WHEN** 模型拒绝请求后切换语言，再问助手刚才失败的原因
- **THEN** 错误展示和追问以同一业务事实为依据。切语言本身不产生推理，用户发起的新问题不重放失败请求，诊断查询不能将原始错误交给助手
