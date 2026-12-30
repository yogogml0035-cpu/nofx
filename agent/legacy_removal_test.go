package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// AC-13: the legacy scheduler, brain, planner, skill dispatcher and the
// NOFX_AGENT_V2 fallback must stay out of the production package. The test
// reads the package sources so a reintroduced entry point fails here too.
func TestLegacySchedulerIdentifiersAreGone(t *testing.T) {
	identifiers := []string{
		"NOFX_AGENT_V2", "agentV2Enabled", "shouldUseAgenticTurn",
		"NewBrain", "NewScheduler", "NewCentralBrain", "NewPlannerRuntime",
		"thinkAndActLegacy", "runPlannedAgent", "skillDispatcher", "SkillDispatcher",
		"llmSkillRouter", "llmFlowExtractor", "skillDAGRegistry",
	}
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(".", name))
		require.NoError(t, err)
		for _, identifier := range identifiers {
			require.NotContains(t, string(raw), identifier, "%s still references legacy identifier %s", name, identifier)
		}
	}
	for _, gone := range []string{"brain.go", "central_brain.go", "planner_runtime.go", "scheduler.go", "skill_dispatcher.go", "llm_skill_router.go"} {
		_, err := os.Stat(filepath.Join(".", gone))
		require.True(t, os.IsNotExist(err), "%s must stay deleted", gone)
	}
}
