package harness

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ServerOptions configures the Harness protocol listener.
type ServerOptions struct {
	ProtocolVersion string
	Identity        func(*http.Request) (Identity, error)
}

// Server serves the backend-to-Harness internal protocol over mTLS.
type Server struct {
	service  *Service
	identity func(*http.Request) (Identity, error)
	handler  http.Handler
	http     *http.Server
}

// NewServer builds a Harness protocol server.
func NewServer(svc *Service, opts ServerOptions) *Server {
	identity := opts.Identity
	if identity == nil {
		identity = IdentityFromRequest
	}
	s := &Server{service: svc, identity: identity}
	s.handler = s.buildHandler()
	return s
}

func (s *Server) buildHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/harness/v1/tasks/accept", s.handleTaskAccept)
	mux.HandleFunc("/harness/v1/tasks/cancel", s.handleCancel)
	mux.HandleFunc("/harness/v1/tasks/", s.handleTaskPath)
	return mux
}

// Handler returns the protocol HTTP handler.
func (s *Server) Handler() http.Handler { return s.handler }

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// Start serves the protocol on a mutual-TLS listener.
func (s *Server) Start(addr string, tlsCfg *tls.Config) error {
	ln, err := NewListener(addr, tlsCfg)
	if err != nil {
		return err
	}
	s.http = &http.Server{Handler: s.handler}
	return s.http.Serve(ln)
}

// Shutdown stops the listener.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.http == nil {
		return nil
	}
	return s.http.Shutdown(ctx)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func (s *Server) handleTaskAccept(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeError(w, http.StatusMethodNotAllowed, errors.New("harness: method not allowed"))
		return
	}
	env, _, ok := s.readEnvelope(w, r, BackendToHarness)
	if !ok {
		return
	}
	var req AcceptRequest
	if err := decodeStrictJSON(env.Payload, &req); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	acceptance, err := s.service.Accept(r.Context(), req)
	if err != nil {
		s.writeError(w, statusForError(err), err)
		return
	}
	payload, _ := json.Marshal(acceptance)
	s.writeEnvelope(w, http.StatusOK, Envelope{
		Version: ProtocolVersion, Type: MsgTaskAccepted,
		TaskID: acceptance.Task.ID, Attempt: acceptance.Task.Attempt,
		From: ServiceHarness, To: ServiceBackend, Role: acceptance.Task.Role,
		Payload: payload, Timestamp: time.Now().UTC(),
	})
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeError(w, http.StatusMethodNotAllowed, errors.New("harness: method not allowed"))
		return
	}
	env, _, ok := s.readEnvelope(w, r, BackendToHarness)
	if !ok {
		return
	}
	var req CancelRequest
	if err := decodeStrictJSON(env.Payload, &req); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	result, err := s.service.Cancel(r.Context(), req)
	if err != nil {
		s.writeError(w, statusForError(err), err)
		return
	}
	payload, _ := json.Marshal(result)
	s.writeEnvelope(w, http.StatusOK, Envelope{
		Version: ProtocolVersion, Type: MsgCancel,
		TaskID: req.TaskID, Attempt: req.Attempt,
		From: ServiceHarness, To: ServiceBackend, Role: env.Role,
		Payload: payload, Timestamp: time.Now().UTC(),
	})
}

func (s *Server) handleTaskPath(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/harness/v1/tasks/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" {
		s.writeError(w, http.StatusNotFound, errors.New("harness: route not found"))
		return
	}
	taskID := parts[0]
	switch {
	case len(parts) == 2 && parts[1] == "status" && r.Method == http.MethodGet:
		s.handleTaskStatus(w, r, taskID)
	case len(parts) == 2 && parts[1] == "events" && r.Method == http.MethodGet:
		s.handleTaskEvents(w, r, taskID)
	case len(parts) == 3 && parts[1] == "events" && parts[2] == "ack" && r.Method == http.MethodPost:
		s.handleEventAck(w, r, taskID)
	default:
		s.writeError(w, http.StatusNotFound, errors.New("harness: route not found"))
	}
}

func (s *Server) handleTaskStatus(w http.ResponseWriter, r *http.Request, taskID string) {
	if _, err := RequirePeerRole(r, ServiceBackend); err != nil {
		s.writeError(w, http.StatusUnauthorized, err)
		return
	}
	task, err := s.service.Status(r.Context(), taskID)
	if err != nil {
		s.writeError(w, statusForError(err), err)
		return
	}
	payload, _ := json.Marshal(task)
	s.writeEnvelope(w, http.StatusOK, Envelope{
		Version: ProtocolVersion, Type: MsgTaskStatus,
		TaskID: task.ID, Attempt: task.Attempt, Role: task.Role,
		From: ServiceHarness, To: ServiceBackend,
		Payload: payload, Timestamp: time.Now().UTC(),
	})
}

