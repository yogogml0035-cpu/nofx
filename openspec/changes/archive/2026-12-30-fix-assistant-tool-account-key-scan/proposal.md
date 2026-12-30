# Proposal: 修复后端工具 `account_key` 账户摘要被误判为密钥导致任务失败

## 需求来源
用户要求修复「NOFXi 工作台报错、追问为什么报错任务直接失败」并做端到端动态验收。在 1188 真实送测栈上用真实配置的 DeepSeek 模型追问「为啥报错了」时（task `6ca01382-553d-4399-945c-642dd9477239`），模型按 NOFXi 系统提示词（`agent/agent.go` 排障规则）先调用只读工具 `get_workspace_summary`，随后任务落 `failed` / `reason=credential_detected`，工具调用记录为 `state=unknown`、`error_text="harness: credential-like content detected"`。

根因：`DeriveAccountKey` 生成的 `account_key` 是 `sha256(venue, environment, accountID)` 的 64 位十六进制账户身份摘要（不可逆、非凭证，模型还需用它在工具间传递账户对象），被 `get_workspace_summary`、`get_positions`、`get_balance` 等只读工具合法返回；但 Harness 工具结果扫描 `ScanToolResultJSON` 使用的 `internalDigestKeys` 白名单漏掉了 `account_key`，`bareHex64Pattern` 将其判为 `secret`，导致排障取证链路自我阻断。

## 不在本次范围内
- 不修改用户输入或模型正文的 `ScanCredentials` 扫描规则与白名单。
- 不放松除 `account_key` 外其他键名下的 64-hex 检测（如裸 `digest` 或普通文本中的 64-hex）。
- 不放松对真实 API Key / Secret 的检测（即使值出现在 `account_key` 字段名下也照常拦截）。
- 不修改 `account_key` 的生成与存储方式，不涉及下单、启停或交易所适配逻辑。

## 影响面
- Go 后端：`harness/detector.go` 的 `internalDigestKeys`（仅被可信后端工具结果扫描 `ScanToolResultJSON` 使用）及其测试。前端、数据库 schema、配置与协议不变。
