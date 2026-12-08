// Package crashboard is an observation and administration boundary outside the
// bank protocol. Its clocks bound web requests and login sessions, never bank
// progress or an inference that a protocol participant has failed.
package crashboard

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const base = "/crash-board/"
const cookieName = "__Secure-dissy-crashboard"

//go:embed static/index.html static/style.css static/app.js
var assets embed.FS

// Node is a fixed bank server or reader on the board. The browser names it by ID.
// When the board connects to URL, it authenticates the agent using ServerName.
type Node struct {
	ID         string `json:"id"`
	Role       string `json:"role"`
	URL        string `json:"url"`
	ServerName string `json:"serverName"`
}

// ReaderLink supplies the public wallet-facing URL for a named reader in the diagram.
type ReaderLink struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// Config belongs in a private server file. None of its management addresses,
// credentials or password hash is sent to the public browser.
type Config struct {
	// Bank network shown on the board.
	NID           string `json:"nid,omitempty"`
	ListenAddress string `json:"listenAddress"`
	// Expected HTTPS origin for browser control requests.
	PublicOrigin string `json:"publicOrigin"`
	// Bcrypt hash checked when someone unlocks the controls.
	PasswordHash string `json:"passwordHash"`
	// Trust root for the private connections from the board to the control agents.
	TLSCA string `json:"tlsCA"`
	// Client certificate presented by the board to each agent. TLSKey holds its
	// private key.
	TLSCert string `json:"tlsCert"`
	TLSKey  string `json:"tlsKey"`
	// The fixed list of workers the board can observe and control.
	Nodes []Node `json:"nodes"`
	// Public wallet and reader links appear alongside the diagram.
	WalletURL  string       `json:"walletURL"`
	ReaderURLs []ReaderLink `json:"readerURLs"`
}

// NodeStatus is the public observation the board renders for one worker. Height may be
// unavailable even when the status request itself succeeds.
type NodeStatus struct {
	ID    string `json:"id"`
	Role  string `json:"role"`
	State string `json:"state"`
	// Nil means unknown. A new bank can legitimately report height zero.
	Height     *uint64 `json:"height,omitempty"`
	LedgerTime string  `json:"ledgerTime,omitempty"`
	// Time the worker recorded its observation, as distinct from the ledger time.
	ObservedAt string `json:"observedAt,omitempty"`
	PID        int    `json:"pid,omitempty"`
	Error      string `json:"error,omitempty"`
	// Whether the displayed telemetry may be out of date.
	Stale bool `json:"stale"`
}

// supervisor connects the board to the host agents that own the worker processes.
type supervisor interface {
	// Status reads the latest process and ledger observations for one worker.
	Status(context.Context, Node) (NodeStatus, error)
	// Action requests a process operation and returns the resulting observation.
	Action(context.Context, Node, string) (NodeStatus, error)
}

// session records one browser’s permission to use the controls until expiry.
// A control request must carry this session’s CSRF token.
type session struct {
	csrf    string
	expires time.Time
}

// Server serves the public crash-board diagram and authenticates administrative
// requests. Its only route to a worker process is the configured supervisor.
type Server struct {
	config Config
	remote supervisor
	mux    *http.ServeMux
	// Protects the browser unlock sessions. Worker observations have their own lock.
	mu       sync.Mutex
	sessions map[string]session
	// Bound simultaneous expensive password checks at the web boundary. This
	// does not restrict protocol delivery, retries, or authenticated controls.
	passwordChecks chan struct{}
	// Protects the shared status cache and its last refresh time.
	statusMu sync.Mutex
	statusAt time.Time
	statuses []NodeStatus
}

// New validates the board configuration and builds the authenticated clients for its
// host agents.
func New(config Config) (*Server, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	remote, err := newSupervisor(config)
	if err != nil {
		return nil, err
	}
	return newServer(config, remote), nil
}

