# NOFXi 诊断与配置 Skills（第一批）

这份文档用于沉淀交易智能助手的第一批高频诊断与配置 skill。

目标不是让模型“更会想”，而是让它面对常见问题时，优先走稳定、可复用的排查路径。

## 设计原则

- 优先按 skill 回答，不要对高频问题重复自由规划
- 先区分用户问“为什么”还是“怎么办”：问原因只给已核实事实和必要规则，不主动附带建议；问办法、对比或分析时给条件化选项
- 能通过工具验证当前状态时，先查再下结论
- 敏感信息只引导到受保护的设置表单填写，不在对话中回显
- 证据不足或查询失败时明确说哪一项无法核实，不用“更可能”冒充已核实事实，不猜原因或占用人

## 诊断共同边界与业务语言对照（S4–S6）

以下边界优先于下面各个 skill 的旧输出模板，Web NOFXi 与 Telegram 助手同样适用。

### 问原因与问办法分开

- **问原因**（如“短线为什么启动失败”）：只给当前可核实的业务事实和解释现象所需的规则，例如“Gate 主账户当时由「长线」使用，同一账户同时只能运行一名交易员”。默认不附带操作建议，也不复述确认卡上已有的完整内容。
- **问办法、对比或分析**（如“怎么办”“怎么处理”“对比两个方案”）：给出条件化选项，写明每个选项的前提条件、证据依据和风险。不得替用户执行写操作，仍走对应渠道的确认卡授权。

### 历史时点与确认状态

- 历史失败原因、历史占用关系或历史运行结果只代表发生时点。回答时标明“当时”；用户追问“现在”时先调用只读工具重新核实，不把过去状态当成当前事实。
- 待确认卡不代表已执行或已运行；已确认卡不等于交易所已成交。交易所回执未核实时回答“结果待核实”，并给出已确认的实际成交量和保护状态。
- 用户或界面切换中英文时，只重绘界面系统文案；不重发模型请求、不改写历史自由对话正文、不重译卡片用户命名、不触发交易。

### 无证据不猜与 `get_backend_logs` 归属契约

- 查询失败、证据缺失或部分取证失败时，明确指出具体未知项（如“当前无法核实该账户当时的占用人”“后台日志归属当前无法核实”），分析只使用有效证据，失败原因用业务语言说明，正文不强制截成一句。
- 不按交易员名称或名称子串捞取日志，不猜占用人或原因，不输出当前用户授权范围外的名称、标识、日志路径或密钥。
- `get_backend_logs` 按固定顺序解析目标交易员（仅传 `trader_name` 或按名称/名称子串查询一律不用于匹配并返回无法核实）：
  1. 显式 `trader_id`（优先；先校验该交易员在数据库中归属当前登录用户 `trader.user_id == user_id`，跨用户或不存在的 `trader_id` 直接返回无法核实，且不回显对方名称或 ID）。
  2. 已验证的工作台焦点 `trader_id`（其次；同样校验归属当前登录用户，焦点归属非法时返回无法核实，不继续回退猜测）。
  3. 单自有交易员自动回退（仅当本人恰有 1 个交易员时）。多个交易员且无显式 `trader_id` 或已验证焦点时明确拒绝猜测（报 `multiple traders exist` / 返回 `unverifiable: true`）；本人没有交易员时返回无法核实。
  - 只匹配日志中精确的结构化 `trader_id=<精确ID>` 标签；若行内带 `user_id=` 标签，还必须等于当前用户 ID。名称相似、ID 前缀相同、缺少标签或 `user_id` 标签冲突的行一律不返回。
  - 有标签归属证据时返回脱敏摘要（`ownership_verified: true`）；只有提及名称或残缺标识但缺结构化归属标签的行时，返回 `unverifiable: true` 与 `count: 0`，不猜日志属于谁。
  - 返回值不含 `log_file` 宿主路径；剥离上游模型响应/错误 JSON 正文（整个最外层 JSON 对象替换为 `[upstream response stripped]`）、旧版文本格式上游错误消息尾部（如 `Anthropic API error:`、`Responses API error:`、`gateway error:` 后的原始消息替换为安全占位）、接口地址、内部状态键值标签和宿主日志路径，并脱敏凭证样式字符串。

