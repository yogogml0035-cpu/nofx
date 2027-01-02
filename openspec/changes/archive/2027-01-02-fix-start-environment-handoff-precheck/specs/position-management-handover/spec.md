# Spec Delta

## ADDED Requirements

### Requirement: 启动预检意图与只读持仓上下文分离
持仓与启动上下文查询接口 MUST 区分默认只读用途与显式启动预检意图（`purpose=start`）。跨环境归属导致的启动限制 SHALL 仅在显式启动预检意图及最终启动授权时拒绝，MUST NOT 切断默认只读持仓上下文查询对生命周期、限制、保护覆盖和草稿目标重绑信息的提供，也 MUST NOT 因预检拒绝而授予启动或交接确认资格。

#### Scenario: P1 默认只读查询在非归属环境仍返回只读持仓上下文
- **WHEN** 账户归属其他部署 `owner-a`、当前部署为 `peer-b`，前端轮询、持仓表、上下文刷新或草稿重绑请求不带 `purpose`（或非 `start` 值）的 `GET /api/traders/:id/start-context`
- **THEN** 接口返回 HTTP 200 及既有只读上下文结构（含持仓、`account` 等字段），不授予自主运行资格，不触发全局错误 toast

#### Scenario: P2 显式启动预检拒绝时不产生可确认的持仓接管快照
- **WHEN** 账户归属其他部署，用户点击普通启动按钮发起带 `purpose=start` 的启动上下文预检并被拒绝
- **THEN** 接口返回 409 且无有效启动上下文 `context_id`，前端不开持仓交接确认弹窗、不发送 `POST /start`；非归属环境后台默认轮询仍正常返回只读上下文
