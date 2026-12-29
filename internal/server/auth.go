// Package server is SLD's control-plane HTTP API (`sld serve`): project
// management on the V2 engine, behind token authentication.
package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/supreme-majesty/supreme-local-dev/pkg/daemon/api"
)

const (
	sessionCookie          = "sld_session"
	sessionTTL             = 7 * 24 * time.Hour
	maxSessions            = 256
	csrfHeader             = "X-SLD-Request" // must be sent with cookie-authenticated writes
	authFileName           = "auth.json"
	desktopTicketsFileName = "desktop-tickets.json"
	desktopTicketPrefix    = "sld_dt_"
	desktopTicketTTL       = 60 * time.Second
	envAdminToken          = "SLD_ADMIN_TOKEN"
	envAllowedHost         = "SLD_ALLOWED_HOSTS"
)

// Auth protects the API with an admin token. The token is shown once when it
// is generated; only its SHA-256 is stored. Browsers exchange it for an
// HttpOnly session cookie; scripts send it as a Bearer token.
type Auth struct {
	allowedHosts []string // extra Host names besides localhost/*.localhost; "*" allows any

	mu        sync.Mutex
	tokenHash [32]byte
	sessions  map[string]time.Time // session id -> expiry

	// path is the stored hash. When `sld token` replaces it, the running
	// server notices the new file/modification time and accepts the new token.
	dataDir  string
	path     string
	modTime  time.Time
	fileInfo os.FileInfo

	// tokenCommand is how to get a new token in this setup, e.g.
	// "docker exec sld-app-1 sld token"; the sign-in page shows it.
	tokenCommand string

	// wakeSecret and wakeHandler handle Traefik fallback auto-wake requests
	// exclusively (never reaching dashboard or API endpoints).
	wakeSecret  string
	wakeHandler http.Handler

	// chaosSecret and chaosHandler handle Traefik chaos-proxy requests exclusively.
	chaosSecret  string
	chaosHandler http.Handler

	// mockSecret and mockHandler handle Traefik mock-API requests exclusively.
	mockSecret  string
	mockHandler http.Handler
}

// SetWakeHandler registers the handler for Traefik auto-wake fallback requests
// carrying X-SLD-AutoWake matching secret.
func (a *Auth) SetWakeHandler(secret string, h http.Handler) {
	a.mu.Lock()
	a.wakeSecret = secret
	a.wakeHandler = h
	a.mu.Unlock()
}

// SetChaosHandler registers the handler for Traefik chaos-proxy requests
// carrying X-SLD-Chaos matching secret.
func (a *Auth) SetChaosHandler(secret string, h http.Handler) {
	a.mu.Lock()
	a.chaosSecret = secret
	a.chaosHandler = h
	a.mu.Unlock()
}

// SetMockHandler registers the handler for Traefik local mock-API requests
// carrying X-SLD-Mock matching secret.
func (a *Auth) SetMockHandler(secret string, h http.Handler) {
	a.mu.Lock()
	a.mockSecret = secret
	a.mockHandler = h
	a.mu.Unlock()
}

// SetContainerName sets the SLD container's name, so the sign-in page shows
// the exact `docker exec <name> sld token` command for this setup.
func (a *Auth) SetContainerName(name string) {
	if name == "" {
		a.tokenCommand = "sld token"
		return
	}
	a.tokenCommand = "docker exec " + name + " sld token"
}

// TokenCommand is the command that prints a new admin token.
func (a *Auth) TokenCommand() string {
	if a.tokenCommand == "" {
		return "sld token"
	}
	return a.tokenCommand
}

type authFile struct {
	TokenSHA256 string    `json:"token_sha256"`
	CreatedAt   time.Time `json:"created_at"`
}

// ErrTokenFromEnv is returned by IssueToken when SLD_ADMIN_TOKEN fixes the token.
var ErrTokenFromEnv = errors.New("the admin token is set by SLD_ADMIN_TOKEN; change that variable instead")

