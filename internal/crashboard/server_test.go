package crashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type fakeSupervisor struct {
	mu    sync.Mutex
	calls []string
	fail  bool
}

func (f *fakeSupervisor) Status(_ context.Context, node Node) (NodeStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return NodeStatus{}, errors.New("secret /private/control/path at 10.2.3.4")
	}
	height := uint64(42)
	return NodeStatus{ID: node.ID, Role: node.Role, State: "running", Height: &height, ObservedAt: "2026-10-26T12:00:00Z"}, nil
}

func (f *fakeSupervisor) Action(ctx context.Context, node Node, action string) (NodeStatus, error) {
	f.mu.Lock()
	f.calls = append(f.calls, node.ID+":"+action)
	f.mu.Unlock()
	return f.Status(ctx, node)
}

func fixture(t *testing.T) (*Server, *fakeSupervisor) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("test password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	config := Config{PublicOrigin: "https://course.example", PasswordHash: string(hash)}
	for _, id := range []string{"Reader1", "Reader2", "P1", "P2", "P3", "P4"} {
		role := "bank"
		if strings.HasPrefix(id, "Reader") {
			role = "reader"
		}
		config.Nodes = append(config.Nodes, Node{ID: id, Role: role, URL: "https://10.2.3.4:9443", ServerName: id + ".control"})
	}
	fake := &fakeSupervisor{}
	return newServer(config, fake), fake
}

func request(s *Server, method, path, body, origin, csrf string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://course.example"+base+"api/"+path, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func login(t *testing.T, s *Server) (*http.Cookie, string) {
	t.Helper()
	w := request(s, "POST", "login", `{"password":"test password"}`, s.config.PublicOrigin, "", nil)
	if w.Code != 200 {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	var value struct {
		CSRF string `json:"csrf"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || len(value.CSRF) != 64 {
		t.Fatal("missing cookie or CSRF token")
	}
	cookie := cookies[0]
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != base {
		t.Fatalf("unsafe cookie: %+v", cookie)
	}
	return cookie, value.CSRF
}

func TestPublicStatusCannotControlAndDisclosesNoManagementConfig(t *testing.T) {
	s, remote := fixture(t)
	w := request(s, "GET", "status", "", "", "", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"height":42`) {
		t.Fatalf("status: %d %s", w.Code, w.Body.String())
	}
	for _, secret := range []string{"passwordHash", "10.2.3.4", ".control", "tlsKey"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("leaked %s", secret)
		}
	}
	w = request(s, "POST", "action", `{"id":"P1","action":"crash"}`, s.config.PublicOrigin, "", nil)
	if w.Code != 401 || len(remote.calls) != 0 {
		t.Fatalf("unauthenticated control: %d %+v", w.Code, remote.calls)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("control API must not allow CORS")
	}
}

func TestControlRequiresPasswordOriginCSRFAndAllowlistedAction(t *testing.T) {
	s, remote := fixture(t)
	for _, origin := range []string{"", "https://attacker.example"} {
		w := request(s, "POST", "login", `{"password":"test password"}`, origin, "", nil)
		if w.Code != 403 {
			t.Fatalf("accepted login from %q", origin)
		}
	}
	w := request(s, "POST", "login", `{"password":"incorrect"}`, s.config.PublicOrigin, "", nil)
	if w.Code != 401 {
		t.Fatal("accepted wrong password")
	}
	cookie, csrf := login(t, s)
	for _, tc := range []struct {
		body, origin, csrf string
		code               int
	}{
		{`{"id":"P1","action":"crash"}`, "https://attacker.example", csrf, 403},
		{`{"id":"P1","action":"crash"}`, s.config.PublicOrigin, "wrong", 403},
		{`{"id":"P1","action":"crash"}`, s.config.PublicOrigin, "", 403},
		{`{"id":"UnregisteredWorker","action":"crash"}`, s.config.PublicOrigin, csrf, 400},
		{`{"id":"P1","action":"reboot"}`, s.config.PublicOrigin, csrf, 400},
		{`{"id":"P1","action":"crash","unit":"sshd"}`, s.config.PublicOrigin, csrf, 400},
	} {
		w = request(s, "POST", "action", tc.body, tc.origin, tc.csrf, cookie)
		if w.Code != tc.code {
			t.Fatalf("action %s: got %d want %d", tc.body, w.Code, tc.code)
		}
	}
	if len(remote.calls) != 0 {
		t.Fatal("invalid request reached supervisor")
	}
	w = request(s, "POST", "action", `{"id":"P2","action":"pause"}`, s.config.PublicOrigin, csrf, cookie)
	if w.Code != 200 || len(remote.calls) != 1 || remote.calls[0] != "P2:pause" {
		t.Fatalf("valid action: %d %+v", w.Code, remote.calls)
	}
	request(s, "POST", "logout", `{}`, s.config.PublicOrigin, csrf, cookie)
	w = request(s, "POST", "action", `{"id":"P2","action":"resume"}`, s.config.PublicOrigin, csrf, cookie)
	if w.Code != 401 || len(remote.calls) != 1 {
		t.Fatal("logged-out session still controls")
	}
}

