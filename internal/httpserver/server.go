// Package httpserver is the terminal's browser-facing HTTP surface
// (spec §3.2): login relays to miranda-auth, the session-cookie middleware,
// child selection, and the spec's error mapping. Data routes (state, days,
// journals, medcard) land on top of this core in the next increments.
//
// The package depends on narrow interfaces over the upstream clients, so
// tests run the real clients against in-memory fakes of the two contracts.
// Secrets never reach a log line: passwords, cookies, session tokens and
// WebAuthn bodies are not logged at any level (spec §5.8).
package httpserver

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/archer-developer/miranda-baby-terminal/internal/authclient"
	"github.com/archer-developer/miranda-baby-terminal/internal/cardstream"
	"github.com/archer-developer/miranda-baby-terminal/internal/config"
	"github.com/archer-developer/miranda-baby-terminal/internal/mcpclient"
	"github.com/archer-developer/miranda-baby-terminal/internal/push"
	"github.com/archer-developer/miranda-baby-terminal/internal/webui"
)

// sessionCookie is host-only by construction (no Domain attribute): on the
// shared parent host Miranda's miranda_session must never be sent here and
// vice versa (spec §9.2, S-71).
const sessionCookie = "baby_terminal_session"

// probeTTL is the per-session access-probe cache lifetime (spec §5.1).
const probeTTL = 10 * time.Minute

// maxBody bounds every JSON request body; login forms included.
const maxBody = 64 << 10

// AuthClient is the miranda-auth relay surface this package needs.
type AuthClient interface {
	LoginPassword(ctx context.Context, username, password string) (authclient.LoginResult, error)
	WebAuthnBegin(ctx context.Context) (authclient.BeginResult, error)
	WebAuthnFinish(ctx context.Context, challengeID string, credential json.RawMessage) (authclient.LoginResult, error)
	Introspect(ctx context.Context, sessionToken string) (authclient.Session, error)
	Logout(ctx context.Context, sessionToken string) error
	Info(ctx context.Context) (authclient.Info, error)
}

// CardClient is the medical-card MCP surface this package needs.
type CardClient interface {
	Call(ctx context.Context, tool string, args any, out any) error
}

// PushSource is the journal-change fan-out the /ws/state route serves
// (internal/cardstream in production). nil leaves the route unmounted.
type PushSource interface {
	Subscribe() (ch <-chan cardstream.Message, unsubscribe func())
}

// Pusher is the Web Push registration surface (internal/push.Service in
// production). nil keeps GET /api/push/config (answering enabled:false, so
// the PWA's toggle says "not set up") and leaves registration unmounted.
type Pusher interface {
	PublicKey() string
	Save(ctx context.Context, sub push.Subscription) error
	Remove(ctx context.Context, endpoint, user string) error
	// MarkOrigin notes which device is writing kind for child, so the
	// notifier skips it (the writer already knows).
	MarkOrigin(child, kind, user, device string)
}

// Option customises New/NewServer.
type Option func(*Server)

// WithPusher mounts the /api/push routes and the write-origin marking.
func WithPusher(p Pusher) Option { return func(s *Server) { s.pusher = p } }

// Server holds the route tree's dependencies.
type Server struct {
	children []config.ChildConfig
	banners  []config.BannerConfig
	auth     AuthClient
	card     CardClient
	push     PushSource
	pusher   Pusher
	album    Album
	logger   *slog.Logger
	handler  http.Handler

	maxUpload int64 // album: largest accepted photo in bytes

	probesMu sync.Mutex
	probes   map[string]probeEntry // keyed by the session token's SHA-256
}

type probeEntry struct {
	children  []config.ChildConfig
	expiresAt time.Time
}

// New builds the terminal's HTTP handler. push, when non-nil, mounts
// GET /ws/state — the live journal-change stream for the PWA (card ADR 015).
func New(cfg config.Config, auth AuthClient, card CardClient, source PushSource, logger *slog.Logger, opts ...Option) http.Handler {
	return NewServer(cfg, auth, card, source, logger, opts...).Handler()
}

// Handler is the fully wired route tree.
func (s *Server) Handler() http.Handler { return s.handler }

