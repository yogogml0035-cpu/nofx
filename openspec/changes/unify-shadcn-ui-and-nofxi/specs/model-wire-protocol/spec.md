# Spec Delta

## MODIFIED Requirements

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