func TestExpiredAndRestartedSessionsCannotControl(t *testing.T) {
	s, _ := fixture(t)
	cookie, csrf := login(t, s)
	old := s.sessions[cookie.Value]
	old.expires = time.Now().Add(-time.Second)
	s.sessions[cookie.Value] = old
	w := request(s, "POST", "action", `{"id":"P1","action":"crash"}`, s.config.PublicOrigin, csrf, cookie)
	if w.Code != 401 {
		t.Fatal("expired session accepted")
	}
	fresh, _ := fixture(t)
	w = request(fresh, "POST", "action", `{"id":"P1","action":"crash"}`, fresh.config.PublicOrigin, csrf, cookie)
	if w.Code != 401 {
		t.Fatal("server restart kept session")
	}
}

func TestUnavailableObservationRetainsHeightAsStaleNotStopped(t *testing.T) {
	s, remote := fixture(t)
	request(s, "GET", "status", "", "", "", nil)
	remote.fail = true
	s.statusAt = time.Time{}
	w := request(s, "GET", "status", "", "", "", nil)
	var value struct {
		Nodes []NodeStatus `json:"nodes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	for _, node := range value.Nodes {
		if node.State != "unknown" || !node.Stale || node.Height == nil || *node.Height != 42 {
			t.Fatalf("wrong stale state: %+v", node)
		}
	}
	if bytes.Contains(w.Body.Bytes(), []byte("/private/")) || bytes.Contains(w.Body.Bytes(), []byte("10.2.3.4")) {
		t.Fatal("private error leaked")
	}
}

func TestConfigurationRejectsNonTLSAndExtraNodes(t *testing.T) {
	s, _ := fixture(t)
	config := s.config
	hash, err := bcrypt.GenerateFromPassword([]byte("test password"), 10)
	if err != nil {
		t.Fatal(err)
	}
	config.PasswordHash = string(hash)
	if err := config.validate(); err != nil {
		t.Fatal(err)
	}
	config.Nodes[0].URL = "http://10.2.3.4"
	if config.validate() == nil {
		t.Fatal("plain HTTP control accepted")
	}
	config.Nodes[0].URL = "https://10.2.3.4"
	config.Nodes[0].ID = "UnregisteredWorker"
	if config.validate() == nil {
		t.Fatal("unrelated node accepted")
	}
}

func TestGroupBoardObservesSevenReplicasAndControlsOnlyItsRoster(t *testing.T) {
	config := Config{PublicOrigin: "https://group.example", NID: "Group7"}
	hash, err := bcrypt.GenerateFromPassword([]byte("test password"), 10)
	if err != nil {
		t.Fatal(err)
	}
	config.PasswordHash = string(hash)
	for _, id := range []string{"P1", "P2", "P3", "P4", "P5", "P6", "P7", "Reader1"} {
		role := "bank"
		if id == "Reader1" {
			role = "reader"
		}
		config.Nodes = append(config.Nodes, Node{ID: id, Role: role, URL: "https://127.0.0.1:9443", ServerName: "group-control"})
	}
	config.ReaderURLs = []ReaderLink{{ID: "Reader1", URL: config.PublicOrigin}}
	if err := config.validate(); err != nil {
		t.Fatal(err)
	}
	remote := new(fakeSupervisor)
	board := newServer(config, remote)
	w := request(board, "GET", "status", "", "", "", nil)
	var status struct {
		NID   string       `json:"nid"`
		Nodes []NodeStatus `json:"nodes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.NID != config.NID || len(status.Nodes) != 8 {
		t.Fatal(status)
	}
	for i, node := range status.Nodes {
		if !validStatus(config.Nodes[i], node) || node.Height == nil || *node.Height != 42 {
			t.Fatal(node)
		}
	}
	cookie, csrf := login(t, board)
	for _, id := range []string{"P6", "P7"} {
		w = request(board, "POST", "action", `{"id":"`+id+`","action":"crash"}`, config.PublicOrigin, csrf, cookie)
		if w.Code != http.StatusOK {
			t.Fatalf("crash %s: %s", id, w.Body.String())
		}
	}
	w = request(board, "POST", "action", `{"id":"Reader2","action":"crash"}`, config.PublicOrigin, csrf, cookie)
	if w.Code != http.StatusBadRequest || strings.Join(remote.calls, ",") != "P6:crash,P7:crash" {
		t.Fatalf("unexpected targets: %d %v", w.Code, remote.calls)
	}
	config.ReaderURLs[0].ID = "Reader2"
	if config.validate() == nil {
		t.Fatal("accepted link for a reader outside the group roster")
	}
}

func TestAssetsUseOwnOriginOnly(t *testing.T) {
	s, _ := fixture(t)
	for _, path := range []string{base, base + "app.js", base + "style.css"} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || w.Header().Get("Content-Security-Policy") == "" {
			t.Fatalf("asset %s: %d", path, w.Code)
		}
		if strings.Contains(w.Body.String(), "https://cdn") {
			t.Fatal("external script dependency")
		}
	}
}