// LoadAuth reads the token hash from dataDir, or creates a new token (from
// SLD_ADMIN_TOKEN, or random) and prints it to out. reset discards the old one.
func LoadAuth(dataDir string, reset bool, out io.Writer) (*Auth, error) {
	a := &Auth{sessions: map[string]time.Time{}, dataDir: dataDir}
	for _, h := range strings.Split(os.Getenv(envAllowedHost), ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			a.allowedHosts = append(a.allowedHosts, h)
		}
	}

	if token := os.Getenv(envAdminToken); token != "" {
		a.tokenHash = sha256.Sum256([]byte(token))
		fmt.Fprintln(out, "[SLD] Admin token taken from SLD_ADMIN_TOKEN.")
		return a, nil
	}

	a.path = filepath.Join(dataDir, authFileName)
	if !reset {
		err := a.reload()
		if err == nil {
			fmt.Fprintln(out, "[SLD] Using the stored admin token. Lost it? Run 'sld token' in this container for a new one.")
			return a, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}

	token, err := IssueToken(dataDir)
	if err != nil {
		return nil, err
	}
	if err := a.reload(); err != nil {
		return nil, err
	}
	fmt.Fprintf(out, "\n"+
		"══════════════════════════════════════════════════════════════\n"+
		"  SLD admin token (shown only once):\n\n"+
		"      %s\n\n"+
		"  Paste it on the dashboard's sign-in page. Lost it? Run\n"+
		"  'sld token' in this container (make token) for a new one.\n"+
		"══════════════════════════════════════════════════════════════\n\n", token)
	return a, nil
}

// IssueToken creates a new random admin token, stores its hash in dataDir
// (replacing the old one) and returns the token. A running server picks the
// new hash up on its next request; existing dashboard sessions stay signed in.
func IssueToken(dataDir string) (string, error) {
	if os.Getenv(envAdminToken) != "" {
		return "", ErrTokenFromEnv
	}
	token, err := randomString(24)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(token))
	data, _ := json.MarshalIndent(authFile{TokenSHA256: hex.EncodeToString(hash[:]), CreatedAt: time.Now().UTC()}, "", "  ")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dataDir, authFileName)
	if err := writePrivateFileAtomic(dataDir, path, data); err != nil {
		return "", fmt.Errorf("failed to store admin token: %w", err)
	}
	return token, nil
}

type desktopTicketEntry struct {
	Hash      string    `json:"hash"`
	ExpiresAt time.Time `json:"expires_at"`
}

func writePrivateFileAtomic(dir, target string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(target)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		cleanup()
		return err
	}
	return nil
}

// IssueDesktopTicket creates a short-lived one-time sign-in ticket for the
// native desktop app without rotating the admin token in auth.json, so CLI
// scripts and MCP servers using SLD_TOKEN stay authenticated.
func IssueDesktopTicket(dataDir string) (string, error) {
	raw, err := randomString(24)
	if err != nil {
		return "", err
	}
	ticket := desktopTicketPrefix + raw
	hash := sha256.Sum256([]byte(ticket))
	now := time.Now().UTC()

	path := filepath.Join(dataDir, desktopTicketsFileName)
	var entries []desktopTicketEntry
	if existing, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(existing, &entries)
	}
	kept := entries[:0]
	for _, e := range entries {
		if now.Before(e.ExpiresAt) {
			kept = append(kept, e)
		}
	}
	if len(kept) >= 16 {
		kept = kept[len(kept)-15:]
	}
	kept = append(kept, desktopTicketEntry{
		Hash:      hex.EncodeToString(hash[:]),
		ExpiresAt: now.Add(desktopTicketTTL),
	})
	data, _ := json.MarshalIndent(kept, "", "  ")
	if err := writePrivateFileAtomic(dataDir, path, data); err != nil {
		return "", fmt.Errorf("failed to store desktop ticket: %w", err)
	}
	return ticket, nil
}

