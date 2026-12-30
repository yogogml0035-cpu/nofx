# Spec Delta

## ADDED Requirements

### Requirement: 后端工具账户摘要字段不误判为凭证
后端只读工具结果 JSON 中键名为 `account_key` 的字符串是 `DeriveAccountKey` 生成的 SHA-256 账户身份摘要（非 API 凭证），系统 MUST 允许该键携带 64 位十六进制摘要而不触发 `credential_detected` 工具拒绝或任务失败；该豁免 MUST NOT 应用于 `ScanCredentials`（用户输入、模型正文与工具参数扫描），且 MUST NOT 豁免非白名单键下的 64 位十六进制串或任意字段值中的真实密钥样式（如 `sk-` API Key）。

#### Scenario: 工作台摘要含 account_key 时正常取证不中断
- **WHEN** 助手在排障任务中调用 `get_workspace_summary`，返回 JSON 的账户覆盖、交易员或持仓项包含 64 位十六进制 `account_key`
- **THEN** `ScanToolResultJSON` 不判定命中凭证，`ExecuteTool` 正常返回并持久化该结果，任务不因 `credential_detected` 失败

#### Scenario: 真实密钥与非白名单哈希仍被拦截
- **WHEN** 工具结果 JSON 中出现以下任一内容：非 `account_key` 键（如 `digest` 或 `api_key`）携带 64 位十六进制串，或 `account_key` 字段值本身是 `sk-` 开头的 API Key 样式串
- **THEN** `ScanToolResultJSON` 判定凭证命中并拒绝该工具结果；对同一 64 位十六进制串调用面向用户/正文的 `ScanCredentials` 仍判定命中