// NewServer is New for callers that also need the Server itself — main
// wires the push notifier to its access probe (VisibleChildrenFor).
func NewServer(cfg config.Config, auth AuthClient, card CardClient, source PushSource, logger *slog.Logger, opts ...Option) *Server {
	s := &Server{
		children: cfg.Children,
		banners:  cfg.Banners,
		auth:     auth,
		card:     card,
		push:     source,
		logger:   logger,
		probes:   make(map[string]probeEntry),
	}
	for _, opt := range opts {
		opt(s)
	}

	mux := http.NewServeMux()

	// The only unauthenticated health endpoint; leaks nothing beyond
	// liveness — no version strings, no config values.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	// Login routes: no session required.
	mux.HandleFunc("POST /api/auth/password", s.handlePasswordLogin)
	mux.HandleFunc("POST /api/auth/webauthn/begin", s.handleWebAuthnBegin)
	mux.HandleFunc("POST /api/auth/webauthn/finish", s.handleWebAuthnFinish)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)

	// Protected routes.
	mux.HandleFunc("GET /api/session", s.requireSession(s.handleSession))
	s.registerDataRoutes(mux)
	if s.push != nil {
		mux.HandleFunc("GET /ws/state", s.requireSession(s.handleWSState))
	}
	s.registerPushRoutes(mux)
	s.registerAlbumRoutes(mux)

	// The PWA shells and static assets (internal/webui). Mounted at "GET /"
	// so every more specific /api and /healthz pattern above wins; the
	// webui mux answers /login, /, /static/**, /sw.js and /set-lang.
	webHandler, err := webui.New(sessionCookie, auth, logger)
	if err != nil {
		// Template/asset failures are packaging bugs, not runtime states.
		panic("httpserver: webui: " + err.Error())
	}
	mux.Handle("GET /", webHandler)

	s.handler = s.logRequests(mux)
	return s
}

// VisibleChildrenFor is the access probe for a user with no browser
// session — the push notifier asks it per signal. It shares the probe
// cache (keyed apart from session tokens), so access changes take effect
// within probeTTL, as they do for /ws/state.
func (s *Server) VisibleChildrenFor(ctx context.Context, username string) ([]config.ChildConfig, error) {
	return s.visibleChildren(ctx, username, "push:"+username)
}

// --- session middleware ---

type ctxKey int

const sessionCtxKey ctxKey = 1

func withSession(ctx context.Context, sess authclient.Session) context.Context {
	return context.WithValue(ctx, sessionCtxKey, sess)
}

func sessionFromCtx(ctx context.Context) (authclient.Session, bool) {
	sess, ok := ctx.Value(sessionCtxKey).(authclient.Session)
	return sess, ok
}

// requireSession guards /api/* data routes: a cookie valid per introspection
// or 401 UNAUTHENTICATED. An unreachable miranda-auth is 502 AUTH_UNAVAILABLE
// and keeps the cookie — an outage must never log anyone out (spec S-4).
func (s *Server) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil || cookie.Value == "" {
			writeError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "sign in required")
			return
		}

		sess, err := s.auth.Introspect(r.Context(), cookie.Value)
		if err != nil {
			if errors.Is(err, authclient.ErrUnavailable) {
				writeError(w, http.StatusBadGateway, "AUTH_UNAVAILABLE", "sign-in service is unavailable")
				return
			}
			writeError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "sign in required")
			return
		}
		if !sess.Active {
			clearSessionCookie(w)
			writeError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "sign in required")
			return
		}

		next(w, r.WithContext(withSession(r.Context(), sess)))
	}
}

// --- login relays ---

func (s *Server) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}

	res, err := s.auth.LoginPassword(r.Context(), in.Username, in.Password)
	if err != nil {
		s.writeAuthError(w, err)
		return
	}

	setSessionCookie(w, res.SessionToken, res.ExpiresAt)
	writeJSON(w, http.StatusOK, map[string]any{"user": res.User})
}

