package trader

import (
	"testing"

	"nofx/mcp"
	"nofx/store"
)

func TestReloadAIModelSwapsClientForConcurrentReader(t *testing.T) {
	at := &AutoTrader{
		id:              "reload-test",
		name:            "reload-test",
		aiModel:         "deepseek",
		effectiveAPIKey: "sk-test",
		mcpClient:       mcp.NewClient(mcp.WithProvider(mcp.ProviderDeepSeek), mcp.WithMaxOutputTokens(65_536)),
	}
	model := &store.AIModel{
		ID: "m", Name: "M", Provider: "deepseek",
		ContextWindow: 128_000, MaxOutputTokens: 65_536, ReasoningEffort: "low",
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			ctx, maxOut, _ := at.ModelCapability()
			_ = ctx
			_ = maxOut
		}
	}()
	for i := 0; i < 20; i++ {
		if err := at.ReloadAIModel(model); err != nil {
			t.Fatalf("reload: %v", err)
		}
	}
	<-done
	ctx, maxOut, _ := at.ModelCapability()
	if ctx != 128_000 || maxOut != 65_536 {
		t.Fatalf("capability after reload = %d/%d", ctx, maxOut)
	}
}
