# 实施与验收清单

以下均待实施。按[设计追踪表](design.md#双向追踪)反查每项的场景、决策和验证方法。每项同时交付正反例、相关说明、夹具与调用方更新，保留失败证据。组内按序，独立组注明前置。切换前不允许新旧执行器共写。

## 1. 规范数据和运行版本

- [ ] 1.1 建立实际账户、运行状态与策略 v2 的存储约束和一次性转换。校验三开关八组合与缺省、无版本旧网格、模板、旧格式拒绝、错误回滚与重复执行。A1、S6，V1、V13，`go test -count=1 ./store ./api`，双库另连接核对原始记录与新结构。
- [ ] 1.2 分离实际运行快照与待用绑定，统一保存、复制和启动校验、版本条件更新、模型重载及影响提示契约。L7、S4、S5，V5、V8，`go test -count=1 ./api ./manager ./store ./kernel`，验证共享策略只重启一人及旧版回读。

## 2. 账户、仓位与交易执行

- [ ] 2.1 在 1 后实现账户身份核验、跨栈写入资格、并发启动与代次撤销，覆盖恢复及所有入口。A1–A3，V1，`go test -race ./manager ./api ./trader/gate`，另用独立进程和两库证明只一人获权。
- [ ] 2.2 收口后端提交、回执、去重、未知结果查证和停机后保护对账。删除同币种盲平与适配器自主重发，校验删除归属、停止持久化失败与换绑。A3、A4、A8，V1、V2，`go test -race ./api ./trader/... ./manager ./store`，人工切入发送边界并检查出站和终态。
- [ ] 2.3 接入启动范围、三种保护结果、人工限制、反手与未决局部限制，覆盖配置页和工作台一键平仓的仓位修订。H1–H5，V2、V3，`go test ./api ./trader/...` 与 `cd web && npm run test`，回读逐仓授权与保护单。
- [ ] 2.4 修复 Gate 原生网格限价、逐单撤销、设置杠杆前授权、部分成交、保护、重启和失败审计，删除伪限价与按品种批撤。A5、H4、R3，V4，`go test -count=1 ./trader/... ./store`，另留获准隔离交易所逐单复验证据。

## 3. 证据、贡献与工作台

- [ ] 3.1 在 2.3 后按真实订单和成交修正存储映射、流水游标、资金费、期间分账及快照重算，保全旧证据。L1–L8，V5，`go test ./store ./trader/gate ./manager`，核对 E1、E6、E17、同一成交的两段与严格分页回放。
- [ ] 3.2 统一摘要、批量曲线、助手和详情统计的时间、精度与权限，删除最早本金总盈亏，完整区间抽样。L8、O1–O3、W4，V5、V6，`go test ./api ./manager ./agent`，交换同步顺序并检查跨用户拒绝、零实时请求和各处金额。
- [ ] 3.3 接入默认总览、表格列序与提醒、身份图例、无数据状态和两页网格撤单预告和单一停止结果。替换归属、排名与截尾断言，更新双语、同名深链和截图夹具。A5、W1–W5，V6，`cd web && npm run test && npm run build`，实操长区间、重排、全关、取消及未决。

## 4. 策略参考和编辑

- [ ] 4.1 在 1.1 后复用 Gate 数据源，实现十二项同序详情、时效、只读权限与分项失败。S1，V7，`go test ./provider/gate/... ./market/... ./api`，验证两类公告不混用、缺值不伪零。
- [ ] 4.2 在 1.2、4.1 后接通普通和网格摘要、工具、预算指纹和实际输入审计。S2、S3，V7，`go test ./kernel ./trader ./agent ./store`，对照受控模型收到的正文与决策详情。
- [ ] 4.3 完成宽幅双语编辑、展开查看与待生效提示。清理数据页、旧链接、轮询、右栏和预览试跑专用接口，保留估算及说明。S1、S4、S7，V7、V8、V13，`go test ./api`、`cd web && npm run test && npm run build`，实操只读模板、导入及切语言。

## 5. 独立运行与助手

- [ ] 5.1 在 2.4、4.2 后提取有界 Harness、角色策略、内网认证、凭证拦截、任务进度、实际输出预算和客户端去重，接普通与网格调度。R1–R3，V4、V9，`go test -race ./cmd/harness/... ./kernel ./mcp/... ./trader/...`，故障注入核对同一步上游次数及保护响应。
- [ ] 5.2 建立鉴权任务、序号事件、会话、取消和清空契约。实现三协议真实正文及工具流与恢复，移除旧聊天路由。T1–T4、N1，V9–V11，`go test -race ./api ./agent ./mcp/... ./cmd/harness/...`，用首段屏障及分片工具检查响应与副作用。
- [ ] 5.3 持久化提案与结果，接入 NOFXi 和 Telegram 的同源工具及分步授权。删除旧调度、模型自确认与渠道直写。A5、R4、T5、S4、W5，V8、V10，`go test -race ./agent ./api ./telegram/...`，跨实例并发确认后回读配置、运行意愿和刷新范围。
- [ ] 5.4 接通独立账户的人工模拟和确认执行，保留大额复核及保护，删除首个运行者回退。A6、A7、A8、H3，V3，`go test ./agent ./api ./trader/...`，验证有无自动运行者、人工抢先与旧授权拒绝。
- [ ] 5.5 更新会话存储、订阅、输入、选模、焦点和确认卡，清除伪去重、内框和旧入口。T3、T4、N1、N2，V10、V11，`cd web && npm run test && npm run build`，实操 IME、键盘、无模型、断线及换人。

## 6. 部署边界与综合核验

- [ ] 6.1 在 2.1、5.1 后更新 Docker、Compose、代理、配置示例、CI、Makefile 和三服务说明，删除两个停机限制。A2、C1、C2、R1，V1、V12，`make infra-check`、`make ci-local`，在隔离环境验证服务独立重建、锁域和镜像来源。
- [ ] 6.2 在 3.1、5、6.1 后完成恢复顺序、受限原因、监控和健康分层。A4、A8、S5、C2、C3，V2、V8、V12，`go test -race ./manager ./api ./trader/...`，三服务进程中断演练核对相同推理、未决、用户停止优先及 E18。
- [ ] 6.3 在上述改动完成后用 SQLite 与 PostgreSQL 真实隔离副本演练首次转换、历史重建、受限恢复与回退。L3、L6、S6、C3，V13，按设计配置隔离 NOFX_TEST_PG_* 后执行 `go test -json -count=1 ./store ./api ./manager`，要求指定用例实际命中且零跳过，比对迁移清单、逐笔余额和事务提交后回读。
- [ ] 6.4 综合核对全部场景、旧逻辑移除与保留回归，核实 V1–V13 的实测层级、缺口和错误对照。`make test`、`make ci-local`、`cd web && npm run shots -- --base-url "$ISOLATED_WEB_URL" --out "$EVIDENCE_DIR" --lang zh --mock scripts/shots/fixtures --email "$FIXTURE_EMAIL" --password "$FIXTURE_PASSWORD"`（隔离前端、专用假凭证，en 另跑），核实页面命中和未匹配请求为零，与浏览器真实后端验证分开留证。未执行的外部验证不得用本地结果代替。

## 归档核对

本次归档保留原清单和 21 个未勾选项。下表记录合入后基线 ef9de71e 的局部回归证据。它不表示整项验收、真实交易所或人工验收通过。2026-12-31（UTC+8）运行 make test 成功，Go 28 个包报告 ok，顶层测试 1900 个通过、84 个跳过，Web 74 个文件 561 个测试通过。另定向复跑工作台与策略前端 6 文件 101 个测试通过，属于上述用例子集。

| 原任务 | 本次通过的代表性用例 | 未覆盖的核验 |
| --- | --- | --- |
| 1.1 | `TestStrategyV2MigrationEightCombinations` | PostgreSQL 转换 |
| 1.2 | `TestStrategySaveVersionIsMonotonicAndRejectsStaleExpectation` | 运行场景复验 |
| 2.1 | `TestAccountExecutionConcurrentGrantOnOneSQLiteFile` | 双库跨进程与竞态检测 |
| 2.2 | `TestClosePositionUnknownOutcomeStaysPending` | 全链路故障注入 |
| 2.3 | `TestAddProtectionStaysPendingWhenTheReadBackFails` | 浏览器实操 |
| 2.4 | `TestGridNativeLimitPartialFillCancelRecordsRemainderAndProtectsOnce` | 隔离交易所逐单复核 |
| 3.1 | `TestContributionAC09StopDoesNotSplitAndManualOperatorKeepsAttribution` | 双库流水回放 |
| 3.2 | `TestWorkspaceTicket27AC08PureDepositNeverFabricatesTraderProfit` | 跨接口金额全量比对 |
| 3.3 | `WorkspaceOverviewView.test.tsx 区分无告警、未监控与未知` | 浏览器与网格未决回查 |
| 4.1 | `TestMarketReferenceRouteReturnsAssemblerContract` | 外部源时效 |
| 4.2 | `TestMarketReferenceSummaryMarksMissingAndExpired` | 真实模型输入审计 |
| 4.3 | `StrategyStudioPage.test.tsx 切换语言不改编辑状态` | 导入和双语浏览器实操 |
| 5.1 | `TestStepMarkerPrecedesUpstreamAndUnknownAcceptanceNeverRedoesPaidCall` | 真实模型、故障与竞态 |
| 5.2 | `TestAgentTaskRecoveryAfterRestartReturnsFullReplyAndRealTimestamp` | 代理首段和分片 |
| 5.3 | `TestTelegramChannelIsolationDraftCreateStoppedAndSeparateStart` | 跨实例授权竞态 |
| 5.4 | `TestUHTA24AC02ManualTradeWithRunningTraderUsesIntentOnce` | 外部成交及保护回读 |
| 5.5 | `WorkspaceCopilotPanel.test.tsx 解绑和切换目标保留对话` | 浏览器输入、断线与换人 |
| 6.1 | `TestRecoveryRestrictedActionMatrixAndNoLegacyDeployGates` | 镜像与三服务重建 |
| 6.2 | `TestRecoveryStoppedTraderWithOpenPositionRestoresKeeperOnly` | 独立进程中断恢复 |
| 6.3 | `TestDualDBMigrationChecklistSQLite` | PostgreSQL 及切换演练 |
| 6.4 | `TestWorkspaceTicket27AC040506AccountDedupCoverageAndSharedMarkers` | 完整集成门禁、截图与人工验证 |
