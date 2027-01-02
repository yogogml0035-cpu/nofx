# Tasks

## 1. TDD 失败测试先行（黑盒断言）

- [x] 1.1 在 `api/start_context_environment_handoff_test.go` 与 `agent/start_environment_handoff_test.go` 编写黑盒回归测试（仅调用既有公开入口，直接写遗留 marker/owner JSON 不依赖被删符号）：验证配置 `NOFX_EXECUTION_VOLUME`、`NOFX_DEPLOYMENT_ID=nofx-dev-offline` 且 `owners/<account_key>.json` 标记 `assigned` 给 `nofx-main`（及缺失 marker 空 deployment id）时，修复前 5 个子测试全部失败于目标断言（`api`: `409 ACCOUNT_HANDOFF_REQUIRED`、`503 ACCOUNT_LOCK_UNAVAILABLE`；`agent`: `code: "ACCOUNT_HANDOFF_REQUIRED"` 且无提案行、`trading account is not assigned to this environment: ... assigned to nofx-main`）。

## 2. 彻底删除跨环境归属与共享锁卷逻辑

- [x] 2.1 删除 `accountlock/volume.go`、`accountlock/volume_test.go`，将 `ReleaseHeld` 迁入 `accountlock/accountlock.go`，`Dir()` 仅保留 `NOFX_EXECUTION_LOCK_DIR` 与 `data/execution-locks`。验证：`ok nofx/accountlock 0.013s`。
- [x] 2.2 清理 `manager/`（删除 `account_environment_assignment_test.go`、`account_lock_release_test.go`，更新 `account_authority.go`、`account_lock_stale_revoke_test.go`、`final_go_test.go`、`recovery_test.go`、`stop_test.go`、`trader_protection_runtime_static_fix_test.go`）。验证：`ok nofx/manager 52.621s`。
- [x] 2.3 清理 `api/`、`agent/`、`store/`、`telegram/agent/`（删除 `api/account_authority_environment_test.go` 与旧跨环境拒绝测试，保留并验证单环境 `ACCOUNT_BUSY` / `HANDOVER_REQUIRED` / `stop-pending` / 跨用户手动交易拒绝，以及 1.1 回归测试全部转绿）。验证：`ok nofx/api 122.287s`、`ok nofx/agent 109.569s`、`ok nofx/store 100.101s`、`ok nofx/telegram/agent 46.647s`，且 `-v -run TestCrossEnvironmentOwnershipIgnored` 5/5 子测试通过。
- [x] 2.4 清理 `web/`（移除 `purpose?: 'start'`、`ACCOUNT_HANDOFF_REQUIRED`、`account_handoff_required`、`accountHandoffRequired` 并同步测试）。验证：`vitest run` 113 文件 1113/1113 通过，`npm run build` 成功（7.33s）。

## 3. 清理部署配置与脚本

- [x] 3.1 清理 `.env.example`、`docker-compose*.yml`、`docker/deploy/*.yml`、`scripts/deploy/`（删除 `volume.go`、`volume`/`handoff` 子命令及模板变量，清理 `update.go` 的 `nofx-peer` 判断）和 `scripts/iso/`（删除 `lockprobe/` 与 `nofx-peer`/共享锁卷）。验证：`make infra-check` 9/9 通过、`ok nofx/scripts/deploy 0.009s`。

## 4. 全量门禁、提交与重建 1188

- [x] 4.1 `openspec validate remove-cross-env-account-ownership --strict` 与 `openspec validate --all --strict --no-interactive` 14/14 通过；`./scripts/go test -count=1 ./...` 全部包通过；`./scripts/go build -o /dev/null .`、`./scripts/go build -o /dev/null ./cmd/harness` 与 `npm --prefix web run build` 通过；全局 grep 确认业务代码无遗留跨环境引用。
- [ ] 4.2 在 `/Users/hsikey/Trading/nofx-wt/feat-2026_1230_nofx-shadcn-ui` 提交改动，重新渲染 `/Users/hsikey/Trading/nofx/.nofx-local/dev-offline/compose.override.yml`（移除 `NOFX_DEPLOYMENT_ID`、`NOFX_EXECUTION_VOLUME` 与 `nofx-execution:/execution`，更新镜像 tag 为新 SHA，不动 8888），执行 `COMPOSE_PROJECT_NAME=nofx-dev-offline BUILD_SHA=<新SHA> make up` 重建 1188 并验证健康与实测启动预检不再报 `nofx-main`。
