package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func newEmitter(t *testing.T) (*streamEmitter, *Store) {
	t.Helper()
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return newStreamEmitter(st, "task-1", 1, context.Background()), st
}

func deltas(t *testing.T, st *Store) []string {
	t.Helper()
	events, err := st.PendingEvents(context.Background(), "task-1", 1, 0)
	require.NoError(t, err)
	var out []string
	for _, event := range events {
		if event.Type != "delta" {
			continue
		}
		var payload struct {
			Text string `json:"text"`
		}
		require.NoError(t, json.Unmarshal(event.Payload, &payload))
		out = append(out, payload.Text)
	}
	return out
}

func TestStreamEmitterPublishesRawTextDeltas(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "First "}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "segment"}))

	assert.Equal(t, []string{"First ", "segment"}, deltas(t, st))
}

func TestStreamEmitterNeverPublishesASplitBareCredential(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "key "}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "sk-"}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "abcdefghijklmnop1234"}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: " done"}))

	published := strings.Join(deltas(t, st), "")
	assert.Contains(t, published, "key ")
	assert.NotContains(t, published, "sk-abcdefghijklmnop1234", "the split key must never reach an event")
	assert.Contains(t, published, "[REDACTED:api_key]")
	assert.Contains(t, published, " done")
}

func TestStreamEmitterNeverPublishesASplitLabeledCredential(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "use api_key: sk-"}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "abcdefghijklmnop1234"}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: " now"}))

	published := strings.Join(deltas(t, st), "")
	assert.NotContains(t, published, "sk-abcdefghijklmnop1234")
	assert.Contains(t, published, "[REDACTED:api_key]")
	assert.Contains(t, published, " now")
}

func TestStreamEmitterReleasesABenignTrigger(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "the task-abc value"}))

	assert.Equal(t, []string{"the task-abc value"}, deltas(t, st))
}

func TestStreamEmitterHoldsAWriteConclusionUntilRelease(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "Analysis done. "}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "Order placed successfully."}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: " Trade completed."}))

	assert.Equal(t, []string{"Analysis done. "}, deltas(t, st), "an uncommitted success conclusion stays held")
	assert.Equal(t, "Order placed successfully. Trade completed.", emitter.ReleaseConclusion())
}

func TestStreamEmitterDropsAWriteConclusionWithoutATerminal(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "下单成功。"}))
	emitter.DropConclusion()

	assert.Empty(t, deltas(t, st))
}

// A single event larger than the old 64 KiB scanner default must survive the
// bounded retention untouched.
func TestStreamEmitterKeepsAnEventLargerThan64KiB(t *testing.T) {
	emitter, st := newEmitter(t)
	large := strings.Repeat("x", 100*1024)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: large}))

	published := deltas(t, st)
	require.Len(t, published, 1)
	assert.Len(t, published[0], 100*1024)
}

func TestStreamEmitterFailsWhenRetentionIsExhausted(t *testing.T) {
	emitter, _ := newEmitter(t)
	emitter.text = newTextGate(8)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "sk-"}))
	err := emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "abcdefgh"})
	require.ErrorIs(t, err, errTextRetentionExceeded)
}
