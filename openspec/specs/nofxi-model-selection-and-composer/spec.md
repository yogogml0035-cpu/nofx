# nofxi-model-selection-and-composer Specification

## Purpose

定义 NOFXi 显式模型选择与同会话热切换、前后端一致的无可用模型硬门禁、per-request 客户端隔离，以及一体化底部 Composer 交互契约。

## Requirements

### Requirement: NOFXi 模型列表与可用性判定前后端同源
系统 SHALL 在 `GET /api/models` 响应中为每条模型配置返回与后端执行门禁完全一致的可用性状态（`usable`：属于当前用户、已启用、具备有效凭证且声明了合法的 `api_protocol`）；NOFXi 前端模型选择器 MUST 仅展示当前用户 `usable == true` 的模型，且按用户 ID 将上次选中的 `model_id` 持久化于浏览器本地存储。

#### Scenario: 仅列出已启用且带可用凭证的模型并记忆上次选择
- **WHEN** 当前用户配置了 2 个 `usable == true` 模型（DeepSeek、OpenAI）和 1 个未启用模型（Claude），用户在 NOFXi 中选择 OpenAI 后刷新页面
- **THEN** 模型选择器仅显示 DeepSeek 与 OpenAI，且刷新后默认恢复选中 OpenAI

#### Scenario: 上次记住的模型被禁用或删除后自动回落
- **WHEN** 用户之前在 NOFXi 中选中的模型随后在配置页被禁用或删除，但仍有其他 `usable == true` 模型可用
- **THEN** 工作台同步模型列表后自动回落到首个可用模型，不卡死在失效的 `model_id`

### Requirement: NOFXi 聊天接口强制绑定并热切换请求级模型
系统 SHALL 要求 `POST /api/agent/chat` 与 `POST /api/agent/chat/stream` 在处理普通对话消息时显式接收 `model_id`，校验其归属当前登录用户且 `usable == true`，并为该次请求构造独立的 AI 客户端经请求上下文传递；后端 MUST NOT 维护跨请求共享的可变模型客户端、按更新时间盲选模型或跨用户回退至 `default` 用户的模型配置。

#### Scenario: 同一对话线程中途切换模型继续上下文交流
- **WHEN** 用户先选用 DeepSeek 在 NOFXi 中完成第 1 轮提问，随后在底部选择器切换为 OpenAI 并在同一会话发送第 2 轮追问
- **THEN** 第 2 轮请求携带 OpenAI 的 `model_id`、保留既有对话历史与焦点上下文，且后端仅使用该 OpenAI 模型完成推理，不清空聊天记录也不污染并发请求

#### Scenario: 请求缺少 model_id 或指定模型不可用时硬性拒绝
- **WHEN** 客户端向 `/api/agent/chat` 或 `/api/agent/chat/stream` 发送普通消息时未传 `model_id`，或传入的模型不存在、不属于当前用户、未启用或缺少凭证
- **THEN** 后端直接返回明确的 `400` 或 `422` 错误码（`MODEL_NOT_CONFIGURED` 或 `MODEL_UNAVAILABLE`），不静默切换到其他模型，也不返回旧版无模型关键词兜底文案

#### Scenario: 清空对话命令不依赖模型可用性
- **WHEN** 用户在无可用模型状态下点击清空对话按钮或发送 `/clear`
- **THEN** 系统仍正常清理本地与后端对话记忆及待确认提案，不因缺少 `model_id` 失败

### Requirement: 无可用模型时前端锁定交互并直达模型配置
当当前用户没有任何 `usable == true` 的模型时，NOFXi 面板 MUST 锁定文本输入框、禁用发送与快捷提问交互，并在面板中展示明确状态提示及「去配置模型」引导按钮，点击后直接导航至 `/settings?tab=models` 并定位到 AI 模型配置标签页。

#### Scenario: 用户无可用模型时无法在 NOFXi 发起对话并可直达模型页
- **WHEN** 当前用户没有任何可用已启用模型并打开工作台 NOFXi 面板
- **THEN** 输入框与发送按钮处于禁用态，模型选择器提示未配置可用模型，点击「去配置模型」跳转至 `/settings?tab=models` 且直接激活 AI 模型标签页

### Requirement: NOFXi 底部重构为一体化 Composer 且快捷提问仅空态展示
NOFXi 底部交互区 SHALL 收口为单一 Composer 容器：顶部为单行紧凑焦点上下文条（展示当前焦点交易员与策略或活跃币种，提供轻量解绑与恢复操作），中间为文本输入区，内嵌底部工具栏左侧为向上展开的紧凑模型选择器、右侧为发送或停止按钮；快捷提问建议 MUST 仅在空对话状态下展示，一旦产生消息即自动收起。

#### Scenario: 空对话与进行中对话的底部布局切换
- **WHEN** 用户打开一个空对话的 NOFXi 面板，随后发送第一条消息
- **THEN** 空对话时在空态引导下方展示快捷提问芯片；发送第一条消息后快捷提问区自动收起，底部仅保留单行紧凑焦点条、一体化输入卡片及内嵌底部工具栏，且模型下拉菜单向上展开不被视口底部裁切
