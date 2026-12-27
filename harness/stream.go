package harness

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"nofx/mcp"
)

// defaultTextHoldBytes bounds the unpublished suffix a stream may retain while
// it decides whether a fragment is a credential or a write conclusion. A
// fragment that cannot be resolved within the bound fails the task explicitly
// instead of growing without limit.
const defaultTextHoldBytes = 64 * 1024

var errTextRetentionExceeded = errors.New("harness: stream text retention exceeded")

// writeConclusionPattern is the narrow lexical gate for an uncommitted write
// conclusion. Only trade/order write claims are held; ordinary analysis keeps
// streaming. shortcut: a lexical gate, upgrade when tool results carry a
// structured conclusion state.
var writeConclusionPattern = regexp.MustCompile(`(?i)\b(?:order|trade|position|withdrawal|transfer)\b[^.\n]{0,40}\b(?:placed|submitted|executed|filled|completed|confirmed)\b|(?:下单|开仓|平仓|撤单|交易|订单|委托)[^。\n]{0,16}(?:成功|完成|已提交|已成交|已撤)`)

// credentialLabelTrigger is the label part of the shared credential pattern,
// with its separator, so a split value can be held before it completes.
var credentialLabelTrigger = regexp.MustCompile(`(?i)(api[\s_-]*key|api[\s_-]*secret|secret|passphrase|private[\s_-]*key)["']?\s*[:=：]`)

// textGate publishes only the prefix of a text stream that provably cannot
// become a credential. A value split across deltas stays in the bounded buffer
// until it either completes (and is redacted) or a hard terminator proves it
// benign.
type textGate struct {
	buf []byte
	max int
}

func newTextGate(max int) textGate {
	if max <= 0 {
		max = defaultTextHoldBytes
	}
	return textGate{max: max}
}

// Push appends one delta and returns the publishable prefix.
func (g *textGate) Push(delta string) (string, error) {
	g.buf = append(g.buf, delta...)
	var out strings.Builder
	for {
		start, end, kind, ok := firstCredentialMatch(string(g.buf))
		if !ok {
			break
		}
		out.Write(g.buf[:start])
		out.WriteString("[REDACTED:" + string(kind) + "]")
		g.buf = append(g.buf[:0], g.buf[end:]...)
	}
	if hold := credentialHoldFrom(string(g.buf)); hold > 0 {
		out.Write(g.buf[:hold])
		g.buf = append(g.buf[:0], g.buf[hold:]...)
	}
	if len(g.buf) > g.max {
		return "", fmt.Errorf("%w: %d bytes", errTextRetentionExceeded, len(g.buf))
	}
	return out.String(), nil
}

// Finish flushes the gate at a hard end. A trigger that never completed is
// still a possible split credential, so it is redacted rather than published.
func (g *textGate) Finish() string {
	var out strings.Builder
	for {
		start, end, kind, ok := firstCredentialMatch(string(g.buf))
		if !ok {
			break
		}
		out.Write(g.buf[:start])
		out.WriteString("[REDACTED:" + string(kind) + "]")
		g.buf = append(g.buf[:0], g.buf[end:]...)
	}
	if hold := credentialHoldFrom(string(g.buf)); hold < len(g.buf) {
		out.Write(g.buf[:hold])
		out.WriteString("[REDACTED:" + string(CredentialKindAPIKey) + "]")
	} else {
		out.Write(g.buf)
	}
	g.buf = nil
	return out.String()
}

// conclusionGate holds a write conclusion (and everything after it) until the
// terminal commits. Drop discards it when the task does not complete.
type conclusionGate struct {
	buf   []byte
	max   int
	held  bool
}

func newConclusionGate(max int) conclusionGate {
	if max <= 0 {
		max = defaultTextHoldBytes
	}
	return conclusionGate{max: max}
}

// Push appends one delta and returns the publishable prefix.
func (g *conclusionGate) Push(delta string) (string, error) {
	g.buf = append(g.buf, delta...)
	if g.held {
		return "", g.checkBound()
	}
	loc := writeConclusionPattern.FindStringIndex(string(g.buf))
	if loc == nil {
		out := string(g.buf)
		g.buf = nil
		return out, nil
	}
	out := string(g.buf[:loc[0]])
	g.buf = append(g.buf[:0], g.buf[loc[0]:]...)
	g.held = true
	return out, g.checkBound()
}

// Release returns the held conclusion. The caller invokes it only after the
// terminal commit succeeded, so an uncommitted success is never published.
func (g *conclusionGate) Release() string {
	out := string(g.buf)
	g.buf = nil
	g.held = false
	return out
}

// Drop discards the held conclusion without publishing it.
func (g *conclusionGate) Drop() {
	g.buf = nil
	g.held = false
}

func (g *conclusionGate) checkBound() error {
	if len(g.buf) > g.max {
		return fmt.Errorf("%w: %d bytes", errTextRetentionExceeded, len(g.buf))
	}
	return nil
}

