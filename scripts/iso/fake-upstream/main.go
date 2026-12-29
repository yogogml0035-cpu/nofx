// Command fake-upstream is the isolated rehearsal rig's model and exchange
// stand-in. It wraps trader/gate/gatefake for Gate APIv4 and implements the
// three model protocols the product speaks today. Every accepted request is
// recorded with a timestamp and can be exported through /counts.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"nofx/trader/gate/gatefake"
)

const (
	maxBodyBytes   = 1 << 20
	maxAccepts     = 1000
	maxBodyRecords = 200
)

// Accept is one request the fake accepted. KeyFP is a SHA-256 prefix, never
// the raw credential.
type Accept struct {
	At         time.Time `json:"at"`
	Kind       string    `json:"kind"`
	Protocol   string    `json:"protocol,omitempty"`
	Method     string    `json:"method,omitempty"`
	Host       string    `json:"host,omitempty"`
	Path       string    `json:"path"`
	KeyFP      string    `json:"key_fp,omitempty"`
	Model      string    `json:"model,omitempty"`
	TaskID     string    `json:"task_id,omitempty"`
	StepNo     string    `json:"step_no,omitempty"`
	Attempt    string    `json:"attempt,omitempty"`
	Stream     bool      `json:"stream,omitempty"`
	Probe      bool      `json:"probe,omitempty"`
	BodySHA256 string    `json:"body_sha256,omitempty"`
	BodyLen    int       `json:"body_len,omitempty"`
	Status     int       `json:"status,omitempty"`
	DurationMS int64     `json:"duration_ms,omitempty"`
}

// requestRecord keeps the body for the last few requests so later tickets can
// assert what the product actually sent.
type requestRecord struct {
	Accept
	Body string `json:"body,omitempty"`
}

type fake struct {
	gate   *gatefake.Server
	client *http.Client

	mu         sync.Mutex
	accepts    []Accept
	records    []requestRecord
	total      int
	byKind     map[string]int
	byKey      map[string]int
	delay      time.Duration
	statusCode int
	statusLeft int
	text       string
	script     *modelScript
	release    chan struct{}
}

// scriptedEvent is one SSE event of a model script. Event is the SSE event
// name the Anthropic protocol uses; Data is the JSON payload; Raw replaces
// Data for markers such as [DONE].
type scriptedEvent struct {
	Event string `json:"event,omitempty"`
	Data  any    `json:"data,omitempty"`
	Raw   string `json:"raw,omitempty"`
}

// modelScript is a controllable model response. It lets a test hold the tail
// of a stream until released, script interleaved tool fragments, or answer a
// streaming request with a plain JSON body. The default (no script) model
// behaviour is unchanged.
type modelScript struct {
	Protocol  string          `json:"protocol,omitempty"`
	Events    []scriptedEvent `json:"events"`
	HoldAfter int             `json:"hold_after,omitempty"`
	Status    int             `json:"status,omitempty"`
	Body      string          `json:"body,omitempty"`
	Once      bool            `json:"once"`
}

func newFake(keys []string, uid int64) *fake {
	gate := gatefake.New()
	if len(keys) == 0 {
		keys = []string{"iso-gate-key"}
	}
	for _, key := range keys {
		if key = strings.TrimSpace(key); key != "" {
			gate.SetAccount(key, uid)
		}
	}
	return &fake{
		gate:   gate,
		client: &http.Client{Timeout: 30 * time.Second},
		byKind: map[string]int{},
		byKey:  map[string]int{},
		text:   "ok",
	}
}

func (f *fake) record(a Accept, body string) {
	a.At = a.At.UTC()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.total++
	f.byKind[a.Kind]++
	if a.KeyFP != "" {
		f.byKey[a.KeyFP]++
	}
	f.accepts = append(f.accepts, a)
	if len(f.accepts) > maxAccepts {
		f.accepts = f.accepts[len(f.accepts)-maxAccepts:]
	}
	f.records = append(f.records, requestRecord{Accept: a, Body: body})
	if len(f.records) > maxBodyRecords {
		f.records = f.records[len(f.records)-maxBodyRecords:]
	}
}

