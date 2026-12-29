package kernel

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestForcedStopMessagesUseUnifiedRuntimeState(t *testing.T) {
	for _, lang := range []string{"zh", "en", "id"} {
		success := ForcedStopSuccessMessage(lang, 2)
		assert.NotContains(t, success, "is_running=false", "lang=%s", lang)
		assert.Contains(t, success, "desired_state=stopped", "lang=%s", lang)
		assert.Contains(t, success, "runtime_status=restricted", "lang=%s", lang)

		failure := ForcedStopFailureWarning(lang, 2)
		assert.NotContains(t, failure, "is_running=false", "lang=%s", lang)
		assert.Contains(t, failure, "desired_state=stopped", "lang=%s", lang)
		assert.Contains(t, failure, "runtime_status=restricted", "lang=%s", lang)
	}
}