// firstCredentialMatch returns the earliest complete credential match using
// the same patterns as ScanCredentials.
func firstCredentialMatch(s string) (int, int, CredentialKind, bool) {
	start, end := -1, -1
	kind := CredentialKindAPIKey
	if m := credentialPattern.FindStringSubmatchIndex(s); m != nil {
		start, end = m[0], m[1]
		kind = kindForLabel(strings.ToLower(s[m[2]:m[3]]))
	}
	if loc := bareCredentialPattern.FindStringIndex(s); loc != nil && (start < 0 || loc[0] < start) {
		start, end = loc[0], loc[1]
		kind = CredentialKindAPIKey
	}
	return start, end, kind, start >= 0
}

// credentialHoldFrom returns the earliest index from which a credential could
// still start or continue. Everything before it is safe to publish.
func credentialHoldFrom(s string) int {
	lower := strings.ToLower(s)
	best := len(s)
	for _, token := range []string{"sk-", "sk_", "pk-", "pk_", "api-", "api_"} {
		for from := 0; ; {
			idx := strings.Index(lower[from:], token)
			if idx < 0 {
				break
			}
			start := from + idx
			if !wordBoundaryBefore(lower, start) {
				from = start + len(token)
				continue
			}
			end := start + len(token)
			alnum := 0
			for end < len(lower) && isAlnum(lower[end]) && alnum < 16 {
				end++
				alnum++
			}
			switch {
			case alnum >= 16:
				// A complete bare credential; the redaction pass handles it.
				if start < best {
					best = start
				}
				from = end
			case end < len(lower):
				// A non-alphanumeric ends the candidate: it cannot match.
				from = end + 1
			default:
				// The buffer ends inside the candidate: hold it.
				if start < best {
					best = start
				}
				from = len(lower)
			}
		}
	}
	for _, m := range credentialLabelTrigger.FindAllStringIndex(lower, -1) {
		if labelValueIncomplete(lower, m[1]) && m[0] < best {
			best = m[0]
		}
	}
	return best
}

// labelValueIncomplete reports whether the buffer ends inside a labeled value
// that could still grow into the four characters the pattern requires.
func labelValueIncomplete(lower string, from int) bool {
	i := from
	for i < len(lower) {
		for i < len(lower) && isSpace(lower[i]) {
			i++
		}
		if i >= len(lower) {
			return true
		}
		chunkStart := i
		for i < len(lower) && isCredentialValueChar(lower[i]) && !isSpace(lower[i]) {
			i++
		}
		if i-chunkStart >= 4 {
			return false
		}
		if i >= len(lower) {
			return true
		}
		if !isSpace(lower[i]) {
			return false
		}
	}
	return true
}

func wordBoundaryBefore(s string, index int) bool {
	if index == 0 {
		return true
	}
	return !isAlnum(s[index-1]) && s[index-1] != '_'
}

func isAlnum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}

func isCredentialValueChar(c byte) bool {
	return isAlnum(c) || strings.IndexByte("+/=_.-", c) >= 0
}

// streamEmitter turns raw protocol deltas into durable harness events. Only
// credential-safe, conclusion-safe text becomes a delta; tool argument
// fragments and thinking never do. Tool progress comes from the run loop once
// a call is assembled and granted.
type streamEmitter struct {
	taskID     string
	attempt    int
	store      *Store
	ctx        context.Context
	text       textGate
	conclusion conclusionGate
	sawText    bool
	err        error
}

func newStreamEmitter(store *Store, taskID string, attempt int, ctx context.Context) *streamEmitter {
	return &streamEmitter{
		taskID: taskID, attempt: attempt, store: store, ctx: ctx,
		text:       newTextGate(0),
		conclusion: newConclusionGate(0),
	}
}

// Observe consumes one raw protocol delta. Only visible text is published.
func (e *streamEmitter) Observe(event mcp.StreamEvent) error {
	if event.Type != mcp.StreamTextDelta {
		return nil
	}
	e.sawText = true
	safe, err := e.text.Push(event.Text)
	if err != nil {
		return err
	}
	if safe == "" {
		return nil
	}
	publishable, err := e.conclusion.Push(safe)
	if err != nil {
		return err
	}
	return e.emitDelta(publishable)
}

// observe is the mcp.StreamObserver adapter. The observer signature cannot
// return an error, so the first failure is kept for the run loop to read.
func (e *streamEmitter) observe(event mcp.StreamEvent) {
	if err := e.Observe(event); err != nil && e.err == nil {
		e.err = err
	}
}

// Err reports the first retention failure the observer hit.
func (e *streamEmitter) Err() error { return e.err }

// FinishText flushes the credential gate at the end of the final model step.
// The conclusion stays held until the terminal commits.
func (e *streamEmitter) FinishText() error {
	return e.emitDelta(e.text.Finish())
}

// ReleaseConclusion publishes the held conclusion after a committed terminal.
func (e *streamEmitter) ReleaseConclusion() string {
	return e.conclusion.Release()
}

// DropConclusion discards the held conclusion for a non-completed terminal.
func (e *streamEmitter) DropConclusion() {
	e.conclusion.Drop()
}

func (e *streamEmitter) emitDelta(text string) error {
	if text == "" {
		return nil
	}
	_, err := e.store.AppendEvent(e.ctx, Event{
		TaskID: e.taskID, Attempt: e.attempt, Type: "delta",
		Payload: mustJSON(map[string]any{"text": text}),
	})
	return err
}
