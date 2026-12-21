// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package execution

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ayode-institute/hartebeest/internal/config"
	"github.com/ayode-institute/hartebeest/internal/klipspringer"
)

// questionBroker is Hartebeest's per-run callback endpoint. A step's
// Klipspringer question tool posts here; when an arbiter is configured the
// broker launches one arbiter instance for that question and returns its
// decision. With no arbiter configured no broker is started and the question
// tool escalates directly.
type questionBroker struct {
	configuration *config.Config
	options       Options
	planning      planningRecord
	runDir        string
	socketPath    string
	token         string
	listener      net.Listener
	server        *http.Server

	mu   sync.Mutex
	step *questionStep
}

// questionStep is the step a callback belongs to. A question for any other step
// is refused, so a late or forged callback cannot borrow another instance.
type questionStep struct {
	ID          string
	State       string
	Agent       string
	InstanceDir string
	Leaf        string
	IssueRef    string
}

// questionRequest is the callback body the Klipspringer question tool posts.
type questionRequest struct {
	Step          string          `json:"step"`
	CorrelationID string          `json:"correlationId"`
	Question      json.RawMessage `json:"question"`
}

// questionResponse is the decision the question tool receives. It is the same
// vocabulary the old in-step responder returned, so the step sees one contract.
type questionResponse struct {
	Decision  string   `json:"decision"`
	Answer    string   `json:"answer,omitempty"`
	Artifacts []string `json:"artifacts,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	Owner     string   `json:"owner,omitempty"`
}

// newQuestionBroker starts the callback listener when the configuration names
// an arbiter. No arbiter means no listener: questions go directly to the owner.
func newQuestionBroker(configuration *config.Config, options Options, planning planningRecord, runDir string) (*questionBroker, error) {
	if configuration == nil || strings.TrimSpace(configuration.ArbiterAgent()) == "" {
		return nil, nil
	}
	socketPath := questionSocketPath(options.TmpRoot, runDir)
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o700); err != nil {
		return nil, fmt.Errorf("create question callback directory: %w", err)
	}
	if err := os.Remove(socketPath); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("clear stale question callback socket: %w", err)
	}
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("listen question callback socket %s: %w", socketPath, err)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		listener.Close()
		os.Remove(socketPath)
		return nil, fmt.Errorf("protect question callback socket: %w", err)
	}
	token := klipspringer.RandomSecret()
	if token == "" {
		listener.Close()
		os.Remove(socketPath)
		return nil, fmt.Errorf("could not generate a question callback token")
	}
	broker := &questionBroker{
		configuration: configuration, options: options, planning: planning,
		runDir: runDir, socketPath: socketPath, token: token, listener: listener,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/question", broker.handle)
	broker.server = &http.Server{Handler: mux, ReadHeaderTimeout: 15 * time.Second}
	go func() {
		_ = broker.server.Serve(listener)
	}()
	return broker, nil
}

// questionSocketPath keeps the Unix socket path short enough for sockaddr_un.
// The run directory can be long; the socket name is derived from its digest.
func questionSocketPath(tmpRoot, runDir string) string {
	sum := sha256.Sum256([]byte(runDir))
	name := "hartebeest-question-" + hex.EncodeToString(sum[:8]) + ".sock"
	base := strings.TrimSpace(tmpRoot)
	if base == "" || !filepath.IsAbs(base) {
		base = os.TempDir()
	}
	path := filepath.Join(base, name)
	if len(path) > 100 {
		path = filepath.Join(os.TempDir(), name)
	}
	return path
}

// SocketPath is the specification Hartebeest passes into the step environment.
func (b *questionBroker) SocketPath() string { return b.socketPath }

// Token is the bearer token for the callback socket.
func (b *questionBroker) Token() string { return b.token }

// SetStep makes one step the current callback owner. It is called before the
// step launches and replaced by the next step.
func (b *questionBroker) SetStep(step questionStep) {
	b.mu.Lock()
	copy := step
	b.step = &copy
	b.mu.Unlock()
}

// ClearStep removes the current step owner.
func (b *questionBroker) ClearStep() {
	b.mu.Lock()
	b.step = nil
	b.mu.Unlock()
}

func (b *questionBroker) currentStep() *questionStep {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.step == nil {
		return nil
	}
	copy := *b.step
	return &copy
}

// Close stops the listener and removes the socket. It closes active callbacks
// rather than waiting them out: an arbiter still running belongs to a run that
// is ending, and its request context must cancel so it is stopped.
func (b *questionBroker) Close() {
	if b == nil {
		return
	}
	_ = b.server.Close()
	_ = b.listener.Close()
	_ = os.Remove(b.socketPath)
}

func (b *questionBroker) handle(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost || request.URL.Path != "/question" {
		http.NotFound(writer, request)
		return
	}
	expected := "Bearer " + b.token
	if subtle.ConstantTimeCompare([]byte(request.Header.Get("Authorization")), []byte(expected)) != 1 {
		http.Error(writer, "forbidden", http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(io.LimitReader(request.Body, 2<<20))
	if err != nil {
		writeQuestionResponse(writer, questionResponse{Decision: arbiterEscalate, Reason: "question callback body is unreadable", Owner: "human:operator"})
		return
	}
	var callback questionRequest
	if err := json.Unmarshal(body, &callback); err != nil {
		writeQuestionResponse(writer, questionResponse{Decision: arbiterEscalate, Reason: "question callback is malformed", Owner: "human:operator"})
		return
	}
	if strings.TrimSpace(callback.Step) == "" || strings.TrimSpace(callback.CorrelationID) == "" || len(callback.Question) == 0 {
		writeQuestionResponse(writer, questionResponse{Decision: arbiterEscalate, Reason: "question callback needs step, correlationId and question", Owner: "human:operator"})
		return
	}
	step := b.currentStep()
	if step == nil || step.ID != callback.Step {
		writeQuestionResponse(writer, questionResponse{Decision: arbiterEscalate, Reason: "the arbiter is not attached to step " + callback.Step, Owner: "human:operator"})
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), arbiterBudget)
	defer cancel()
	decision, err := runArbiter(ctx, b.configuration, b.options, b.planning, arbiterQuestion{
		Step: step.ID, State: step.State, Agent: step.Agent,
		CorrelationID: callback.CorrelationID, InstanceDir: step.InstanceDir,
		RunDir: b.runDir, Leaf: step.Leaf, IssueRef: step.IssueRef,
		Question: callback.Question,
	})
	if err != nil {
		writeQuestionResponse(writer, questionResponse{
			Decision: arbiterEscalate, Reason: "arbiter unavailable: " + err.Error(), Owner: "human:operator",
		})
		return
	}
	response := questionResponse{Decision: decision.Decision}
	switch decision.Decision {
	case arbiterAnswer:
		response.Answer = decision.Answer
		response.Artifacts = decision.Artifacts
	case arbiterEscalate:
		response.Reason = decision.Reason
		response.Owner = decision.Owner
	case arbiterStop:
		response.Reason = decision.Reason
	}
	writeQuestionResponse(writer, response)
}

func writeQuestionResponse(writer http.ResponseWriter, response questionResponse) {
	writer.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(writer).Encode(response)
}