func (s *Server) handleWebAuthnBegin(w http.ResponseWriter, r *http.Request) {
	// The upstream begin takes no body; the ceremony is bound to this
	// client and the origin is read from clientDataJSON at finish (rev 3).
	res, err := s.auth.WebAuthnBegin(r.Context())
	if err != nil {
		s.writeAuthError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleWebAuthnFinish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ChallengeID string          `json:"challenge_id"`
		Credential  json.RawMessage `json:"credential"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}

	res, err := s.auth.WebAuthnFinish(r.Context(), in.ChallengeID, in.Credential)
	if err != nil {
		if errors.Is(err, authclient.ErrInvalidAssertion) {
			// The credential ID is a public identifier, not key material;
			// logging it on rejection lets an operator spot a stale passkey
			// the device still offers but the auth DB no longer knows.
			var cred struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(in.Credential, &cred)
			s.logger.Warn("webauthn: assertion rejected", "credential_id", cred.ID)
		}
		s.writeAuthError(w, err)
		return
	}

	setSessionCookie(w, res.SessionToken, res.ExpiresAt)
	writeJSON(w, http.StatusOK, map[string]any{"user": res.User})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		// Idempotent: nothing to clear upstream.
		clearSessionCookie(w)
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}

	if err := s.auth.Logout(r.Context(), cookie.Value); err != nil {
		// A logout the backend couldn't complete keeps the cookie (family
		// outage semantics, miranda ADR 001); the client may retry.
		s.writeAuthError(w, err)
		return
	}
	clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{})
}

// writeAuthError maps authclient sentinels to the spec §3.2 statuses.
func (s *Server) writeAuthError(w http.ResponseWriter, err error) {
	var rl *authclient.RateLimitedError
	switch {
	case errors.Is(err, authclient.ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "wrong username or password")
	case errors.As(err, &rl):
		if rl.RetryAfter > 0 {
			w.Header().Set("Retry-After", fmt.Sprintf("%d", int(rl.RetryAfter.Seconds())))
		}
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "too many attempts, try again later")
	case errors.Is(err, authclient.ErrInvalidAssertion), errors.Is(err, authclient.ErrInvalidCeremony):
		writeError(w, http.StatusUnauthorized, "PASSKEY_FAILED", "passkey sign-in failed, try again")
	case errors.Is(err, authclient.ErrOriginNotAllowed), errors.Is(err, authclient.ErrBadCredential):
		s.logger.Warn("auth: passkey misconfiguration or broken browser", "error", err)
		writeError(w, http.StatusBadRequest, "PASSKEY_FAILED", "passkey sign-in failed")
	case errors.Is(err, authclient.ErrWebAuthnDisabled):
		writeError(w, http.StatusNotFound, "WEBAUTHN_DISABLED", "passkeys are disabled")
	default:
		writeError(w, http.StatusBadGateway, "AUTH_UNAVAILABLE", "sign-in service is unavailable")
	}
}

// --- /api/session ---

type childView struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	BirthDate   string `json:"birthDate"`
	Timezone    string `json:"timezone"`
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	sess, _ := sessionFromCtx(r.Context())
	cookie, _ := r.Cookie(sessionCookie)

	children, err := s.visibleChildren(r.Context(), sess.User.Username, cookie.Value)
	if err != nil {
		writeCardError(w, err, false)
		return
	}

	views := make([]childView, 0, len(children))
	for _, child := range children {
		views = append(views, childView{
			ID:          child.ID,
			DisplayName: child.DisplayName,
			BirthDate:   child.BirthDate,
			Timezone:    child.Timezone,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":     sess.User,
		"children": views,
		"banners":  s.bannerViews(),
	})
}

type bannerView struct {
	ID        string            `json:"id"`
	Type      string            `json:"type"`
	Icon      string            `json:"icon,omitempty"`
	Message   map[string]string `json:"message"`
	Frequency bannerFrequency   `json:"frequency"`
}

type bannerFrequency struct {
	Mode         string `json:"mode"`
	At           string `json:"at,omitempty"`
	EverySeconds int64  `json:"everySeconds,omitempty"`
}

// bannerViews lists the enabled banners for the PWA; disabled ones are not
// published at all. Always a non-nil slice so the JSON is [] not null.
func (s *Server) bannerViews() []bannerView {
	views := make([]bannerView, 0, len(s.banners))
	for _, b := range s.banners {
		if !b.Enabled {
			continue
		}
		views = append(views, bannerView{
			ID:      b.ID,
			Type:    b.Type,
			Icon:    b.Icon,
			Message: b.Message,
			Frequency: bannerFrequency{
				Mode:         b.Frequency.Mode,
				At:           b.Frequency.At,
				EverySeconds: int64(b.Frequency.Every.Seconds()),
			},
		})
	}
	return views
}

// visibleChildren probes each configured child with list_diapers (limit 1,
// today) as the user and omits children answering USER_NOT_FOUND, so names
// of unreadable children are never shown (spec §5.1). Results are cached per
// session for 10 minutes.
func (s *Server) visibleChildren(ctx context.Context, username, sessionToken string) ([]config.ChildConfig, error) {
	key := hashKey(sessionToken)

	s.probesMu.Lock()
	if entry, ok := s.probes[key]; ok && time.Now().Before(entry.expiresAt) {
		s.probesMu.Unlock()
		return entry.children, nil
	}
	s.probesMu.Unlock()

	visible := make([]config.ChildConfig, 0, len(s.children))
	for _, child := range s.children {
		loc, err := time.LoadLocation(child.Timezone)
		if err != nil {
			return nil, fmt.Errorf("httpserver: child %s timezone: %w", child.ID, err)
		}
		today := time.Now().In(loc).Format("2006-01-02")

		err = s.card.Call(ctx, "medical.list_diapers", map[string]any{
			"userId":    username,
			"subjectId": child.ID,
			"from":      today,
			"to":        today,
			"limit":     1,
		}, nil)
		if err != nil {
			var cardErr *mcpclient.CardError
			if errors.As(err, &cardErr) && cardErr.Code == "USER_NOT_FOUND" {
				continue // no read access — omit, indistinguishable from absent
			}
			return nil, err
		}
		visible = append(visible, child)
	}

	s.probesMu.Lock()
	s.probes[key] = probeEntry{children: visible, expiresAt: time.Now().Add(probeTTL)}
	s.probesMu.Unlock()
	return visible, nil
}

// --- child selection (spec §3.2, S-3) ---

// resolveChild picks the configured child a data route acts on. With one
// configured child the parameter is optional; with several it is required.
// The browser can only choose among configured children — userId/subjectId
// themselves are never browser-set (spec §5.1).
func (s *Server) resolveChild(r *http.Request) (config.ChildConfig, *apiError) {
	want := r.URL.Query().Get("child")
	if want == "" {
		if len(s.children) == 1 {
			return s.children[0], nil
		}
		return config.ChildConfig{}, &apiError{status: http.StatusBadRequest, code: "CHILD_REQUIRED", message: "child parameter is required"}
	}
	for _, child := range s.children {
		if child.ID == want {
			return child, nil
		}
	}
	return config.ChildConfig{}, &apiError{status: http.StatusBadRequest, code: "UNKNOWN_CHILD", message: "unknown child"}
}

// --- error mapping (spec §3.2, S-7) ---

type apiError struct {
	status  int
	code    string
	message string
}

// writeCardError maps a medical-card call failure to the browser answer.
// stateRoute marks routes where INVALID_* means a cross-device conflict
// (409 STATE_CONFLICT with details.cause) rather than a bad input (422).
func writeCardError(w http.ResponseWriter, err error, stateRoute bool) {
	var cardErr *mcpclient.CardError
	switch {
	case errors.As(err, &cardErr):
		if cardErr.Code == "USER_NOT_FOUND" {
			writeError(w, http.StatusForbidden, "NO_ACCESS", "no access")
			return
		}
		if strings.HasPrefix(cardErr.Code, "INVALID_") && stateRoute {
			writeErrorDetails(w, http.StatusConflict, "STATE_CONFLICT", "state changed on another device", map[string]any{"cause": cardErr.Code})
			return
		}
		writeError(w, http.StatusUnprocessableEntity, cardErr.Code, cardErr.Message)
	case errors.Is(err, mcpclient.ErrUpstream):
		writeError(w, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", "medical card is unavailable")
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL", "internal error")
	}
}

// --- cookies ---

func setSessionCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		// No Domain: host-only, so Miranda's cookie on the parent host is
		// never sent here (spec §9.2).
	})
}

func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

// --- JSON helpers ---

func decodeJSON(w http.ResponseWriter, r *http.Request, out any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "malformed request body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeErrorDetails(w, status, code, message, nil)
}

func writeErrorDetails(w http.ResponseWriter, status int, code, message string, details map[string]any) {
	errBody := map[string]any{"code": code, "message": message}
	if details != nil {
		errBody["details"] = details
	}
	writeJSON(w, status, map[string]any{"error": errBody})
}

func hashKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// --- request logging (spec §5.8) ---

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := requestID()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		next.ServeHTTP(rec, r.WithContext(withRequestID(r.Context(), id)))

		attrs := []any{
			"method", r.Method, "path", r.URL.Path,
			"status", rec.status, "duration_ms", time.Since(start).Milliseconds(),
			"request_id", id,
		}
		if sess, ok := sessionFromCtx(r.Context()); ok {
			attrs = append(attrs, "user", sess.User.Username)
		}
		if child := r.URL.Query().Get("child"); child != "" {
			attrs = append(attrs, "child", child)
		}
		s.logger.Info("http", attrs...)
	})
}

const requestIDCtxKey ctxKey = 2

func withRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDCtxKey, id)
}

// RequestID returns the current request's id for correlating MCP/auth call
// logs (empty outside a request).
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDCtxKey).(string)
	return id
}

func requestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Hijack passes WebSocket upgrades through the logging wrapper —
// coder/websocket's Accept needs http.Hijacker and answers 501 without it.
func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("httpserver: underlying ResponseWriter does not support hijacking")
	}
	return hj.Hijack()
}

// Flush passes streaming flushes through the same wrapper.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
