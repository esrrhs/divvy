// Package server hosts the loopback HTTP API and the embedded UI for the
// divvy agent proxy. It has no in-house LLM loop: conversations are always
// executed by an external agent app through pkg/backends.
package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/esrrhs/divvy/pkg/backends"
)

// Server is the loopback HTTP surface for one divvy process.
type Server struct {
	dataDir string
	workdir string
	token   string
	static  fs.FS

	logf func(format string, args ...any)
	addr string

	backends         *backends.Registry
	defaultBackend   string
	defaultFallbacks []string

	mu           sync.Mutex
	runs         map[string]*backendRun
	workdirLocks map[string]string // canonical workdir -> conversation id
}

// Option customizes a Server.
type Option func(*Server)

// WithToken pins the startup token instead of generating one (tests).
func WithToken(token string) Option {
	return func(s *Server) { s.token = token }
}

// WithStatic serves built frontend assets instead of the placeholder page.
func WithStatic(assets fs.FS) Option {
	return func(s *Server) { s.static = assets }
}

// WithLogger receives one-line operational logs; nil discards them.
func WithLogger(f func(format string, args ...any)) Option {
	return func(s *Server) { s.logf = f }
}

// WithWorkdir sets the default directory shown by the folder picker.
func WithWorkdir(dir string) Option {
	return func(s *Server) { s.workdir = dir }
}

// WithBackends installs the external agent registry plus defaults for new
// conversations.
func WithBackends(reg *backends.Registry, defaultBackend string, fallback []string) Option {
	return func(s *Server) {
		if reg != nil {
			s.backends = reg
		}
		s.defaultBackend = strings.ToLower(strings.TrimSpace(defaultBackend))
		s.defaultFallbacks = append([]string(nil), fallback...)
	}
}

// New creates a server. dataDir is the conversation storage root.
func New(dataDir string, opts ...Option) (*Server, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("server requires a data directory")
	}
	token, err := generateToken()
	if err != nil {
		return nil, err
	}
	s := &Server{
		dataDir:      dataDir,
		workdir:      ".",
		token:        token,
		static:       defaultStaticFS(),
		logf:         func(string, ...any) {},
		backends:     backends.NewRegistry(nil, nil),
		runs:         map[string]*backendRun{},
		workdirLocks: map[string]string{},
	}
	for _, opt := range opts {
		opt(s)
	}
	return s, nil
}

// Token returns the random URL token required by every /api request.
func (s *Server) Token() string { return s.token }

// Addr returns the listening address after Start.
func (s *Server) Addr() string { return s.addr }

func generateToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Handler builds the router: Host allowlist first, then token auth on /api.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/backends", s.handleListBackends)
	mux.HandleFunc("GET /api/conversations", s.handleListConversations)
	mux.HandleFunc("POST /api/conversations", s.handleCreateConversation)
	mux.HandleFunc("GET /api/conversations/{id}", s.handleGetConversation)
	mux.HandleFunc("DELETE /api/conversations/{id}", s.handleDeleteConversation)
	mux.HandleFunc("POST /api/conversations/{id}/messages", s.handlePostMessage)
	mux.HandleFunc("POST /api/conversations/{id}/backend", s.handleSetConversationBackend)
	mux.HandleFunc("POST /api/conversations/{id}/abort", s.handleAbortConversation)
	mux.HandleFunc("GET /api/browse", s.handleBrowse)
	mux.HandleFunc("POST /api/directories", s.handleEnsureDirectory)
	mux.HandleFunc("/", s.handleStatic)
	return s.hostGuard(s.tokenGuard(mux))
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// Start listens on 127.0.0.1:port (0 picks a free port) and serves until the
// returned server is shut down.
func (s *Server) Start(port int) (*http.Server, string, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, "", err
	}
	s.addr = ln.Addr().String()
	url := fmt.Sprintf("http://%s/?token=%s", s.addr, s.token)
	srv := &http.Server{Handler: s.Handler()}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			s.logf("http server: %v", err)
		}
	}()
	return srv, url, nil
}

func hostAllowlist(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

func (s *Server) hostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowlist(r.Host) {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "forbidden host: this service only accepts loopback Host headers",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) tokenGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		token := bearerToken(r)
		if token == "" {
			token = r.URL.Query().Get("token")
		}
		if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="divvy"`)
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error": "missing or invalid token",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func bearerToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	data, err := fs.ReadFile(s.static, name)
	if err != nil {
		// SPA fallback for unknown client paths.
		data, err = fs.ReadFile(s.static, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		name = "index.html"
	}
	ct := mime.TypeByExtension(path.Ext(name))
	if ct == "" {
		ct = "application/octet-stream"
	}
	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("Content-Type", ct)
	_, _ = w.Write(data)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeBody(r *http.Request, dst any) error {
	defer func() { _ = r.Body.Close() }()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}