func (f *fake) counts() (int, map[string]int, map[string]int, []Accept) {
	f.mu.Lock()
	defer f.mu.Unlock()
	accepts := make([]Accept, len(f.accepts))
	copy(accepts, f.accepts)
	return f.total, copyCounts(f.byKind), copyCounts(f.byKey), accepts
}

func copyCounts(in map[string]int) map[string]int {
	out := make(map[string]int, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func fingerprint(key string) string {
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:6])
}

func sha256Hex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		f.record(Accept{At: time.Now(), Kind: "egress_blocked", Method: r.Method, Host: r.Host,
			Path: r.URL.Path, Probe: r.Header.Get("X-NOFX-Probe") != ""}, "")
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	switch r.URL.Path {
	case "/healthz":
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	case "/counts":
		f.writeCounts(w)
	case "/requests":
		f.writeRequests(w, r)
	case "/admin/reset":
		f.reset()
		w.WriteHeader(http.StatusNoContent)
	case "/admin/delay":
		f.setDelay(w, r)
	case "/admin/status":
		f.setStatus(w, r)
	case "/admin/model/text":
		f.setText(w, r)
	case "/admin/model/script":
		f.setScript(w, r)
	case "/admin/model/release":
		f.releaseScript(w)
	case "/admin/model/clear":
		f.clearScript(w)
	case "/admin/gate/account":
		f.setGateAccount(w, r)
	case "/api/v4/futures/usdt/candlesticks":
		f.handleCandlesticks(w, r)
	case "/v1/chat/completions":
		f.handleModel(w, r, "openai_chat_completions")
	case "/v1/responses":
		f.handleModel(w, r, "openai_responses")
	case "/v1/messages":
		f.handleModel(w, r, "anthropic_messages")
	default:
		if isWebSocketUpgrade(r) {
			f.proxyGateWS(w, r)
			return
		}
		f.proxyGate(w, r)
	}
}

func (f *fake) handleCandlesticks(w http.ResponseWriter, r *http.Request) {
	interval := r.URL.Query().Get("interval")
	step := int64(60)
	switch interval {
	case "10s":
		step = 10
	case "5m":
		step = 300
	case "15m":
		step = 900
	case "1h":
		step = 3600
	case "4h":
		step = 14400
	case "1d":
		step = 86400
	case "7d":
		step = 604800
	case "30d":
		step = 2592000
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 20
	}
	if limit > 2000 {
		limit = 2000
	}
	now := time.Now().UTC().Unix()
	last := now - now%step
	rows := make([]map[string]any, 0, limit)
	for i := 0; i < limit; i++ {
		price := 50000.0 + float64(i%10)
		rows = append(rows, map[string]any{
			"t":   last - int64(limit-1-i)*step,
			"v":   "10",
			"o":   fmt.Sprintf("%.2f", price),
			"h":   fmt.Sprintf("%.2f", price+10),
			"l":   fmt.Sprintf("%.2f", price-10),
			"c":   fmt.Sprintf("%.2f", price+5),
			"sum": "1000.00",
		})
	}
	f.record(Accept{At: time.Now(), Kind: "exchange", Method: r.Method,
		Path: r.URL.Path, KeyFP: fingerprint(r.Header.Get("KEY"))}, "")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rows)
}

func (f *fake) writeCounts(w http.ResponseWriter) {
	total, byKind, byKey, accepts := f.counts()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"generated_at": time.Now().UTC(),
		"total":        total,
		"by_kind":      byKind,
		"by_key":       byKey,
		"accepts":      accepts,
	})
}

func (f *fake) writeRequests(w http.ResponseWriter, r *http.Request) {
	limit := maxBodyRecords
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= maxBodyRecords {
			limit = parsed
		}
	}
	f.mu.Lock()
	start := len(f.records) - limit
	if start < 0 {
		start = 0
	}
	out := make([]requestRecord, len(f.records)-start)
	copy(out, f.records[start:])
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"generated_at": time.Now().UTC(), "requests": out})
}

func (f *fake) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accepts = nil
	f.records = nil
	f.total = 0
	f.byKind = map[string]int{}
	f.byKey = map[string]int{}
}

