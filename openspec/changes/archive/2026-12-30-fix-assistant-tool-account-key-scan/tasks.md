# Tasks
## 1. TDD 修复与验证
- [x] 1.1 先写失败测试 `harness/tool_result_account_key_test.go`（`TestScanToolResultJSONAccountKeyDigest` 与 `TestExecuteToolAccountKeySummaryNotBlockedAsCredential`），在未修改 `detector.go` 的基线代码上跑出业务红灯（期望 `Detected=false` 实际 `true`、`ExecuteTool` 返回 `CredentialDetectedError`）。验证：红灯日志 `scratch/tdd-evidence/account-key-red.log` 两个用例均按预期业务断言失败。
- [x] 1.2 在 `harness/detector.go` 的 `internalDigestKeys` 加入 `account_key` 并更新注释；验证 `TestScanToolResultJSONAccountKeyDigest` 与 `TestExecuteToolAccountKeySummaryNotBlockedAsCredential` 转绿（`account-key-green.log`），全量 `go test -count=1 ./harness ./agent` 通过（`12.226s` / `87.294s`，既有安全反例测试零回归），`go test -race ./harness -run 'Credential|AccountKey|ToolResult'` 通过（`account-key-race.log`）。
- [x] 1.3 完整门禁与规格校验：字面 `make test`（经 `scratch/go-gate.sh` 执行 `go test -p 2 -count=1 -v ./...` 与前端 `npm run test`）退出码 0（`final6-make-test-account-key.log`，28 个 Go 包 `ok`、0 `FAIL`，前端 74 文件 561 用例通过）；`openspec validate fix-assistant-tool-account-key-scan --strict` 通过；检索现有主规格与 UHT 规格确认无要求拦截 `account_key` 的冲突条款。
## 验证记录
- 真实触发证据：1188 真实 DeepSeek 追问任务 `6ca01382-553d-4399-945c-642dd9477239` 第一步模型步 `completed`（调用 `get_workspace_summary`），随后工具记录 `state=unknown`、`error_text="harness: credential-like content detected"`、任务终态 `failed / credential_detected`；该模型步 `result_json` 仅含普通工具参数无密钥。
- 红灯日志：`scratch/tdd-evidence/account-key-red.log`（生产修复前运行）。
- 绿灯与门禁日志：`scratch/tdd-evidence/account-key-green.log`、`account-key-race.log`、`final6-make-test-account-key.log`。
- 证据在 worktree 清理前统一复制到主仓 `/Users/hsikey/Trading/nofx/scratch/preserved-feature-worktree-2026_1230/`。
## Workflow follow-up
- 在源 feature 执行 `openspec archive fix-assistant-tool-account-key-scan --yes` 并回读主规格与 `openspec validate --all --strict`，只归档本变更不动 UHT。
- 提交并显式 refspec 推送同名远端 feature 分支（不开 PR），合入本地 `dev-offline`（保留既有未推送提交，不推送 `dev-offline`），更新 override 三个镜像 tag 后 `make up` 重建 1188 并确认 healthy。
- 在 1188 重跑完整动态验收（含真实 DeepSeek 直接问「为啥报错了」不再 `credential_detected` 或 `budget_exhausted`、浏览器追问、真实预算耗尽收口压测）。任一失败即暂停合 `main` 与清理。