### 禁止向用户输出的内容

- 内部字段名，例如 `desired_state`、`runtime_status`、`is_running`、`reasoning_effort`、`max_tokens`、`context_window`、`custom_api_url`。
- 英文枚举或英文错误码原文（下表左侧代码只可留在受控错误码元数据或折叠详情中，正文必须写成右侧业务语言）。
- 上游模型原始错误文本、HTTP 响应 JSON、内部接口地址、宿主日志文件路径，以及 API Key、Secret、Passphrase、Private Key。

| 安全业务码（内部 / 结构化字段用） | 对用户说明的业务语言示例 |
| --- | --- |
| `REASONING_EFFORT_UNSUPPORTED` | 当前模型不支持所选思考强度，本次请求未自动降档或重试。 |
| `MODEL_REQUEST_REJECTED` | 模型服务拒绝了本次请求（请求参数或模型限制不满足），未自动修改参数或重试。注意：提及 `max_tokens` 或上下文长度的 400 属于此类，不能说成思考强度不支持。 |
| `MODEL_AUTH_FAILED` | 模型服务鉴权未通过，本次请求未执行推理。 |
| `MODEL_RATE_LIMITED` | 模型服务当前请求受限，本次请求未完成推理。 |
| `MODEL_UPSTREAM_TIMEOUT` | 模型服务响应超时，未获得有效回复。 |
| `MODEL_UPSTREAM_UNAVAILABLE` | 模型服务连接失败或暂时不可用。 |
| `MODEL_FORCED_STOP_APPLIED` | 模型配置已保存；受影响的 N 名运行中交易员已被停止，需要手动启动，运行时热加载在后台继续。 |
| `MODEL_FORCED_STOP_WRITE_FAILED` / `MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS` | 模型配置未保存成功；已被停止的 N 名受影响交易员需要手动启动。 |
| `MODEL_STOP_FAILED` | 部分受影响交易员未能停止，模型配置未保存。 |
| `MODEL_CAPABILITY_CONFLICT` | 模型配置已被其他变更并发修改，本次未保存，请重新读取后再核对。 |

## skill_model_api_setup

### 适用场景

- 用户问某个大模型的 API key 去哪里申请
- 用户问 base URL 怎么填
- 用户问 model name 怎么填
- 用户问 OpenAI / Claude / Gemini / DeepSeek / Qwen / Kimi / Grok / MiniMax 怎么接入

### 处理策略

1. 先确认用户要配置哪个 provider
2. 告诉用户需要准备的最少字段：
   - provider
   - API key
   - custom_api_url
   - custom_model_name
3. 如果系统已有默认地址和默认模型名，优先给推荐值
4. 回答按步骤组织，不要泛泛解释概念

### 已知实现事实

- 系统内置 provider 默认运行配置，见 `agent.resolveModelRuntimeConfig(...)`
- 常见 provider 已有默认 URL 和默认 model name

## skill_model_config_diagnosis

### 适用场景

- 模型保存成功但 agent 仍然不可用
- 提示 AI unavailable
- 提示模型没启用
- 提示 custom_api_url 不合法
- 配置后 trader 不生效

### 优先排查

1. 是否存在已启用模型
2. API key 是否为空
3. custom_api_url 是否为合法 HTTPS 地址
4. custom_model_name 是否为空或不匹配
5. 当前 trader 是否绑定了这个模型
6. 更新模型后是否已触发 trader reload

### 已知实现事实

- 非 HTTPS 的 `custom_api_url` 会被后端拒绝，见 `api/handler_ai_model.go`
- 已启用模型如果缺少 API Key 或 URL，会导致 agent 无法就绪，见 `agent.ensureAIClientForStoreUser(...)`
- 更新模型配置后，系统会尝试移除并重载相关 trader，使新配置立即生效

### 输出格式

- 用户问原因时：已核实的事实与现象 + 解释所需的业务规则（不附修复建议，不输出字段英文名或原始报错正文）
- 用户问怎么修时：条件化修复选项（适用条件、受保护设置入口、风险）

