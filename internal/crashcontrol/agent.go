package crashcontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// NodeStatus is the agent’s observation of one operating-system process. The board
// displays the process state alongside the latest usable ledger observation.
type NodeStatus struct {
	ID    string `json:"id"`
	Role  string `json:"role"`
	State string `json:"state"`
	// Last reported bank height or reader height. Nil means the height is unknown;
	// zero is a valid height.
	Height *uint64 `json:"height,omitempty"`
	// Ledger timestamp associated with Height.
	LedgerTime string `json:"ledgerTime,omitempty"`
	// Wall-clock time when the worker recorded the observation.
	ObservedAt string `json:"observedAt,omitempty"`
	PID        int    `json:"pid,omitempty"`
	Stale      bool   `json:"stale"`
	Error      string `json:"error,omitempty"`
}

// Telemetry contains only a persisted public height, never account data. The
// worker publishes this local observation without admitting protocol requests.
type Telemetry struct {
	PID int `json:"pid"`
	// Linux process start time in clock ticks; together with PID it identifies the
	// worker instance.
	ProcessStartTicks string `json:"processStartTicks"`
	// Last reported bank height or reader height. Nil means the height is unknown;
	// zero is a valid height.
	Height *uint64 `json:"height"`
	// Ledger timestamp associated with Height.
	LedgerTime string `json:"ledgerTime,omitempty"`
	// Wall-clock time when the worker recorded the observation.
	ObservedAt string `json:"observedAt"`
}

// runner executes a service-manager query or control on behalf of the local agent.
// Tests supply a substitute for the host service manager.
type runner func(context.Context, ...string) ([]byte, error)

// localNode serializes administrative actions on one configured worker. Separate
// workers can be controlled independently.
type localNode struct {
	config Node
	action sync.Mutex
}

// Agent is the crash-board’s representative on a worker host. It checks the
// controller’s TLS identity, looks up the named service, and asks the OS to observe or
// control the process. It operates outside the DISSY scheduler.
type Agent struct {
	// Required DNS name in the controller’s authenticated certificate.
	controller string
	// Maps each allowed ID to its local service and its action lock.
	nodes map[string]*localNode
	// Invokes the local service manager. Tests can supply its answers.
	run runner
	// Reads OS process state and start time for a PID.
	process func(int) (string, string, error)
	// Reads a status file written by a worker.
	read func(string) ([]byte, error)
	// Wall clock for checking the age of an observation.
	now func() time.Time
}

// New builds the local worker roster and installs the OS operations used by the agent.
func New(config Config) (*Agent, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	agent := &Agent{controller: config.ControllerName, nodes: map[string]*localNode{}, process: processInfo, now: time.Now,
		read: readTelemetry,
		run: func(ctx context.Context, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, "/usr/bin/systemctl", args...).Output()
		},
	}
	for _, node := range config.Nodes {
		agent.nodes[node.ID] = &localNode{config: node}
	}
	return agent, nil
}

// Handler exposes observations and controls to the configured board controller through
// the agent’s authenticated listener.
func (agent *Agent) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", agent.statusHTTP)
	mux.HandleFunc("POST /action", agent.actionHTTP)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.TLS == nil || !authorized(*r.TLS, agent.controller) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "controller authentication required"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// statusHTTP reports the agent’s observation of the requested worker.
func (agent *Agent) statusHTTP(w http.ResponseWriter, r *http.Request) {
	node := agent.nodes[r.URL.Query().Get("id")]
	if node == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown worker"})
		return
	}
	writeJSON(w, http.StatusOK, agent.status(r.Context(), node.config))
}

// actionHTTP looks up a configured worker and applies one permitted OS action while
// holding that worker’s action lock.
func (agent *Agent) actionHTTP(w http.ResponseWriter, r *http.Request) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "JSON required"})
		return
	}
	var request struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid action"})
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expected one action"})
		return
	}
	node := agent.nodes[request.ID]
	if node == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown worker"})
		return
	}
	args, err := actionArgs(node.config.Unit, request.Action)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown action"})
		return
	}
	node.action.Lock()
	defer node.action.Unlock()
	// This deadline bounds only the local administrative command. A timeout is
	// reported as uncertain; it does not classify or cancel any protocol work.
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if _, err := agent.run(ctx, args...); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "control action did not complete; refresh status before retrying"})
		return
	}
	writeJSON(w, http.StatusOK, agent.status(r.Context(), node.config))
}

