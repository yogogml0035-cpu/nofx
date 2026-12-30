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
	// A comma ends the value; a space would be part of it.
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: ", now"}))

	published := strings.Join(deltas(t, st), "")
	assert.NotContains(t, published, "sk-abcdefghijklmnop1234")
	assert.Contains(t, published, "[REDACTED:api_key]")
	assert.Contains(t, published, ", now")
}

func TestStreamEmitterLabelledCredentialSplitAfterFourChars(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "api_key: abcd"}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "efghijklmnop."}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: ", done"}))

	published := strings.Join(deltas(t, st), "")
	assert.NotContains(t, published, "abcdefghijklmnop")
	assert.NotContains(t, published, "efghijklmnop")
	assert.Contains(t, published, "[REDACTED:api_key]")
	assert.Contains(t, published, ", done")
}

func TestStreamEmitterLabelledSKCredentialSplitAfterFourChars(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "api_key: sk-a"}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "bcdefghijklmnop"}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: ", done"}))

	published := strings.Join(deltas(t, st), "")
	assert.NotContains(t, published, "sk-abcdefghijklmnop")
	assert.NotContains(t, published, "bcdefghijklmnop")
	assert.Contains(t, published, "[REDACTED:api_key]")
	assert.Contains(t, published, ", done")
}

func TestStreamEmitterLabelWordSplitAcrossDeltas(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "api"}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "-key: hunter2hunter"}))
	require.NoError(t, emitter.FinishText())

	published := strings.Join(deltas(t, st), "")
	assert.NotContains(t, published, "hunter2hunter")
	assert.Contains(t, published, "[REDACTED:api_key]")
}

func TestStreamEmitterLabelledCredentialWithPunctuation(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "api_key: abc.def"}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "-ghi_jkl+mno/pqr="}))
	require.NoError(t, emitter.FinishText())

	published := strings.Join(deltas(t, st), "")
	assert.NotContains(t, published, "abc.def")
	assert.NotContains(t, published, "ghi_jkl")
	assert.Contains(t, published, "[REDACTED:api_key]")
}

func TestStreamEmitterFinishRedactsAnIncompleteLabelledValue(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "use api_key: abcd"}))
	require.NoError(t, emitter.FinishText())

	published := strings.Join(deltas(t, st), "")
	assert.NotContains(t, published, "abcd")
	assert.Contains(t, published, "[REDACTED:api_key]")
}

// A labelled value keeps every whitespace-separated segment after it. A first
// segment that is already long enough to be a credential does not end the value
// at the next space.
func TestStreamEmitterRedactsTheWholeLabelledValueAcrossWhitespace(t *testing.T) {
	cases := []struct {
		name   string
		tail   string
		finish bool
		want   string
	}{
		{name: "ended by a hard terminator", tail: ", done", want: "api_key: [REDACTED:api_key], done"},
		{name: "ended by the stream", tail: "", finish: true, want: "api_key: [REDACTED:api_key]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			emitter, st := newEmitter(t)
			require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "api_key: abcdefgh "}))
			require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "ijklmnop"}))
			if tc.tail != "" {
				require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: tc.tail}))
			}
			if tc.finish {
				require.NoError(t, emitter.FinishText())
			}

			published := strings.Join(deltas(t, st), "")
			assert.NotContains(t, published, "ijklmnop", "the tail of a labelled value must never reach an event")
			assert.Equal(t, tc.want, published)
		})
	}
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

func TestStreamEmitterConclusionSplitAcrossDeltas(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "Order "}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "placed successfully."}))

	assert.Empty(t, deltas(t, st), "an uncommitted conclusion split across deltas stays held")
	assert.Equal(t, "Order placed successfully.", emitter.ReleaseConclusion())
}

func TestStreamEmitterConclusionSplitAcrossDeltasCutStream(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "Order "}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "placed successfully."}))
	emitter.DropConclusion()

	assert.Empty(t, deltas(t, st), "a cut stream drops the split conclusion")
}

func TestStreamEmitterConclusionSplitAfterTheStartWordStaysHeld(t *testing.T) {
	emitter, st := newEmitter(t)
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: "Order placed"}))
	require.NoError(t, emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: " successfully."}))

	assert.Empty(t, deltas(t, st), "the conclusion stays held across the delta boundary")
	assert.Equal(t, "Order placed successfully.", emitter.ReleaseConclusion())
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
