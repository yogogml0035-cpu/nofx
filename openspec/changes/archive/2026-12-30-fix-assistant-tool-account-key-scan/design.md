# Design: `account_key` 账户摘要加入工具结果摘要白名单

## 第一性原理与边界
1. 安全边界要区分「凭证秘密」与「不可逆身份摘要」：API Key/Secret 能授权访问账户，必须拦截；`account_key` 是 `DeriveAccountKey` 对 `venue + environment + accountID` 做的 SHA-256 摘要（代码注释明确其用途是不携带明文账户 ID），不包含明文账户 ID，也不能用于签名或登录，且系统刻意把它作为账户对象引用返回给模型供后续诊断工具使用。
2. 阻断后果与主缺陷同构：NOFXi 系统提示词强制排障先调 `get_workspace_summary`，而 `get_workspace_summary` 在 `account_key` 非空时返回它——扫描误报把一次正常的只读取证变成整个任务的 `credential_detected` 失败。用户侧表现为「问原因，任务直接失败」。
3. 最小修复：`internalDigestKeys` 增加 `"account_key": true`。`redactJSONNode` 对该键仅关闭 `checkHex64`（裸 64-hex 检查），仍保留 `credentialPattern`、`bareCredentialPattern`、`bareHyphenTokenPattern` 对该键值的检测（若 `account_key` 的值真写成 `sk-...` 或 `api_key=...` 仍会被拦截）。`ScanCredentials`（用户输入、模型正文、工具参数扫描）完全不使用该 map，行为零变化。

## 测试策略
- 纯函数测试覆盖：嵌套 `account_key` 64-hex 放行、`account_key` 下 `sk-` 真密钥拦截、`api_key` 键下 64-hex 拦截、非白名单 `digest` 下 64-hex 拦截、`ScanCredentials` 裸 64-hex 仍拦截。
- 服务层测试复用 `fakeBackend`：工具返回带 `account_key` 的工作台摘要 JSON 时 `ExecuteTool` 成功返回且持久化结果，不触发 `CredentialDetectedError`、不把任务打成中断。
