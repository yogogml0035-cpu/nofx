package provider

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func TestClaudeBuildRequestBodyJoinsMultipleSystemMessages(t *testing.T) {
	client := NewClaudeClientWithOptions().(*ClaudeClient)
	body := client.BuildRequestBodyFromRequest(&mcp.Request{
		Model: "claude-test",
		Messages: []mcp.Message{
			mcp.NewSystemMessage("主系统提示与风控约束"),
			mcp.NewSystemMessage("确认卡执行结果上下文"),
			mcp.NewUserMessage("为啥报错了"),
			mcp.NewSystemMessage("预算收口附加指令"),
		},
	})
	system, _ := body["system"].(string)
	require.NotEmpty(t, system)
	for _, part := range []string{"主系统提示与风控约束", "确认卡执行结果上下文", "预算收口附加指令"} {
		assert.Contains(t, system, part, "every system segment must be preserved")
	}
	assert.True(t, strings.Index(system, "主系统提示与风控约束") < strings.Index(system, "确认卡执行结果上下文"))
	assert.True(t, strings.Index(system, "确认卡执行结果上下文") < strings.Index(system, "预算收口附加指令"))

	if msgs, ok := body["messages"].([]map[string]any); ok {
		for _, m := range msgs {
			assert.NotEqual(t, "system", m["role"])
		}
	}
}
