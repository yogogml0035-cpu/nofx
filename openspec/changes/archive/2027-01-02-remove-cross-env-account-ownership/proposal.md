# Proposal

## Why

需求来源：用户原话「请你帮我修复这个报错，这个报错完全不合理啊，我在测试环境的项目怎么还能查到我主分支的项目……这个项目不管是什么分支就应该是独立的啊，不看其他分支的情况和占用账号，agent 只跟当前项目的我绑定的账号状态是否有其他交易员在占用就行了啊」，以及在了解实盘并发风险与 4 个选项后明确拍板：「就按照 4 去做，因为目前就是两套环境而已，后续上线只会有一个环境，这次开发的问题完全是冗余的过度设计和开发，还造成了我现在测试环境和生产环境不能分别测试的冲突和矛盾，请你就按照 4 严格去做，同时还要考虑计划彻底删除该任务完成后完全不需要的旧逻辑和冗余代码，一次性删除旧语义，不做兼容分支、不兼容历史变量和历史操作」。

现状问题：两套部署（8888 主栈 `nofx-main` 与 1188 测试栈 `nofx-dev-offline`）共用 Docker 卷 `nofx-execution` 并启用 `NOFX_EXECUTION_VOLUME` / `NOFX_DEPLOYMENT_ID` 跨环境账户归属锁，导致主栈交易员停机后仍长期把实盘账户标记为 `assigned` 给 `nofx-main`，测试栈普通启动、NOFXi 启动建卡、手动交易及最终 `POST /start` 全部被 `ACCOUNT_HANDOFF_REQUIRED` 拒绝。

本变更**取代**尚未归档的 `fix-start-environment-handoff-precheck`，并按用户明确指令撤销 `account-execution-authority` 的跨环境归属（A2d）语义，一次性彻底删除旧代码、旧环境变量、旧部署命令和旧兼容分支。

## What Changes

- **彻底删除跨环境执行锁卷与账户归属/交接机制（无兼容分支）**：
  - 删除 `accountlock/volume.go` 与 `accountlock/volume_test.go`（`Domain`、`Owner`、`Marker`、`Deployment`、`InitVolume`、`RegisterDeployment`、`ReadMarker`、`Open`、`CheckOwner`、`RecordOwner`、`Handoff`、`SharedVolume`、`NOFX_EXECUTION_VOLUME`、`NOFX_DEPLOYMENT_ID` 全部移除）；仅保留 `ReleaseHeld` 迁入 `accountlock/accountlock.go`。
  - `accountlock.Dir()` 只读取本环境本地锁目录 `NOFX_EXECUTION_LOCK_DIR`，默认 `data/execution-locks`（与本实例数据库并存，环境之间完全独立）。
- **收口 `manager` / `api` / `agent` / `store` / `telegram`**：
  - `manager/account_authority.go` 移除 `ExecutionHandoffRequired`、`OwnerDeployment`、`accountHold.domain`、`checkEnvironmentOwner`、`checkDomainOwner`、`bestEffortOwnerDeployment`、`CheckEnvironmentAssignment`、`beforeRecordOwner`、`recordOwner`、`readOwner`、`restoreOwner`。仅保留单环境进程级 `flock`（`acquireAccountLock` / `releaseAccountLock`）和本库 `account_executions` 占用/世代号裁决（`ACCOUNT_BUSY` / `HANDOVER_REQUIRED` / `ACCOUNT_LOCK_UNAVAILABLE` / `ACCOUNT_IDENTITY_*` / `ACCOUNT_STATE_UNAVAILABLE`）。
  - `api/account_authority.go` 与 `api/handler_trader.go` 移除 `accountHandoffRequiredMessage`、`cleanOwnerDeploymentDisplay`、`ExecutionHandoffRequired` 映射以及 `handleStartContext` 的 `purpose=start` 跨环境预检分支。
  - `agent/proposal_builders.go`、`agent/proposal_executor.go`、`agent/proposal_v2.go`、`agent/workspace_tools.go` 移除 `cleanOwnerDisplayText`、`traderStartEnvironmentBlock`、`ExecutionHandoffRequired`、`ACCOUNT_HANDOFF_REQUIRED`、`account_handoff_required` 及 `checkManualAccountAuthority` 中的跨环境锁卷检查；本库跨用户占用检查（`trading account is held by another user`）和单账户互斥提示（`ACCOUNT_BUSY`）保持不变。
  - `store/result_sanitize.go` 与 `telegram/agent/proposals.go` 移除 `ACCOUNT_HANDOFF_REQUIRED` / `account_handoff_required`。
  - `store/stop_pending.go` 仅更新注释，继续复用 `accountlock.Dir()`（本实例本地 `data/execution-locks`）。