// validate checks the public origin, control endpoints, and worker roster before the
// board accepts requests.
func (config Config) validate() error {
	if !validHTTPSURL(config.PublicOrigin, true) {
		return errors.New("publicOrigin must be an HTTPS origin without a path")
	}
	cost, err := bcrypt.Cost([]byte(config.PasswordHash))
	if err != nil || cost < 10 || cost > 14 {
		return errors.New("passwordHash must be a bcrypt hash with cost 10–14")
	}
	expected := map[string]string{"P1": "bank", "P2": "bank", "P3": "bank", "P4": "bank", "Reader1": "reader"}
	switch len(config.Nodes) {
	case 6:
		expected["Reader2"] = "reader"
	case 8:
		expected["P5"], expected["P6"], expected["P7"] = "bank", "bank", "bank"
		if config.NID == "" {
			return errors.New("configure the group bank's network ID")
		}
	default:
		return errors.New("configure four bank servers and two readers, or seven bank servers and one reader")
	}
	readerIDs := make(map[string]bool)
	for _, node := range config.Nodes {
		if expected[node.ID] != node.Role || node.Role == "" || !validHTTPSURL(node.URL, true) || node.ServerName == "" {
			return fmt.Errorf("invalid or duplicate node configuration for %q", node.ID)
		}
		delete(expected, node.ID)
		if node.Role == "reader" {
			readerIDs[node.ID] = true
		}
	}
	if config.WalletURL != "" && !validHTTPSURL(config.WalletURL, false) {
		return errors.New("walletURL must be HTTPS")
	}
	for _, link := range config.ReaderURLs {
		if !readerIDs[link.ID] || !validHTTPSURL(link.URL, false) {
			return errors.New("invalid public reader link")
		}
		delete(readerIDs, link.ID)
	}
	return nil
}

// validHTTPSURL checks a configured HTTPS link and optionally requires it to contain
// only an origin.
func validHTTPSURL(value string, originOnly bool) bool {
	u, err := url.Parse(value)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (!originOnly || u.Path == "")
}

// newServer binds the board’s HTTP routes to a supervisor. Tests can supply a
// supervisor without touching any worker processes.
func newServer(config Config, remote supervisor) *Server {
	s := &Server{config: config, remote: remote, mux: http.NewServeMux(), sessions: make(map[string]session), passwordChecks: make(chan struct{}, 2)}
	s.mux.HandleFunc("GET /crash-board", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, base, http.StatusTemporaryRedirect) })
	s.mux.HandleFunc("GET /crash-board/{$}", s.asset("index.html", "text/html; charset=utf-8"))
	s.mux.HandleFunc("GET /crash-board/style.css", s.asset("style.css", "text/css; charset=utf-8"))
	s.mux.HandleFunc("GET /crash-board/app.js", s.asset("app.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("GET /crash-board/api/status", s.status)
	s.mux.HandleFunc("GET /crash-board/api/session", s.session)
	s.mux.HandleFunc("POST /crash-board/api/login", s.login)
	s.mux.HandleFunc("POST /crash-board/api/logout", s.logout)
	s.mux.HandleFunc("POST /crash-board/api/action", s.action)
	return s
}

// ServeHTTP routes a browser request to the diagram, status feed or authenticated
// controls.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	s.mux.ServeHTTP(w, r)
}

// asset serves one embedded diagram resource with the selected content type.
func (s *Server) asset(name, contentType string) http.HandlerFunc {
	data, err := assets.ReadFile("static/" + name)
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(data)
	}
}

// status returns the public node observations and links the wallet can use to try
// either reader.
func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	nid := s.config.NID
	if nid == "" {
		nid = "CSAUMAIN"
	}
	writeJSON(w, http.StatusOK, struct {
		NID        string       `json:"nid"`
		Nodes      []NodeStatus `json:"nodes"`
		WalletURL  string       `json:"walletURL"`
		ReaderURLs []ReaderLink `json:"readerURLs"`
	}{nid, s.readStatuses(r.Context()), s.config.WalletURL, s.config.ReaderURLs})
}

// readStatuses polls the configured agents and briefly shares the result among browser
// requests. An unreachable agent yields an unknown observation.
func (s *Server) readStatuses(ctx context.Context) []NodeStatus {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if time.Since(s.statusAt) < time.Second {
		return append([]NodeStatus(nil), s.statuses...)
	}
	next := make([]NodeStatus, len(s.config.Nodes))
	var wg sync.WaitGroup
	for i, node := range s.config.Nodes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			observation, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			value, err := s.remote.Status(observation, node)
			if err != nil || !validStatus(node, value) {
				if i < len(s.statuses) {
					value = s.statuses[i]
				}
				value.ID, value.Role, value.State = node.ID, node.Role, "unknown"
				value.Error, value.Stale = "Status unavailable; any displayed height is an earlier observation.", true
			} else if value.Error != "" {
				// Agent error details can contain host paths or private addresses.
				value.Error = "Height observation unavailable."
			}
			next[i] = value
		}()
	}
	wg.Wait()
	s.statusAt, s.statuses = time.Now(), next
	return append([]NodeStatus(nil), next...)
}

