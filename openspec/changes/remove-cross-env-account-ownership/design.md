# Design

## Context

此前 `accountlock/volume.go` 引入了跨环境共享执行锁卷、部署注册与账户归属/交接机制（`NOFX_EXECUTION_VOLUME`、`NOFX_DEPLOYMENT_ID`、`ACCOUNT_HANDOFF_REQUIRED`），并在 `fix-start-environment-handoff-precheck` 中新增了 `purpose=start` 与 NOFXi 建卡前归属预检。用户已明确指示彻底删除这一整套跨环境归属设计，不做兼容分支、不保留历史环境变量与历史操作，各运行环境只看本实例锁与本数据库交易员占用。

## Goals / Non-Goals

**Goals:**

- 彻底删除跨环境执行锁卷、部署注册、账户归属、显式交接与 `ACCOUNT_HANDOFF_REQUIRED` / `account_handoff_required` 全链路代码、前端参数/文案、环境变量与部署工具子命令。
- 零兼容分支：忽略并移除 `NOFX_EXECUTION_VOLUME`、`NOFX_DEPLOYMENT_ID`；不保留 `purpose=start` 参数与 `deploy volume` / `deploy handoff`。
- 完整保留单环境安全边界：本实例 `flock`（`NOFX_EXECUTION_LOCK_DIR` 或默认 `data/execution-locks`）、本库 `ACCOUNT_BUSY`、同账户世代号撤销、有持仓启动交接确认 `HANDOVER_REQUIRED`、`stop-pending` 重启保护（随本地锁目录存储）。

**Non-Goals:**

- 不改动 `main` 分支与正在运行的 8888 主栈容器/配置，不删除外部 Docker 卷 `nofx-execution`。
- 不改动历史归档文档与 `docs/adr/`。

## Decisions

### D1 `accountlock` 仅保留单环境进程级 `flock`

- 将 `ReleaseHeld(dir, accountKey string) error` 从 `accountlock/volume.go` 迁入 `accountlock/accountlock.go`。
- 删除 `accountlock/volume.go` 与 `accountlock/volume_test.go`。
- `accountlock.Dir()` 删除 `NOFX_EXECUTION_VOLUME` 分支，只读 `NOFX_EXECUTION_LOCK_DIR`，默认 `data/execution-locks`；删除 `SharedVolume()`。
- `store/stop_pending.go` 无需改逻辑，自动复用 `accountlock.Dir()` 将 `stop-pending/` 写在各自环境的数据目录或 `NOFX_EXECUTION_LOCK_DIR` 下。

### D2 后端执行授权、API、Agent、Store、Telegram 全链路清理

- `manager/account_authority.go`：删除 `ExecutionHandoffRequired`、`OwnerDeployment`、`accountHold.domain`、`checkEnvironmentOwner`、`checkDomainOwner`、`bestEffortOwnerDeployment`、`CheckEnvironmentAssignment`、`beforeRecordOwner`、`recordOwner`、`readOwner`、`restoreOwner`。`acquireExecution`、`lockAndCheckAccount`、`StartHandover`、`restoreOne` 仅执行 `acquireAccountLock` → `checkAccountState` → 数据库事务 `Grant`/`GrantTx`；不再读写任何 `owners/`、`deployments/` 或 marker 文件。
- `api/account_authority.go`：删除 `accountHandoffRequiredMessage`、`cleanOwnerDeploymentDisplay`、`case manager.ExecutionHandoffRequired:`。
- `api/handler_trader.go`：删除 `handleStartContext` 中的 `if c.Query("purpose") == "start"` 分支。
- `agent/proposal_builders.go`：删除 `cleanOwnerDisplayText`、`traderStartEnvironmentBlock` 及其在 `proposeTraderStart` 中的调用。
- `agent/proposal_executor.go` / `agent/proposal_v2.go` / `store/result_sanitize.go` / `telegram/agent/proposals.go`：删除所有 `ExecutionHandoffRequired`、`ACCOUNT_HANDOFF_REQUIRED`、`account_handoff_required` 分支与白名单项。
- `agent/workspace_tools.go`：`checkManualAccountAuthority` 删除 `accountlock.SharedVolume()` + `accountlock.Open` + `domain.CheckOwner` 代码块，保留 `accountKey` 非空检查、本库跨用户占用检查与敞口未知拦截。