func (a *Auth) consumeDesktopTicket(token string) bool {
	if !strings.HasPrefix(token, desktopTicketPrefix) || a.dataDir == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	path := filepath.Join(a.dataDir, desktopTicketsFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var entries []desktopTicketEntry
	if json.Unmarshal(raw, &entries) != nil {
		return false
	}
	sum := sha256.Sum256([]byte(token))
	wantHex := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	matched := false
	remaining := make([]desktopTicketEntry, 0, len(entries))
	for _, e := range entries {
		if !now.Before(e.ExpiresAt) {
			continue
		}
		if !matched && subtle.ConstantTimeCompare([]byte(e.Hash), []byte(wantHex)) == 1 {
			matched = true
			continue
		}
		remaining = append(remaining, e)
	}
	if matched || len(remaining) != len(entries) {
		data, _ := json.MarshalIndent(remaining, "", "  ")
		_ = writePrivateFileAtomic(a.dataDir, path, data)
	}
	return matched
}

// reload reads the stored hash if the file changed since it was last read.
func (a *Auth) reload() error {
	info, err := os.Stat(a.path)
	if err != nil {
		return err
	}
	a.mu.Lock()
	unchanged := a.fileInfo != nil && os.SameFile(a.fileInfo, info) && info.ModTime().Equal(a.modTime)
	a.mu.Unlock()
	if unchanged {
		return nil
	}
	data, err := os.ReadFile(a.path)
	if err != nil {
		return err
	}
	var f authFile
	if err := json.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("%s is corrupt; run 'sld token' for a new token", a.path)
	}
	raw, err := hex.DecodeString(f.TokenSHA256)
	if err != nil || len(raw) != 32 {
		return fmt.Errorf("%s is corrupt; run 'sld token' for a new token", a.path)
	}
	a.mu.Lock()
	copy(a.tokenHash[:], raw)
	a.modTime = info.ModTime()
	a.fileInfo = info
	a.mu.Unlock()
	return nil
}

func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// checkToken compares a presented token with the stored hash in constant time.
func (a *Auth) checkToken(token string) bool {
	if token == "" {
		return false
	}
	if a.path != "" {
		_ = a.reload() // keep the last good hash if the file is briefly unreadable
	}
	h := sha256.Sum256([]byte(token))
	a.mu.Lock()
	defer a.mu.Unlock()
	return subtle.ConstantTimeCompare(h[:], a.tokenHash[:]) == 1
}

func (a *Auth) newSession() (string, error) {
	id, err := randomString(32)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for sid, exp := range a.sessions { // drop expired sessions
		if now.After(exp) {
			delete(a.sessions, sid)
		}
	}
	for len(a.sessions) >= maxSessions {
		var oldestID string
		var oldestExp time.Time
		for sid, exp := range a.sessions {
			if oldestID == "" || exp.Before(oldestExp) {
				oldestID, oldestExp = sid, exp
			}
		}
		if oldestID == "" {
			break
		}
		delete(a.sessions, oldestID)
	}
	a.sessions[id] = now.Add(sessionTTL)
	return id, nil
}

func (a *Auth) validSession(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	exp, ok := a.sessions[id]
	if !ok || time.Now().After(exp) {
		delete(a.sessions, id)
		return false
	}
	return true
}

func (a *Auth) endSession(id string) {
	a.mu.Lock()
	delete(a.sessions, id)
	a.mu.Unlock()
}

// hostAllowed rejects requests for unexpected Host names (DNS rebinding).
func (a *Auth) hostAllowed(hostport string) bool {
	host := strings.ToLower(hostport)
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = strings.ToLower(h)
	}
	host = strings.Trim(host, "[]")
	switch {
	case host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "host.docker.internal" ||
		strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".test"):
		return true
	}
	for _, allowed := range a.allowedHosts {
		if allowed == "*" || allowed == host {
			return true
		}
	}
	return false
}

// publicPath lists what works without signing in: the dashboard's static
// files (so the sign-in page loads), health checks, livereload assets, and the
// auth endpoints. /__sld/preview/* is intentionally NOT public.
func publicPath(path string) bool {
	if strings.HasPrefix(path, "/__sld/preview/") || path == "/__sld/preview" {
		return false
	}
	if !strings.HasPrefix(path, "/api/") {
		return true
	}
	switch path {
	case "/api/health", "/api/v2/auth/login", "/api/v2/auth/status", "/api/dumps", "/api/ray", "/api/otel/v1/traces", "/v1/traces":
		return true
	}
	if strings.HasPrefix(path, "/api/ray/locks/") {
		return true
	}
	return false
}

