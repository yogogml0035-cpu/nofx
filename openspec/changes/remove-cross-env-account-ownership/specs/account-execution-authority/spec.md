# Spec Delta

## REMOVED Requirements

### Requirement: 同一真实账户只有一个自主运行者
**Reason**: 按用户明确决策彻底撤销跨环境共享执行锁卷与账户归属/交接机制（A2d），各部署环境完全独立，不再维护 `NOFX_EXECUTION_VOLUME`、`NOFX_DEPLOYMENT_ID` 或 `ACCOUNT_HANDOFF_REQUIRED`。
**Migration**: 改为下方单环境内同一真实账户只有一个自主运行者的要求，使用本实例锁目录（`NOFX_EXECUTION_LOCK_DIR` 或默认 `data/execution-locks`）与本数据库交易员状态保证独占。

## ADDED Requirements

### Requirement: 同一真实账户在单环境内只有一个自主运行者
系统 SHALL 保证同一环境（同一实例与数据库）内同一真实账户任一时刻最多一名普通或网格交易员持有自主交易资格，涵盖重复配置、多把密钥、网页与助手入口、自动恢复与本实例锁目录（`NOFX_EXECUTION_LOCK_DIR` 或默认 `data/execution-locks`）。系统 MUST NOT 检查其他部署或分支的跨环境账户归属记录、共享执行锁卷或 `NOFX_DEPLOYMENT_ID`，也不得提供 `ACCOUNT_HANDOFF_REQUIRED` 或跨环境显式交接门禁。无法证明本环境独占时禁止冲突交易写入。

#### Scenario: A2a 第二个启动请求被拒绝
- **WHEN** 短线已在该账户运行，用户请求启动同账户的长线
- **THEN** 启动被拒绝并提示当前占用者，短线继续运行且不被停止或替换

#### Scenario: A2b 两个启动请求并发
- **WHEN** 两个请求几乎同时启动同账户的两名交易员
- **THEN** 只有一个成功，另一个收到明确拒绝，账户上最终只有一个自主运行者

#### Scenario: A2c 恢复时发现多个运行标志
- **WHEN** 服务重启后发现同一账户有多个交易员被标记为应运行
- **THEN** 系统先对账并暂停新增风险，提示用户选择保留哪一个，不自动挑选或顶替

#### Scenario: A2d 各部署环境完全独立且忽略遗留跨环境环境变量
- **WHEN** 环境变量中残留 `NOFX_EXECUTION_VOLUME`、`NOFX_DEPLOYMENT_ID` 或目录下存在 `owners/<account_key>.json` 标记为其他部署（如 `nofx-main`）
- **THEN** 本环境的 `GET /api/traders/:id/start-context`、`POST /api/traders/:id/start`、NOFXi `manage_trader` 启动提案与手动交易授权校验 MUST NOT 因跨环境归属返回 `ACCOUNT_HANDOFF_REQUIRED` 或阻止启动；是否占用仅以本环境实时锁与本数据库交易员状态判定
