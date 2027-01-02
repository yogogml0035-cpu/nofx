# Spec Delta

## ADDED Requirements

### Requirement: 跨环境归属在启动预检与建卡前明示
当部署挂载共享执行锁卷且真实账户归属其他部署或已交接给其他部署时，系统 SHALL 在显式启动预检意图（`purpose=start`）和 NOFXi 启动建卡前拒绝，并在用户/模型可见原因前 240 字符内指明可核实的归属部署或交接接收方标识、说明本次未启动并给出真实可行路径。归属检查本身零写卷（不注册部署、不改归属文件）、不获取或释放 flock、不触发显式交接。归属检查无法可靠执行（卷标记无效或部署 ID 为空）时 MUST 按锁不可用（`ACCOUNT_LOCK_UNAVAILABLE`）失败关闭，不得误报为交接码或放行建卡。

#### Scenario: S1 显式启动预检意图拒绝非归属环境且零写卷
- **WHEN** 账户在共享卷上 `assigned` 给 `owner-a`，当前 `NOFX_DEPLOYMENT_ID` 为 `peer-b`（甚至 `peer-b` 尚未在卷 `deployments/` 预登记），用户请求 `GET /api/traders/:id/start-context?purpose=start`
- **THEN** 返回 HTTP 409，`code` 为 `ACCOUNT_HANDOFF_REQUIRED`，`error` 含 `owner-a` 并说明本次未启动；响应不含可用于持仓确认启动的 `context_id`，不授予执行资格；共享卷 `deployments/` 与 `owners/` 文件清单及内容前后不变，flock 未被预检占用

#### Scenario: S2 NOFXi 建卡前拒绝且模型可见工具出口含归属标识
- **WHEN** 交易员交易所配置已持久化 `AccountKey` 且归属为 `owner-a`，当前部署为 `peer-b`，用户通过 NOFXi Web 助手任务工具出口请求 `manage_trader`（`action: "start"`）
- **THEN** 工具结果载荷 JSON 含 `code` 为 `ACCOUNT_HANDOFF_REQUIRED`、`error` 前 240 字符内含 `owner-a` 及「本次未启动、未生成确认卡/请前往归属环境或显式交接」语义，且不含 `pending_confirmation`；数据库不新增提案行、`agent_task_events` 不新增 `action_proposal` 事件、交易员 `desired_state` 与 `is_running` 保持停止；工具原始结果另含 `blocked: true` 与 `owner_deployment`

#### Scenario: S3 已释放但交接给第三方的提示指向真实接收方
- **WHEN** 归属记录 `state` 为 `released`（原归属 `owner-a`），同卷交接记录 `to` 为 `owner-c`（非空且不等于当前部署 `peer-b`）
- **THEN** `purpose=start` 预检与 NOFXi 建卡前预检均拒绝，`error` 指明交接接收环境 `owner-c`（而非误指旧释放方 `owner-a`）并说明本环境不能直接启动

#### Scenario: S4 共享锁卷不可用时不误报交接码
- **WHEN** 配置了 `NOFX_EXECUTION_VOLUME` 但目录无有效卷标识文件，或 `NOFX_DEPLOYMENT_ID` 为空
- **THEN** `purpose=start` 预检返回 HTTP 503 且 `code` 为 `ACCOUNT_LOCK_UNAVAILABLE`（不是 `ACCOUNT_HANDOFF_REQUIRED`）；NOFXi 建卡前拒绝返回 `code` 为 `ACCOUNT_LOCK_UNAVAILABLE` 且不含 `owner_deployment`，不生成确认卡

#### Scenario: S5 归属本环境或无共享卷或已显式交接给本环境时放行
- **WHEN** 未配置 `NOFX_EXECUTION_VOLUME`，或账户无归属记录、归属记录为本部署 `peer-b`、`CheckOwner` 放行（含 `released` 给本部署或无第三方 `to`），或操作员已显式交接给 `peer-b`
- **THEN** `purpose=start` 预检返回 200，NOFXi 正常生成一张启动确认卡（不提前启动交易员）

#### Scenario: S6 最终 REST 启动授权拒绝也点名归属环境
- **WHEN** 账户归属部署 `owner-a`，当前部署为 `peer-b`，请求直接调用 `POST /api/traders/:id/start`
- **THEN** 返回 HTTP 409、`code` 为 `ACCOUNT_HANDOFF_REQUIRED`，`error` 含 `owner-a` 并说明本次未启动；交易员的运行意愿与运行状态均保持停止

#### Scenario: S7 存量 pending 卡与建卡后归属变化的确认仍走原子终态失败契约
- **WHEN** 一张启动确认卡在建卡时通过预检（或建于预检上线前）后，账户归属被改为 `owner-a`，用户点击该卡确认（含 `AccountKey` 原本为空、只读轮询回填后再确认的情形）
- **THEN** 确认流程在运行授权阶段被拒绝并落 `failed` 终态，接口经既有提案错误写出返回 HTTP 409、`code` 为 `ACCOUNT_HANDOFF_REQUIRED`（而非 `400 PROPOSAL_VALIDATION_FAILED`），提案保留非空刷新范围，重复确认幂等返回原失败结果，交易员不被启动；已在此前落 `failed` 的历史卡保持原冻结结果