### D3 前端清理

- `web/src/lib/api/traders.ts`：`getStartContext(traderId: string, silent?: boolean)` 移除 `purpose?: 'start'`。
- `web/src/pages/WorkspacePage.tsx` 与 `web/src/components/trader/AITradersPage.tsx`：移除第三参数 `'start'`。
- `web/src/components/workspace/proposalV2Labels.ts` 与 `web/src/i18n/translations.ts`：删除 `ACCOUNT_HANDOFF_REQUIRED`、`account_handoff_required`、`accountHandoffRequired` 条目。

### D4 配置、环境变量与 Docker Compose 清理

- `.env.example`：移除 `NOFX_DEPLOYMENT_ID` 与 `NOFX_EXECUTION_VOLUME`（**需同步**，作为环境变量唯一模板）。
- `docker-compose.yml`、`docker-compose.prod.yml`、`docker-compose.stable.yml`：移除 `execution:/execution`、顶层 `volumes.execution`、`NOFX_DEPLOYMENT_ID` 与 `NOFX_EXECUTION_VOLUME`。
- `docker-compose.isolated.yml`：移除 `nofx-peer` 服务以及 `nofx` 的 `NOFX_DEPLOYMENT_ID`、`NOFX_EXECUTION_VOLUME` 和 `/execution` 挂载。
- `docker/deploy/main-compose.yml`、`docker/deploy/dev-offline-override.yml`：移除 `NOFX_DEPLOYMENT_ID`、`NOFX_EXECUTION_VOLUME`、`{{.LockVolume}}:/execution` 与 `volumes.{{.LockVolume}}`。
- `scripts/deploy/`：删除 `volume.go`；`main.go` 移除 `volume` 与 `handoff` 命令；`compose.go` 移除 `MainDeploymentID`、`DevDeploymentID`、`LockVolume` 字段与 flags（保留 `checkHarnessIsolation`）；`selftest.go` 与 `deploy_test.go` 移除对应自测与单测。
- `scripts/iso/`：删除 `scripts/iso/lockprobe/`；`up.sh`、`common.sh`、`capture.sh` 移除 `EXEC_DIR`/`deploy volume init`/`nofx-peer`。
- 仓外渲染配置 `/Users/hsikey/Trading/nofx/.nofx-local/dev-offline/compose.override.yml`：从更新后的模板重新渲染（只更新 1188 测试栈 override，保留现有数据卷 `nofx-dev-offline_data`、Harness 卷与证书路径；不动 8888 `.nofx-local/compose.yml`），随后在 `feat/2026_1230_nofx-shadcn-ui` worktree 执行 `COMPOSE_PROJECT_NAME=nofx-dev-offline BUILD_SHA=<新提交SHA> make up` 重建 1188。

## Risks / Trade-offs

- [两套独立栈同时运行同一实盘账户不再互斥] → 用户已在明确知情后选择方案 4；后续上线仅单环境运行，且同一环境内部仍由本实例 `flock` + `account_executions` 保障单账户单自主运行者。
- [存量 `stop-pending` 迁移] → 已核实 1188 的 `/execution/stop-pending/6033e1f3…/` 为空，切换至本地 `data/execution-locks` 不丢失任何未决停止标记。
- [已废弃的历史提案卡显示] → 历史上已冻结的 `failed` 卡若带 `ACCOUNT_HANDOFF_REQUIRED`，前端仍可按通用兜底展示（不崩溃）；不保留专门旧文案映射。

## Migration Plan

无需数据库迁移。在 `feat/2026_1230_nofx-shadcn-ui` 提交后重建 1188 测试栈；回滚只需回退本次提交并用原 SHA 恢复 `.nofx-local/dev-offline/compose.override.yml`（外部卷 `nofx-execution` 未删除）。