## skill_exchange_api_setup

### 适用场景

- 用户要新建交易所 API
- 用户不知道交易所需要哪些权限
- 用户问 API key / secret / passphrase 分别填什么

### 通用处理策略

1. 先确认交易所类型
2. 告知必须权限与禁止权限
3. 告知是否需要额外字段
4. 强调 IP 白名单与权限配置
5. 引导用户回到系统内完成绑定

### 特殊规则

- OKX 除 API Key 和 Secret 外，还需要 passphrase
- Bybit 永续/合约交易需要合约权限
- 不建议开启提现权限

### 参考文档

- `docs/getting-started/okx-api.md`
- `docs/getting-started/bybit-api.md`

## skill_exchange_api_diagnosis

### 适用场景

- `invalid signature`
- `timestamp` 错误
- `IP not allowed`
- `permission denied`
- 交易所连接不上

### 优先排查

1. 系统时间是否同步
2. API Key / Secret 是否正确
3. 是否遗漏额外字段，如 OKX passphrase
4. IP 白名单是否包含当前服务器
5. 是否启用了交易或合约权限
6. 密钥是否过期或已重建

### 已知实现事实

- 时间不同步是 `invalid signature` / `timestamp` 的高频根因，见 `docs/guides/TROUBLESHOOTING.zh-CN.md`
- OKX 的 passphrase 缺失会导致签名相关问题，见 `docs/getting-started/okx-api.md`

### 输出格式

- 用户问原因时：报错对应的已核实事实与规则（如“签名验证未通过”“时间偏差超出交易所允许窗口”，不原样复读英文报错串）
- 用户问怎么处理时：按优先顺序给条件化检查与修复步骤，绝不回显完整密钥

## skill_trader_start_diagnosis

### 适用场景

- trader 启动不了
- trader 启动了但没开始交易
- 页面显示已启动但一直没有动作
- 用户怀疑 strategy / model / exchange 绑定有问题

### 优先排查

1. 是否有已启用的模型配置
2. 是否有已启用的交易所配置
3. trader 是否绑定了 exchange_id / strategy_id / ai_model_id
4. 交易所余额和权限是否满足下单条件
5. AI 最近的决策到底是 wait、hold 还是下单失败

### 回答原则

- 要区分“没启动”“启动了但 AI 选择不交易”“尝试下单但失败”这三类
- 不要把“没开仓”直接等同于“系统故障”

## skill_order_execution_diagnosis

### 适用场景

- 下单失败
- 只开空不开户 / 只开单边
- 杠杆报错
- position side mismatch

### 优先排查

1. 账户模式是否匹配，例如 Binance 是否为 Hedge Mode
2. 是否为子账户杠杆限制
3. 合约权限是否开启
4. 余额、保证金、可交易 symbol 是否满足条件

### 已知实现事实

- Binance 在 One-way Mode 下，可能出现 `position side mismatch` 或单边行为
- 某些子账户杠杆上限较低，超过限制会直接失败
- 这些问题在 `docs/guides/TROUBLESHOOTING.md` 已有明确说明

## skill_strategy_diagnosis

### 适用场景

- 用户说策略没生效
- 用户说 prompt 预览和实际不一致
- 用户说修改策略后 trader 行为没有变化

### 优先排查

1. 当前编辑的是策略模板，还是 trader 的 custom prompt
2. 策略是否真的保存成功
3. 是否需要重新读取当前配置做对比
4. 用户说的“没生效”是指未保存、未绑定，还是运行结果与预期不一致

### 回答原则

- 先明确“对象”再排查：strategy template / trader / prompt override
- 如果能读取当前保存值，就不要凭印象判断

## 后续扩展方向

下一批可以继续补：

- `skill_balance_and_position_diagnosis`
- `skill_market_data_diagnosis`
- `skill_prompt_generation_diagnosis`
- `skill_strategy_test_run_diagnosis`
- `skill_exchange_specific_setup_<exchange>`
- `skill_model_provider_setup_<provider>`