func (s *Server) handleTaskEvents(w http.ResponseWriter, r *http.Request, taskID string) {
	if _, err := RequirePeerRole(r, ServiceBackend); err != nil {
		s.writeError(w, http.StatusUnauthorized, err)
		return
	}
	attempt, err := strconv.Atoi(r.URL.Query().Get("attempt"))
	if err != nil || attempt <= 0 {
		s.writeError(w, http.StatusBadRequest, errors.New("harness: attempt query parameter is required"))
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	task, err := s.service.Status(r.Context(), taskID)
	if err != nil {
		s.writeError(w, statusForError(err), err)
		return
	}
	events, err := s.service.PendingEvents(r.Context(), taskID, attempt, after)
	if err != nil {
		s.writeError(w, statusForError(err), err)
		return
	}
	payload, _ := json.Marshal(map[string]any{"attempt": attempt, "after": after, "events": events})
	s.writeEnvelope(w, http.StatusOK, Envelope{
		Version: ProtocolVersion, Type: MsgProgress,
		TaskID: taskID, Attempt: attempt, Role: task.Role,
		From: ServiceHarness, To: ServiceBackend,
		Payload: payload, Timestamp: time.Now().UTC(),
	})
}

func (s *Server) handleEventAck(w http.ResponseWriter, r *http.Request, taskID string) {
	env, _, ok := s.readEnvelope(w, r, BackendToHarness)
	if !ok {
		return
	}
	if env.TaskID != taskID {
		s.writeError(w, http.StatusBadRequest, errors.New("harness: envelope task_id does not match the request path"))
		return
	}
	var req AckRequest
	if err := decodeStrictJSON(env.Payload, &req); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	acked, err := s.service.AckEvents(r.Context(), taskID, req.Attempt, req.Seqs)
	if err != nil {
		s.writeError(w, statusForError(err), err)
		return
	}
	pruned, err := s.service.PruneAckedEvents(r.Context(), taskID, req.Attempt, maxSeq(req.Seqs))
	if err != nil {
		s.writeError(w, statusForError(err), err)
		return
	}
	payload, _ := json.Marshal(map[string]any{"attempt": req.Attempt, "acked": acked, "pruned": pruned})
	s.writeEnvelope(w, http.StatusOK, Envelope{
		Version: ProtocolVersion, Type: MsgEventAck,
		TaskID: taskID, Attempt: req.Attempt, Role: env.Role,
		From: ServiceHarness, To: ServiceBackend,
		Payload: payload, Timestamp: time.Now().UTC(),
	})
}

func maxSeq(seqs []int64) int64 {
	var max int64
	for _, seq := range seqs {
		if seq > max {
			max = seq
		}
	}
	return max
}

func (s *Server) readEnvelope(w http.ResponseWriter, r *http.Request, dir Direction) (Envelope, Identity, bool) {
	var env Envelope
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return env, Identity{}, false
	}
	if dec.More() {
		s.writeError(w, http.StatusBadRequest, errors.New("unexpected trailing JSON"))
		return env, Identity{}, false
	}
	peer, err := s.identity(r)
	if err != nil {
		s.writeError(w, http.StatusUnauthorized, err)
		return env, Identity{}, false
	}
	if err := env.ValidatePeer(dir, peer); err != nil {
		status := http.StatusBadRequest
		var pe *ProtocolError
		if errors.As(err, &pe) {
			switch pe.Code {
			case "UNAUTHENTICATED", "SPOOFED_IDENTITY", "UNAUTHORIZED_PEER":
				status = http.StatusUnauthorized
			case "VERSION_MISMATCH":
				_ = s.service.RecordProtocolReject(r.Context(), ProtocolReject{
					Version: env.Version, Supported: ProtocolVersion, TaskID: env.TaskID,
					FromRole: env.From, MessageType: env.Type, Reason: pe.Message,
					PayloadDigest: digestBytes(env.Payload), Recoverable: true,
					CreatedAt: time.Now().UTC(),
				})
			}
		}
		s.writeError(w, status, err)
		return env, peer, false
	}
	return env, peer, true
}

func (s *Server) writeEnvelope(w http.ResponseWriter, status int, env Envelope) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(env)
}

func (s *Server) writeError(w http.ResponseWriter, status int, err error) {
	code, message, recoverable := "INTERNAL", err.Error(), false
	var pe *ProtocolError
	if errors.As(err, &pe) {
		code, message, recoverable = pe.Code, pe.Message, pe.Recoverable
	}
	payload, _ := json.Marshal(map[string]any{
		"code": code, "message": message, "recoverable": recoverable,
	})
	s.writeEnvelope(w, status, Envelope{
		Version: ProtocolVersion, Type: MsgError,
		From: ServiceHarness, To: ServiceBackend,
		Payload: payload, Timestamp: time.Now().UTC(),
	})
}

func statusForError(err error) int {
	switch {
	case errors.Is(err, ErrTaskNotFound), errors.Is(err, ErrStepNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrTaskConflict), errors.Is(err, ErrStepConflict),
		errors.Is(err, ErrActionNotExecutable), errors.Is(err, ErrBudgetExhausted):
		return http.StatusConflict
	case errors.Is(err, ErrUnauthenticated):
		return http.StatusUnauthorized
	default:
		return http.StatusBadRequest
	}
}

func decodeStrictJSON(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("unexpected trailing JSON")
	}
	return nil
}
