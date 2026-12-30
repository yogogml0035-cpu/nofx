package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTelegramPromptIncludesBilingualAnswerContract(t *testing.T) {
	prompt := BuildAgentPrompt("user@example.com", "user-1")
	for _, want := range []string{
		"问原因", "不主动附带建议", "条件化", "发生时点", "无法核实", "不猜",
		"已确认", "成交", "内部字段名", "英文", "原始错误", "密钥",
		"why", "without unsolicited suggestions", "conditional options",
		"point in time", "cannot be verified", "do not guess",
		"confirmed card does not prove", "internal field names", "raw upstream", "secrets",
	} {
		assert.Contains(t, prompt, want, "telegram prompt missing rule %q", prompt)
	}
}