// validStatus checks that a reply identifies the requested worker and reports a
// recognized process state.
func validStatus(node Node, value NodeStatus) bool {
	if value.ID != node.ID || value.Role != node.Role {
		return false
	}
	switch value.State {
	case "running", "paused", "stopped", "unknown":
		return true
	}
	return false
}

// current resolves the session cookie under the session lock and discards an expired
// unlock.
func (s *Server) current(r *http.Request) (string, session, bool) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return "", session{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.sessions[cookie.Value]
	if !ok || !time.Now().Before(value.expires) {
		delete(s.sessions, cookie.Value)
		return "", session{}, false
	}
	return cookie.Value, value, true
}

// session tells the browser whether its unlock is current and supplies its CSRF token.
func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	_, value, ok := s.current(r)
	writeJSON(w, http.StatusOK, struct {
		Unlocked bool   `json:"unlocked"`
		CSRF     string `json:"csrf,omitempty"`
	}{ok, value.csrf})
}

// sameOrigin checks the browser request against the configured public origin before
// accepting a control or unlock.
func (s *Server) sameOrigin(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Origin") != s.config.PublicOrigin {
		writeError(w, http.StatusForbidden, "This action must come from the crash-board.")
		return false
	}
	return true
}

// authorized checks origin, the live unlock session, and the session’s CSRF token.
func (s *Server) authorized(w http.ResponseWriter, r *http.Request) bool {
	if !s.sameOrigin(w, r) {
		return false
	}
	_, value, ok := s.current(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "Unlock the controls first.")
		return false
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(value.csrf)) != 1 {
		writeError(w, http.StatusForbidden, "Reload the crash-board and try again.")
		return false
	}
	return true
}

// login verifies the board password and issues a browser session and CSRF token for
// making control requests.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(w, r) {
		return
	}
	var request struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &request) {
		return
	}
	select {
	case s.passwordChecks <- struct{}{}:
		defer func() { <-s.passwordChecks }()
	default:
		writeError(w, http.StatusServiceUnavailable, "Another unlock is in progress. Try again shortly.")
		return
	}
	if len(request.Password) > 72 || bcrypt.CompareHashAndPassword([]byte(s.config.PasswordHash), []byte(request.Password)) != nil {
		writeError(w, http.StatusUnauthorized, "Incorrect password.")
		return
	}
	token, err := randomToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not unlock controls.")
		return
	}
	csrf, err := randomToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not unlock controls.")
		return
	}
	value := session{csrf: csrf, expires: time.Now().Add(12 * time.Hour)}
	s.mu.Lock()
	for key, old := range s.sessions {
		if !time.Now().Before(old.expires) {
			delete(s.sessions, key)
		}
	}
	if old, err := r.Cookie(cookieName); err == nil {
		delete(s.sessions, old.Value)
	}
	s.sessions[token] = value
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: base, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: int((12 * time.Hour).Seconds())})
	writeJSON(w, http.StatusOK, struct {
		Unlocked bool   `json:"unlocked"`
		CSRF     string `json:"csrf"`
	}{true, csrf})
}

// logout revokes the browser session and clears its unlock cookie.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	token, _, _ := s.current(r)
	s.mu.Lock()
	delete(s.sessions, token)
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: base, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]bool{"unlocked": false})
}

// action checks the browser’s authorization, resolves a fixed worker ID, and forwards
// the selected command to its agent.
func (s *Server) action(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	var request struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if !decode(w, r, &request) {
		return
	}
	if request.Action != "crash" && request.Action != "recover" && request.Action != "pause" && request.Action != "resume" {
		writeError(w, http.StatusBadRequest, "Unknown action.")
		return
	}
	var selected *Node
	for _, node := range s.config.Nodes {
		if node.ID == request.ID {
			selected = &node
			break
		}
	}
	if selected == nil {
		writeError(w, http.StatusBadRequest, "Unknown node.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	value, err := s.remote.Action(ctx, *selected, request.Action)
	s.statusMu.Lock()
	s.statusAt = time.Time{}
	s.statusMu.Unlock()
	if err != nil || !validStatus(*selected, value) {
		writeError(w, http.StatusBadGateway, "Control request could not be confirmed. Refresh status before trying again.")
		return
	}
	if value.Error != "" {
		value.Error = "Height observation unavailable."
	}
	writeJSON(w, http.StatusOK, value)
}

func randomToken() (string, error) {
	var value [32]byte
	_, err := rand.Read(value[:])
	return hex.EncodeToString(value[:]), err
}

func decode(w http.ResponseWriter, r *http.Request, target any) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "Expected JSON.")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request.")
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeError(w, http.StatusBadRequest, "Expected one request.")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"error": strings.TrimSpace(message)})
}