- **清理前端冗余**：
  - `web/src/lib/api/traders.ts` 移除 `getStartContext` 的 `purpose?: 'start'` 参数；`WorkspacePage.tsx` 与 `AITradersPage.tsx` 恢复为 `api.getStartContext(traderId, false)`。
  - `proposalV2Labels.ts` 与 `translations.ts` 移除 `ACCOUNT_HANDOFF_REQUIRED`、`account_handoff_required`、`accountHandoffRequired`。
- **清理部署模板与脚本**：
  - `.env.example`、`docker-compose.yml`、`docker-compose.prod.yml`、`docker-compose.stable.yml`、`docker-compose.isolated.yml`、`docker/deploy/main-compose.yml`、`docker/deploy/dev-offline-override.yml` 移除 `NOFX_DEPLOYMENT_ID`、`NOFX_EXECUTION_VOLUME`、`/execution` 挂载、`execution`/`LockVolume` 卷及仅供跨环境锁验证的 `nofx-peer` 服务。
  - 删除 `scripts/deploy/volume.go` 与 `scripts/iso/lockprobe/`；`scripts/deploy/main.go`、`compose.go`、`selftest.go`、`deploy_test.go` 与 `scripts/iso/{up.sh,common.sh,capture.sh}` 移除 `volume`、`handoff`、`MainDeploymentID`、`DevDeploymentID`、`LockVolume` 与 `nofx-peer`。
- **按 TDD 先红后绿**：先在 `api` 与 `agent` 补齐验证跨环境 `owners/` 与 `NOFX_EXECUTION_VOLUME`/`NOFX_DEPLOYMENT_ID` 不再拦截启动/建卡/手动交易的失败测试并确认断言红灯，再删除旧逻辑并验证全部通过，同时清理已废除的跨环境测试并保留单环境锁、本库 `ACCOUNT_BUSY`、`HANDOVER_REQUIRED` 与 `stop-pending` 回归测试。

### 本次不在范围内

- 不移除单环境同账户互斥锁（`accountlock.AcquireExclusive` / `ACCOUNT_BUSY` / 世代号撤销）、不移除同环境有仓位启动交接确认（`HANDOVER_REQUIRED` / `StartHandoverModal`）、不移除本实例重启保护 `stop-pending`（只是改用本地 `data/execution-locks`）。
- 不改动历史 `docs/adr/`、`openspec/changes/archive/` 或已有 `openspec/changes/fix-start-environment-handoff-precheck/` 记录。
- 不修改或重启 8888 主栈（`main` 分支 `ef9de71e`），不删除 Docker 卷 `nofx-execution`（8888 主栈仍在挂载），不推送 `dev-offline`，不开 PR/MR，不合入 `main`。
- 已知并由用户明确接受的风险：删除跨环境归属校验后，若 8888 与 1188 两套独立栈同时开启并操作同一实盘子账户，系统不再做跨栈互斥拦截，可能发生双栈并发冲突下单。

## Impact

- 影响面：**Go 后端 + web 前端 + 部署模板与运维脚本**。
- 受影响目录：`accountlock/`、`manager/`、`api/`、`agent/`、`store/`、`telegram/agent/`、`web/src/`、`docker-compose*.yml`、`docker/deploy/`、`.env.example`、`scripts/deploy/`、`scripts/iso/`。
- 接口与配置变化：移除 `GET /api/traders/:id/start-context?purpose=start` 特殊预检语义（默认只读行为统一）；移除 `ACCOUNT_HANDOFF_REQUIRED` / `account_handoff_required` 错误码；移除 `NOFX_EXECUTION_VOLUME`、`NOFX_DEPLOYMENT_ID` 环境变量与 `deploy volume` / `deploy handoff` 子命令。
