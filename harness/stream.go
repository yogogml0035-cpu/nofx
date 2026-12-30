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
var credentialLabelTrigger = regexp.MustCompile(`(?i)(api[\s_-]*secret[\s_-]*key|api[\s_-]*key|api[\s_-]*secret|secret[\s_-]*key|access[\s_-]*key|secret|passphrase|private[\s_-]*key)["']?\s*[:=：]`)

// labelTriggerPrefixes covers every prefix of a label word, so a label split
// across deltas is held before the separator arrives.
var labelTriggerPrefixes = buildLabelTriggerPrefixes()

func buildLabelTriggerPrefixes() []string {
	bases := []string{
		"api secret key", "apisecretkey", "api key", "apikey", "api secret", "apisecret",
		"secret key", "secretkey", "access key", "accesskey",
		"secret", "passphrase", "private key", "privatekey",
	}
	var out []string
	for _, base := range bases {
		for _, quote := range []string{"", "\"", "'"} {
			full := base + quote
			for i := 1; i <= len(full); i++ {
				out = append(out, full[:i])
			}
		}
	}
	return out
}

var (
	conclusionStartWords = []string{"order", "trade", "position", "withdrawal", "transfer"}
	conclusionEndWords   = []string{"placed", "submitted", "executed", "filled", "completed", "confirmed"}

	chineseConclusionStartWords = []string{"下单", "开仓", "平仓", "撤单", "交易", "订单", "委托"}
	chineseConclusionEndWords   = []string{"成功", "完成", "已提交", "已成交", "已撤"}
)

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
		matchStart, matchEnd, kind, ok := firstCredentialMatch(string(g.buf))
		holdStart, _, _, holding := incompleteLabelledValue(string(g.buf))
		if holding && (!ok || holdStart < matchStart) {
			out.Write(g.buf[:holdStart])
			g.buf = append(g.buf[:0], g.buf[holdStart:]...)
			break
		}
		if !ok {
			break
		}
		out.Write(g.buf[:matchStart])
		out.WriteString("[REDACTED:" + string(kind) + "]")
		g.buf = append(g.buf[:0], g.buf[matchEnd:]...)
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
		matchStart, matchEnd, kind, ok := firstCredentialMatch(string(g.buf))
		if !ok {
			break
		}
		out.Write(g.buf[:matchStart])
		out.WriteString("[REDACTED:" + string(kind) + "]")
		g.buf = append(g.buf[:0], g.buf[matchEnd:]...)
	}
	if triggerStart, valueStart, _, ok := incompleteLabelledValue(string(g.buf)); ok {
		out.Write(g.buf[:valueStart])
		if compactLength(string(g.buf[valueStart:])) > 0 {
			out.WriteString("[REDACTED:" + string(kindForLabel(strings.ToLower(string(g.buf[triggerStart:valueStart])))) + "]")
		}
		g.buf = nil
		return out.String()
	}
	if hold := bareCredentialHoldFrom(string(g.buf)); hold < len(g.buf) {
		out.Write(g.buf[:hold])
		out.WriteString("[REDACTED:" + string(CredentialKindAPIKey) + "]")
		g.buf = nil
		return out.String()
	}
	out.Write(g.buf)
	g.buf = nil
	return out.String()
}

// conclusionGate holds a write conclusion (and everything after it) until the
// terminal commits. Drop discards it when the task does not complete.
type conclusionGate struct {
	buf  []byte
	max  int
	held bool
}

func newConclusionGate(max int) conclusionGate {
	if max <= 0 {
		max = defaultTextHoldBytes
	}
	return conclusionGate{max: max}
}

