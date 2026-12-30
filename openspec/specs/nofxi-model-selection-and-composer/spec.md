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
系统 SHALL 要求 POST /api/agent/tasks 创建普通对话任务时显式接收 model_id，校验归属当前登录用户且 usable 为真，为该任务构造独立客户端。MUST NOT 维护跨请求共享的可变模型客户端、盲选模型或回退到其他用户配置。旧 POST /api/agent/chat 与 /api/agent/chat/stream 下线。

#### Scenario: 同一对话线程中途切换模型继续上下文交流
<!-- N1a -->
- **WHEN** 用户先选 DeepSeek 完成首轮，随后选择 OpenAI 在同一会话追问
- **THEN** 新任务携带 OpenAI 的 model_id，保留历史与经核验焦点，只用所选模型，不改变并发任务或其他用户，重订阅不重新选模

#### Scenario: 请求缺少 model_id 或指定模型不可用时硬性拒绝
<!-- N1b -->
- **WHEN** 创建普通任务未传 model_id，或传入不存在、他人、未启用、无有效凭证或协议非法的模型
- **THEN** 返回 400 MODEL_NOT_CONFIGURED 或 422 MODEL_UNAVAILABLE，不创建任务、不切换模型、不生成关键词兜底回复

#### Scenario: 清空对话命令不依赖模型可用性
<!-- N1c -->
- **WHEN** 无可用模型时点击清空或处理 /clear
- **THEN** 不要求 model_id，不经过普通推理，清理本地和后端对话记忆并使待确认提案失效

### Requirement: 无可用模型时前端锁定交互并直达模型配置
当当前用户没有任何 `usable == true` 的模型时，NOFXi 面板 MUST 锁定文本输入框、禁用发送与快捷提问交互，并在面板中展示明确状态提示及「去配置模型」引导按钮，点击后直接导航至 `/settings?tab=models` 并定位到 AI 模型配置标签页。

#### Scenario: 用户无可用模型时无法在 NOFXi 发起对话并可直达模型页
- **WHEN** 当前用户没有任何可用已启用模型并打开工作台 NOFXi 面板
- **THEN** 输入框与发送按钮处于禁用态，模型选择器提示未配置可用模型，点击「去配置模型」跳转至 `/settings?tab=models` 且直接激活 AI 模型标签页

### Requirement: NOFXi 底部重构为一体化 Composer 且快捷提问仅空态展示
NOFXi SHALL 使用符合 NOFX Flow 的一体白色输入区。顶部单行轻量焦点标签可解绑与恢复，正文自动增高，底栏左侧模型向上展开，右侧蓝色圆形发送按钮生成期间同位停止。快捷提问 MUST 只在空态展示，保留中文输入、快捷键和可见键盘焦点。

#### Scenario: 空对话与进行中对话的底部布局切换
<!-- N2a -->
- **WHEN** 空对话展示建议后发送第一条消息
- **THEN** 快捷提问收起，焦点条显示交易员及策略或币种，选择器向上展开不被裁切，停止按钮只停止当前回复

#### Scenario: 聚焦与长名称
<!-- N2b -->
- **WHEN** 窄屏下用中文输入法组合、确认候选、换行、发送，键盘操作模型和焦点标签
- **THEN** 选词不误发，正文无独立矩形描边，整卡焦点可见，控件键盘焦点清晰，短名可区分、展开见完整配置名及模型名，中英布局均不遮挡

#### Scenario: 解绑与切换
<!-- N2c -->
- **WHEN** 用户解除焦点再恢复，或切换左侧交易员并明确点名另一对象
- **THEN** 解绑时不传焦点，恢复或切换时绑定核实后的新对象，显式目标优先，历史保留，不能把旧确认转到新对象