// Middleware enforces Host checks, authentication and CSRF protection.
func (a *Auth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		wakeSecret, wakeHandler := a.wakeSecret, a.wakeHandler
		chaosSecret, chaosHandler := a.chaosSecret, a.chaosHandler
		mockSecret, mockHandler := a.mockSecret, a.mockHandler
		a.mu.Unlock()
		if mockHandler != nil && mockSecret != "" {
			if hdr := r.Header.Get(mockHeader); hdr != "" && subtle.ConstantTimeCompare([]byte(hdr), []byte(mockSecret)) == 1 {
				mockHandler.ServeHTTP(w, r)
				return
			}
		}
		if chaosHandler != nil && chaosSecret != "" {
			if hdr := r.Header.Get(chaosHeader); hdr != "" && subtle.ConstantTimeCompare([]byte(hdr), []byte(chaosSecret)) == 1 {
				chaosHandler.ServeHTTP(w, r)
				return
			}
		}
		if wakeHandler != nil && wakeSecret != "" {
			if hdr := r.Header.Get(autoWakeHeader); hdr != "" && subtle.ConstantTimeCompare([]byte(hdr), []byte(wakeSecret)) == 1 {
				wakeHandler.ServeHTTP(w, r)
				return
			}
		}
		if !a.hostAllowed(r.Host) {
			http.Error(w, "host not allowed (set SLD_ALLOWED_HOSTS to add it)", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/api/health" {
			w.Header().Add("Vary", "Origin")
			if origin := r.Header.Get("Origin"); origin == "http://tauri.localhost" || origin == "https://tauri.localhost" || origin == "tauri://localhost" {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Cache-Control")
				if strings.EqualFold(r.Header.Get("Access-Control-Request-Private-Network"), "true") {
					w.Header().Set("Access-Control-Allow-Private-Network", "true")
				}
				if r.Method == http.MethodOptions {
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
		}
		if publicPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}

		// Scripts: Authorization: Bearer <token>.
		if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			if a.checkToken(strings.TrimSpace(bearer)) {
				next.ServeHTTP(w, r)
				return
			}
			writeError(w, http.StatusUnauthorized, "invalid token")
			return
		}

		// Browsers: session cookie, plus Origin and CSRF-header checks on writes.
		cookie, err := r.Cookie(sessionCookie)
		if err != nil || !a.validSession(cookie.Value) {
			writeError(w, http.StatusUnauthorized, "sign in required")
			return
		}
		// Cookies are not isolated by port, so a page on another local port
		// (or a project's *.localhost domain) can make the browser send the
		// session cookie. Writes and WebSocket handshakes must therefore come
		// from the dashboard's own origin.
		isWrite := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
		if isWrite || strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			if origin := r.Header.Get("Origin"); origin != "" && !api.SameOrigin(origin, r.Host) {
				writeError(w, http.StatusForbidden, "cross-origin request refused")
				return
			}
		}
		if isWrite {
			if r.Header.Get(csrfHeader) == "" {
				writeError(w, http.StatusForbidden, "missing "+csrfHeader+" header")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (a *Auth) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && !api.SameOrigin(origin, r.Host) {
		writeError(w, http.StatusForbidden, "cross-origin login refused")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		time.Sleep(500 * time.Millisecond)
		writeError(w, http.StatusUnauthorized, "invalid token")
		return
	}
	tok := strings.TrimSpace(req.Token)
	if !a.checkToken(tok) && !a.consumeDesktopTicket(tok) {
		time.Sleep(500 * time.Millisecond) // slow down guessing
		writeError(w, http.StatusUnauthorized, "invalid token")
		return
	}
	id, err := a.newSession()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: id, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL.Seconds()),
		Secure: r.TLS != nil,
	})
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true})
}

func (a *Auth) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.endSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
}

func (a *Auth) handleStatus(w http.ResponseWriter, r *http.Request) {
	ok := false
	if c, err := r.Cookie(sessionCookie); err == nil {
		ok = a.validSession(c.Value)
	}
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": ok, "token_command": a.TokenCommand()})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