// Push appends one delta and returns the publishable prefix. Once a conclusion
// starts, every later delta stays held until the terminal commits.
func (g *conclusionGate) Push(delta string) (string, error) {
	g.buf = append(g.buf, delta...)
	if g.held {
		return "", g.checkBound()
	}
	if loc := writeConclusionPattern.FindStringIndex(string(g.buf)); loc != nil {
		out := string(g.buf[:loc[0]])
		g.buf = append(g.buf[:0], g.buf[loc[0]:]...)
		g.held = true
		return out, g.checkBound()
	}
	hold, holding := conclusionHoldFrom(string(g.buf))
	if !holding {
		out := string(g.buf)
		g.buf = nil
		return out, nil
	}
	out := string(g.buf[:hold])
	g.buf = append(g.buf[:0], g.buf[hold:]...)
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
// the same patterns as ScanCredentials. A labelled value is complete only at a
// hard terminator or the end of the stream.
func firstCredentialMatch(s string) (int, int, CredentialKind, bool) {
	start, end := -1, -1
	kind := CredentialKindAPIKey
	if loc := bareCredentialPattern.FindStringIndex(s); loc != nil {
		start, end = loc[0], loc[1]
	}
	if loc := bareHyphenTokenPattern.FindStringIndex(s); loc != nil {
		if start < 0 || loc[0] < start || (loc[0] == start && loc[1] > end) {
			start, end = loc[0], loc[1]
		}
	}
	for _, m := range credentialLabelTrigger.FindAllStringIndex(s, -1) {
		valueStart, valueEnd, terminated := labelledValueSpan(s, m[1])
		if !terminated || compactLength(s[valueStart:valueEnd]) == 0 {
			continue
		}
		if start < 0 || valueStart < start || (valueStart == start && valueEnd > end) {
			start, end = valueStart, valueEnd
			kind = kindForLabel(strings.ToLower(s[m[0]:m[1]]))
		}
	}
	return start, end, kind, start >= 0
}

// incompleteLabelledValue returns the earliest label trigger whose value has
// not reached a terminator. Everything from the trigger start stays held.
func incompleteLabelledValue(s string) (int, int, int, bool) {
	bestStart := -1
	var bestValueStart, bestValueEnd int
	for _, m := range credentialLabelTrigger.FindAllStringIndex(s, -1) {
		valueStart, valueEnd, terminated := labelledValueSpan(s, m[1])
		if terminated {
			continue
		}
		if bestStart < 0 || m[0] < bestStart {
			bestStart = m[0]
			bestValueStart, bestValueEnd = valueStart, valueEnd
		}
	}
	return bestStart, bestValueStart, bestValueEnd, bestStart >= 0
}

// labelledValueSpan scans the value after a label trigger. Whitespace does not
// end a value: a passphrase or a key echoed with spaces keeps every segment, so
// the scan crosses the whitespace while a value character follows it. Any other
// character is a hard terminator.
func labelledValueSpan(s string, triggerEnd int) (int, int, bool) {
	i := triggerEnd
	for i < len(s) && isSpace(s[i]) {
		i++
	}
	if i < len(s) && (s[i] == '"' || s[i] == '\'') {
		i++
	}
	start := i
	for i < len(s) {
		c := s[i]
		if isCredentialValueChar(c) {
			i++
			continue
		}
		if isSpace(c) {
			j := i
			for j < len(s) && isSpace(s[j]) {
				j++
			}
			if j < len(s) && isCredentialValueChar(s[j]) {
				i = j
				continue
			}
			return start, i, j < len(s)
		}
		return start, i, true
	}
	return start, i, false
}

// credentialHoldFrom returns the earliest index from which a credential could
// still start or continue. Everything before it is safe to publish.
func credentialHoldFrom(s string) int {
	best := bareCredentialHoldFrom(s)
	if triggerStart, _, _, ok := incompleteLabelledValue(s); ok && triggerStart < best {
		best = triggerStart
	}
	if start := partialLabelSuffix(s); start < best {
		best = start
	}
	return best
}

// bareCredentialHoldFrom returns the earliest incomplete bare credential
// candidate. A complete bare credential is removed by firstCredentialMatch.
func bareCredentialHoldFrom(s string) int {
	best := len(s)
	for _, token := range []string{"sk-", "sk_", "pk-", "pk_", "api-", "api_"} {
		for from := 0; ; {
			idx := indexFold(s[from:], token)
			if idx < 0 {
				break
			}
			start := from + idx
			if !wordBoundaryBefore(s, start) {
				from = start + len(token)
				continue
			}
			end := start + len(token)
			alnum := 0
			for end < len(s) && isAlnum(s[end]) && alnum < 16 {
				end++
				alnum++
			}
			switch {
			case alnum >= 16:
				if start < best {
					best = start
				}
				from = end
			case end < len(s):
				from = end + 1
			default:
				if start < best {
					best = start
				}
				from = len(s)
			}
		}
	}
	return best
}

// partialLabelSuffix returns the earliest suffix that could still complete a
// credential label. It keeps a split label word such as "api" | "-key:" from
// being published before the second fragment arrives.
func partialLabelSuffix(s string) int {
	best := len(s)
	for i := 0; i < len(s); i++ {
		if !wordBoundaryBefore(s, i) {
			continue
		}
		suffix := strings.TrimRight(s[i:], " \t\n\r\v\f")
		if suffix == "" {
			continue
		}
		norm := normalizeLabelSeparators(suffix)
		for _, prefix := range labelTriggerPrefixes {
			if strings.HasPrefix(prefix, norm) {
				if i < best {
					best = i
				}
				break
			}
		}
	}
	return best
}

func normalizeLabelSeparators(s string) string {
	var b strings.Builder
	sep := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isSpace(c) || c == '_' || c == '-' {
			if !sep {
				b.WriteByte(' ')
				sep = true
			}
			continue
		}
		sep = false
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// conclusionHoldFrom returns the earliest index from which a write conclusion
// could still start or continue. A conclusion cannot cross a sentence boundary.
func conclusionHoldFrom(s string) (int, bool) {
	boundary := strings.LastIndexAny(s, ".\n")
	best := len(s)
	for i := boundary + 1; i < len(s); i++ {
		if !wordBoundaryBefore(s, i) {
			continue
		}
		if conclusionCouldStartAt(s[i:]) && i < best {
			best = i
		}
	}
	if best < len(s) {
		return best, true
	}
	return 0, false
}

// conclusionCouldStartAt reports whether rest is a prefix of a write
// conclusion, from a partial start word through a partial completion word.
func conclusionCouldStartAt(rest string) bool {
	for _, start := range conclusionStartWords {
		if len(rest) < len(start) && strings.EqualFold(start[:len(rest)], rest) {
			return true
		}
		if len(rest) >= len(start) && strings.EqualFold(rest[:len(start)], start) {
			remainder := rest[len(start):]
			if len(remainder) > 40 {
				return false
			}
			last := lastWord(remainder)
			if last == "" {
				return true
			}
			for _, end := range conclusionEndWords {
				if len(last) <= len(end) && strings.EqualFold(end[:len(last)], last) {
					return true
				}
			}
			return false
		}
	}
	for _, start := range chineseConclusionStartWords {
		if strings.HasPrefix(rest, start) {
			remainder := rest[len(start):]
			for _, end := range chineseConclusionEndWords {
				if strings.Contains(remainder, end) {
					return false
				}
			}
			return true
		}
	}
	return false
}

func lastWord(s string) string {
	end := len(s)
	for end > 0 && !isAlnum(s[end-1]) && s[end-1] != '_' {
		end--
	}
	start := end
	for start > 0 && (isAlnum(s[start-1]) || s[start-1] == '_') {
		start--
	}
	return s[start:end]
}

func compactLength(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if !isSpace(s[i]) {
			n++
		}
	}
	return n
}

func indexFold(s, substr string) int {
	for i := 0; i+len(substr) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(substr)], substr) {
			return i
		}
	}
	return -1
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
	text := e.text.Finish()
	if text == "" {
		return nil
	}
	publishable, err := e.conclusion.Push(text)
	if err != nil {
		return err
	}
	return e.emitDelta(publishable)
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