func (f *fake) setDelay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MS int64 `json:"ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.MS < 0 {
		http.Error(w, `{"error":"ms must be a non-negative integer"}`, http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.delay = time.Duration(req.MS) * time.Millisecond
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fake) setStatus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code  int `json:"code"`
		Times int `json:"times"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Code < 400 || req.Code > 599 {
		http.Error(w, `{"error":"code must be an HTTP error status"}`, http.StatusBadRequest)
		return
	}
	if req.Times <= 0 {
		req.Times = 1
	}
	f.mu.Lock()
	f.statusCode = req.Code
	f.statusLeft = req.Times
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fake) setText(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"text is required"}`, http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.text = req.Text
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fake) setScript(w http.ResponseWriter, r *http.Request) {
	var script modelScript
	if err := json.NewDecoder(r.Body).Decode(&script); err != nil {
		http.Error(w, `{"error":"script must be JSON"}`, http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.script = &script
	if script.HoldAfter > 0 {
		f.release = make(chan struct{})
	} else {
		f.release = nil
	}
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fake) releaseScript(w http.ResponseWriter) {
	f.mu.Lock()
	if f.release != nil {
		close(f.release)
		f.release = nil
	}
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fake) clearScript(w http.ResponseWriter) {
	f.mu.Lock()
	f.script = nil
	f.release = nil
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// takeScript returns the queued script for the protocol. A persistent script
// (the default) stays armed for the next request; a one-shot script is
// consumed here.
func (f *fake) takeScript(protocol string) (*modelScript, <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.script == nil || (f.script.Protocol != "" && f.script.Protocol != protocol) {
		return nil, nil
	}
	script := f.script
	release := f.release
	if script.Once {
		f.script = nil
		f.release = nil
	}
	return script, release
}

func (f *fake) setGateAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key string `json:"key"`
		UID int64  `json:"uid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Key == "" {
		http.Error(w, `{"error":"key and uid are required"}`, http.StatusBadRequest)
		return
	}
	f.gate.SetAccount(req.Key, req.UID)
	w.WriteHeader(http.StatusNoContent)
}

func (f *fake) nextStatus() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statusLeft <= 0 {
		return 0
	}
	f.statusLeft--
	code := f.statusCode
	if f.statusLeft == 0 {
		f.statusCode = 0
	}
	return code
}

func (f *fake) currentDelay() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.delay
}

func (f *fake) currentText() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text
}

func (f *fake) handleModel(w http.ResponseWriter, r *http.Request, protocol string) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	var req struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	_ = json.Unmarshal(body, &req)

	key := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if key == "" {
		key = r.Header.Get("x-api-key")
	}
	accept := Accept{
		At: time.Now(), Kind: "model", Protocol: protocol, Method: r.Method, Path: r.URL.Path,
		KeyFP: fingerprint(key), Model: req.Model,
		TaskID: r.Header.Get("X-NOFX-Task-ID"), StepNo: r.Header.Get("X-NOFX-Step-No"),
		Attempt: r.Header.Get("X-NOFX-Attempt"), Stream: req.Stream,
		Probe: r.Header.Get("X-NOFX-Probe") != "", BodySHA256: sha256Hex(body), BodyLen: len(body),
	}
	if delay := f.currentDelay(); delay > 0 {
		time.Sleep(delay)
	}
	if code := f.nextStatus(); code != 0 {
		accept.Status = code
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]string{"type": "fake_upstream", "message": fmt.Sprintf("injected status %d", code)},
		})
		accept.DurationMS = time.Since(accept.At).Milliseconds()
		f.record(accept, string(body))
		return
	}
	if script, release := f.takeScript(protocol); script != nil {
		accept.Status = writeScript(w, script, release)
		accept.DurationMS = time.Since(accept.At).Milliseconds()
		f.record(accept, string(body))
		return
	}

	text := f.currentText()
	switch protocol {
	case "openai_chat_completions":
		if req.Stream {
			accept.Status = writeChatStream(w, req.Model, text)
		} else {
			accept.Status = writeChatJSON(w, req.Model, text)
		}
	case "openai_responses":
		if req.Stream {
			accept.Status = writeResponsesStream(w, req.Model, text)
		} else {
			accept.Status = writeResponsesJSON(w, req.Model, text)
		}
	case "anthropic_messages":
		if req.Stream {
			accept.Status = writeAnthropicStream(w, req.Model, text)
		} else {
			accept.Status = writeAnthropicJSON(w, req.Model, text)
		}
	default:
		accept.Status = http.StatusNotFound
		w.WriteHeader(http.StatusNotFound)
	}
	accept.DurationMS = time.Since(accept.At).Milliseconds()
	f.record(accept, string(body))
}

