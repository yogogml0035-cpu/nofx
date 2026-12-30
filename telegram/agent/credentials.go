package agent

import (
	"strings"

	"nofx/harness"
)

// ScanCredentials delegates to canonical harness.ScanCredentials so Telegram,
// Web NOFXi, and the Harness share one detector.
func ScanCredentials(input string) harness.CredentialScan {
	return harness.ScanCredentials(input)
}

// ScanToolArgs delegates to canonical harness.ScanCredentials, which inspects
// raw text and recursively decoded JSON strings.
func ScanToolArgs(argsJSON string) harness.CredentialScan {
	return harness.ScanCredentials(argsJSON)
}

// CredentialRedirectMessage guides users to the protected Exchange configuration
// entry without echoing any part of the intercepted credential.
func CredentialRedirectMessage(lang string) string {
	if strings.EqualFold(strings.TrimSpace(lang), "en") {
		return "Your message appears to contain an exchange API key, secret, or passphrase. For security, credentials are not accepted or stored in Telegram chat. Please enter them in the protected Exchange configuration page."
	}
	return "消息中包含交易所 API Key、Secret 或 Passphrase。为保障安全，Telegram 对话不会接收、记录或转发凭证内容，请前往 Web 端「交易所配置」页面通过受保护的表单填写。"
}