// actionArgs translates the board’s four teaching controls into fixed service-manager
// arguments for the configured unit.
func actionArgs(unit, action string) ([]string, error) {
	whom := "--kill-whom=all"
	if strings.HasPrefix(unit, "dissy-bank7@") {
		// Each group unit runs one Go worker. On Ubuntu, signalling all can
		// kill that worker but report a failure signalling auxiliary processes.
		whom = "--kill-whom=main"
	}
	switch action {
	case "crash":
		return []string{"kill", whom, "--signal=SIGKILL", "--", unit}, nil
	case "pause":
		return []string{"kill", whom, "--signal=SIGSTOP", "--", unit}, nil
	case "resume":
		return []string{"kill", whom, "--signal=SIGCONT", "--", unit}, nil
	case "recover":
		return []string{"start", "--", unit}, nil
	default:
		return nil, errors.New("unknown action")
	}
}

// status reads service state from the OS and ledger height from the worker’s telemetry.
// A live worker’s PID and process start time must match before the two observations are
// combined.
func (agent *Agent) status(ctx context.Context, node Node) NodeStatus {
	status := NodeStatus{ID: node.ID, Role: node.Role, State: "unknown", Stale: true}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := agent.run(ctx, "show", "--property=LoadState,ActiveState,MainPID", "--", node.Unit)
	if err != nil {
		status.Error = "process status unavailable"
		return status
	}
	properties := map[string]string{}
	for _, line := range strings.Split(string(output), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			properties[key] = value
		}
	}
	if properties["LoadState"] != "loaded" {
		status.Error = "configured worker service unavailable"
		return status
	}
	pid, err := strconv.Atoi(properties["MainPID"])
	if err != nil || pid < 0 {
		status.Error = "invalid process status"
		return status
	}
	status.PID = pid
	start := ""
	switch properties["ActiveState"] {
	case "inactive", "failed":
		status.State = "stopped"
	case "active":
		if pid == 0 {
			status.Error = "worker process unavailable"
			break
		}
		state, ticks, err := agent.process(pid)
		if err != nil {
			status.Error = "process observation changed; refresh"
			break
		}
		start = ticks
		switch state {
		case "T", "t":
			status.State = "paused"
		case "Z", "X", "x":
			status.State = "stopped"
		default:
			status.State = "running"
		}
	default:
		status.Error = "worker service is transitioning"
	}
	data, err := agent.read(node.StatusFile)
	if err != nil {
		return status
	}
	var observation Telemetry
	if json.Unmarshal(data, &observation) != nil || observation.PID <= 0 || observation.ProcessStartTicks == "" {
		return status
	}
	observedAt, err := time.Parse(time.RFC3339Nano, observation.ObservedAt)
	if err != nil {
		return status
	}
	if observation.LedgerTime != "" {
		if _, err := time.Parse(time.RFC3339Nano, observation.LedgerTime); err != nil {
			return status
		}
	}
	if status.State == "running" || status.State == "paused" {
		if observation.PID != pid || observation.ProcessStartTicks != start {
			return status
		}
	}
	if status.State == "unknown" {
		return status
	}
	status.Height, status.LedgerTime, status.ObservedAt = observation.Height, observation.LedgerTime, observation.ObservedAt
	// Only the observation can become stale with time. The process state above
	// still comes from the OS; this is not evidence of a failed participant.
	age := agent.now().Sub(observedAt)
	status.Stale = status.State != "running" || status.Height == nil || age > 5*time.Second || age < -5*time.Second
	return status
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// Serve exposes only this supervisor's fixed workers, over mutual TLS.
func Serve(ctx context.Context, config Config) error {
	agent, err := New(config)
	if err != nil {
		return err
	}
	tlsConfig, err := config.TLSConfig()
	if err != nil {
		return err
	}
	server := &http.Server{Addr: config.ListenAddress, Handler: agent.Handler(), TLSConfig: tlsConfig,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 25 * time.Second, IdleTimeout: 30 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServeTLS("", "") }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		_ = server.Close()
		err := <-done
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("control server: %w", err)
	}
}