func writeJSON(w http.ResponseWriter, status int, value any) int {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
	return status
}

func writeChatJSON(w http.ResponseWriter, model, text string) int {
	return writeJSON(w, http.StatusOK, map[string]any{
		"id": "chatcmpl-fake", "object": "chat.completion", "created": 1, "model": model,
		"choices": []any{map[string]any{
			"index": 0, "message": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop",
		}},
		"usage": map[string]int{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
	})
}

func writeSSE(w http.ResponseWriter, events ...string) int {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	for _, event := range events {
		_, _ = io.WriteString(w, event+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
	return http.StatusOK
}

// writeScript replays a scripted model response. A hold_after index parks the
// tail until /admin/model/release, so a reader can observe the first segment
// before the stream completes.
func writeScript(w http.ResponseWriter, script *modelScript, release <-chan struct{}) int {
	if script.Status != 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(script.Status)
		_, _ = io.WriteString(w, script.Body)
		return script.Status
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	for i, event := range script.Events {
		if i == script.HoldAfter && release != nil {
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case <-release:
			case <-time.After(60 * time.Second):
				return http.StatusGatewayTimeout
			}
		}
		line := ""
		switch {
		case event.Raw != "":
			line = "data: " + event.Raw
		default:
			payload, _ := json.Marshal(event.Data)
			line = "data: " + string(payload)
			if event.Event != "" {
				line = "event: " + event.Event + "\n" + line
			}
		}
		_, _ = io.WriteString(w, line+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
	return http.StatusOK
}

func writeChatStream(w http.ResponseWriter, model, text string) int {
	chunk := func(delta map[string]any, finish any) string {
		payload, _ := json.Marshal(map[string]any{
			"id": "chatcmpl-fake", "object": "chat.completion.chunk", "created": 1, "model": model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		})
		return "data: " + string(payload)
	}
	return writeSSE(w,
		chunk(map[string]any{"role": "assistant", "content": text}, nil),
		chunk(map[string]any{}, "stop"),
		"data: [DONE]",
	)
}

func responsesOutput(text string) []any {
	return []any{map[string]any{
		"type": "message", "role": "assistant",
		"content": []any{map[string]any{"type": "output_text", "text": text}},
	}}
}

func writeResponsesJSON(w http.ResponseWriter, _ string, text string) int {
	return writeJSON(w, http.StatusOK, map[string]any{
		"id": "resp_fake", "status": "completed", "output": responsesOutput(text),
		"usage": map[string]int{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
	})
}

func writeResponsesStream(w http.ResponseWriter, _ string, text string) int {
	created, _ := json.Marshal(map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_fake", "status": "in_progress"}})
	delta, _ := json.Marshal(map[string]any{
		"type": "response.output_text.delta", "item_id": "msg_fake", "output_index": 0, "content_index": 0, "delta": text,
	})
	completed, _ := json.Marshal(map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id": "resp_fake", "status": "completed", "output": responsesOutput(text),
			"usage": map[string]int{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
		},
	})
	return writeSSE(w, "data: "+string(created), "data: "+string(delta), "data: "+string(completed))
}

func writeAnthropicJSON(w http.ResponseWriter, model, text string) int {
	return writeJSON(w, http.StatusOK, map[string]any{
		"id": "msg_fake", "type": "message", "role": "assistant", "model": model,
		"content":     []any{map[string]any{"type": "text", "text": text}},
		"stop_reason": "end_turn",
		"usage":       map[string]int{"input_tokens": 1, "output_tokens": 1},
	})
}

func writeAnthropicStream(w http.ResponseWriter, model, text string) int {
	event := func(name string, value any) string {
		payload, _ := json.Marshal(value)
		return "event: " + name + "\ndata: " + string(payload)
	}
	return writeSSE(w,
		event("message_start", map[string]any{"type": "message_start", "message": map[string]any{
			"id": "msg_fake", "type": "message", "role": "assistant", "model": model,
			"content": []any{}, "stop_reason": nil, "usage": map[string]int{"input_tokens": 1, "output_tokens": 0},
		}}),
		event("content_block_start", map[string]any{"type": "content_block_start", "index": 0,
			"content_block": map[string]any{"type": "text", "text": ""}}),
		event("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0,
			"delta": map[string]any{"type": "text_delta", "text": text}}),
		event("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}),
		event("message_delta", map[string]any{"type": "message_delta",
			"delta": map[string]any{"stop_reason": "end_turn"}, "usage": map[string]int{"output_tokens": 1}}),
		event("message_stop", map[string]any{"type": "message_stop"}),
	)
}

func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") &&
		strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade")
}

var hopByHop = map[string]bool{
	"Connection": true, "Keep-Alive": true, "Proxy-Authenticate": true, "Proxy-Authorization": true,
	"Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
}

func copyHeaders(dst, src http.Header) {
	for key, values := range src {
		if isHopByHop(key) {
			continue
		}
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

func isHopByHop(key string) bool { return hopByHop[http.CanonicalHeaderKey(key)] }

func (f *fake) proxyGate(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	target := f.gate.URL + strings.TrimPrefix(r.URL.Path, "/api/v4")
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, bytes.NewReader(body))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	copyHeaders(req.Header, r.Header)
	start := time.Now()
	resp, err := f.client.Do(req)
	if err != nil {
		f.record(Accept{At: start, Kind: "exchange", Method: r.Method, Path: r.URL.Path,
			KeyFP: fingerprint(r.Header.Get("KEY")), Status: http.StatusBadGateway,
			Probe: r.Header.Get("X-NOFX-Probe") != "", BodySHA256: sha256Hex(body), BodyLen: len(body),
			DurationMS: time.Since(start).Milliseconds()}, string(body))
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	copyHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	f.record(Accept{At: start, Kind: "exchange", Method: r.Method, Path: r.URL.Path,
		KeyFP: fingerprint(r.Header.Get("KEY")), TaskID: r.Header.Get("X-NOFX-Task-ID"),
		StepNo: r.Header.Get("X-NOFX-Step-No"), Probe: r.Header.Get("X-NOFX-Probe") != "",
		BodySHA256: sha256Hex(body), BodyLen: len(body), Status: resp.StatusCode,
		DurationMS: time.Since(start).Milliseconds()}, string(body))
}

func (f *fake) proxyGateWS(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	client, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer client.Close()
	target := f.gate.WSURL + r.URL.Path
	headers := http.Header{}
	for _, key := range []string{"KEY", "SIGN", "Timestamp", "X-Gate-Channel-Id", "X-Gate-Size-Decimal"} {
		if value := r.Header.Get(key); value != "" {
			headers.Set(key, value)
		}
	}
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	upstream, _, err := dialer.Dial(target, headers)
	if err != nil {
		f.record(Accept{At: time.Now(), Kind: "exchange_ws", Method: r.Method, Path: r.URL.Path,
			KeyFP: fingerprint(r.Header.Get("KEY")), Status: http.StatusBadGateway}, "")
		return
	}
	defer upstream.Close()
	f.record(Accept{At: time.Now(), Kind: "exchange_ws", Method: r.Method, Path: r.URL.Path,
		KeyFP: fingerprint(r.Header.Get("KEY")), Status: http.StatusOK}, "")
	errc := make(chan error, 2)
	go func() {
		for {
			messageType, message, err := client.ReadMessage()
			if err != nil {
				errc <- err
				return
			}
			if err := upstream.WriteMessage(messageType, message); err != nil {
				errc <- err
				return
			}
		}
	}()
	go func() {
		for {
			messageType, message, err := upstream.ReadMessage()
			if err != nil {
				errc <- err
				return
			}
			if err := client.WriteMessage(messageType, message); err != nil {
				errc <- err
				return
			}
		}
	}()
	<-errc
}

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func main() {
	addr := env("LISTEN_ADDR", ":8090")
	uid, err := strconv.ParseInt(env("FAKE_GATE_UID", "9001"), 10, 64)
	if err != nil {
		log.Fatalf("fake-upstream: invalid FAKE_GATE_UID: %v", err)
	}
	keys := strings.Split(os.Getenv("FAKE_GATE_KEYS"), ",")
	f := newFake(keys, uid)
	log.Printf("fake-upstream listening on %s with %d gate key(s)", addr, len(keys))
	log.Fatal(http.ListenAndServe(addr, f))
}
