package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-baby-terminal/internal/authclient"
	"github.com/archer-developer/miranda-baby-terminal/internal/config"
	"github.com/archer-developer/miranda-baby-terminal/internal/mcpclient"
)

// --- fakes of the two upstream contracts ---

type fakeAuth struct {
	mu        sync.Mutex
	loggedOut map[string]bool
	// lastCredential records what finish relayed, to assert pass-through.
	lastCredential json.RawMessage
}

func (f *fakeAuth) handler() http.Handler {
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	writeErr := func(w http.ResponseWriter, status int, code string) {
		writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": code}})
	}
	loginAnswer := func(username string) map[string]any {
		return map[string]any{
			"session_token": "tok-" + username,
			"expires_at":    time.Now().Add(time.Hour).UTC().Truncate(time.Second),
			"key_bearing":   false,
			"user":          map[string]string{"username": username, "full_name": "Full " + username},
		}
	}

	mux.HandleFunc("POST /v1/login/password", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Username, Password string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch {
		case in.Username == "limited":
			w.Header().Set("Retry-After", "120")
			writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED")
		case in.Password == "good":
			writeJSON(w, http.StatusOK, loginAnswer(in.Username))
		default:
			writeErr(w, http.StatusUnauthorized, "INVALID_CREDENTIALS")
		}
	})
	mux.HandleFunc("POST /v1/webauthn/login/begin", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"challenge_id":       "ch1",
			"public_key_options": map[string]any{"publicKey": map[string]any{"challenge": "abc", "rpId": "miranda.example"}},
		})
	})
	mux.HandleFunc("POST /v1/webauthn/login/finish", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ChallengeID string          `json:"challenge_id"`
			Credential  json.RawMessage `json:"credential"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		f.lastCredential = in.Credential
		f.mu.Unlock()
		switch in.ChallengeID {
		case "ch1":
			writeJSON(w, http.StatusOK, loginAnswer("alice"))
		case "badassert":
			writeErr(w, http.StatusUnauthorized, "INVALID_ASSERTION")
		case "badorigin":
			writeErr(w, http.StatusForbidden, "ORIGIN_NOT_ALLOWED")
		default:
			writeErr(w, http.StatusUnauthorized, "INVALID_CEREMONY")
		}
	})
	mux.HandleFunc("POST /v1/sessions/introspect", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			SessionToken string `json:"session_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		active := strings.HasPrefix(in.SessionToken, "tok-") && !f.loggedOut[in.SessionToken]
		f.mu.Unlock()
		if !active {
			writeJSON(w, http.StatusOK, map[string]any{"active": false})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"active":     true,
			"user":       map[string]string{"username": "alice", "full_name": "Full alice"},
			"expires_at": time.Now().Add(time.Hour).UTC().Truncate(time.Second),
		})
	})
	mux.HandleFunc("GET /v1/info", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"webauthn_enabled": true})
	})
	mux.HandleFunc("POST /v1/logout", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			SessionToken string `json:"session_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		f.loggedOut[in.SessionToken] = true
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{})
	})
	return mux
}

// fakeCard is a real go-sdk MCP server answering the terminal's journal
// tools. It records every tool call (identity assertions), can force an
// error code per tool, and serves seeded list entries. Subject "hidden"
// gets USER_NOT_FOUND on list_diapers (the access probe).
type fakeCard struct {
	requests atomic.Int64 // tool calls only, not MCP session setup

	mu      sync.Mutex
	calls   []cardCall
	errCode map[string]string // tool → code to answer with IsError
	lists   map[string][]any  // list tool → seeded entries
}

type cardCall struct {
	tool string
	args map[string]any
}

func (f *fakeCard) record(tool string, args map[string]any) {
	f.mu.Lock()
	f.calls = append(f.calls, cardCall{tool: tool, args: args})
	f.mu.Unlock()
}

func (f *fakeCard) callsFor(tool string) []cardCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []cardCall
	for _, c := range f.calls {
		if c.tool == tool {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeCard) handler() http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "fake-card", Version: "0.1.0"}, nil)
	objectSchema := &jsonschema.Schema{Type: "object"}

	add := func(name string, fn func(args map[string]any) (*mcp.CallToolResult, error)) {
		server.AddTool(&mcp.Tool{Name: name, Description: "fake", InputSchema: objectSchema},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				f.requests.Add(1)
				var args map[string]any
				_ = json.Unmarshal(req.Params.Arguments, &args)
				f.record(name, args)

				f.mu.Lock()
				code := f.errCode[name]
				f.mu.Unlock()
				if code != "" {
					return &mcp.CallToolResult{
						IsError: true,
						Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(`{"code":%q,"message":"fake"}`, code)}},
					}, nil
				}
				return fn(args)
			})
	}
	structured := func(v any) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{StructuredContent: v}, nil
	}
	listAnswer := func(tool string, args map[string]any) (*mcp.CallToolResult, error) {
		if tool == "medical.list_diapers" && args["subjectId"] == "hidden" {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: `{"code":"USER_NOT_FOUND","message":"no access"}`}},
			}, nil
		}
		f.mu.Lock()
		entries := f.lists[tool]
		f.mu.Unlock()
		if entries == nil {
			entries = []any{}
		}
		return structured(map[string]any{"entries": entries, "truncated": false})
	}

	for _, tool := range []string{"medical.list_feedings", "medical.list_diapers", "medical.list_sleeps", "medical.list_walks"} {
		tool := tool
		add(tool, func(args map[string]any) (*mcp.CallToolResult, error) { return listAnswer(tool, args) })
	}

	add("medical.log_feeding", func(args map[string]any) (*mcp.CallToolResult, error) {
		entries, _ := args["entries"].([]any)
		entry, _ := entries[0].(map[string]any)
		out := map[string]any{"feedingId": "f-new"}
		for k, v := range entry {
			out[k] = v
		}
		if out["startedAt"] == nil {
			out["startedAt"] = "2026-12-12 12:00"
		}
		return structured(map[string]any{"entries": []any{out}})
	})
	add("medical.finish_feeding", func(args map[string]any) (*mcp.CallToolResult, error) {
		id, _ := args["feedingId"].(string)
		if id == "" {
			id = "f-open"
		}
		ended, _ := args["endedAt"].(string)
		if ended == "" {
			ended = "2026-12-12 12:30"
		}
		return structured(map[string]any{
			"feedingId": id, "type": "breast", "startedAt": "2026-12-12 12:00", "endedAt": ended,
		})
	})
	add("medical.log_diaper", func(args map[string]any) (*mcp.CallToolResult, error) {
		entries, _ := args["entries"].([]any)
		entry, _ := entries[0].(map[string]any)
		out := map[string]any{"diaperId": "d-new"}
		for k, v := range entry {
			out[k] = v
		}
		if out["changedAt"] == nil {
			out["changedAt"] = "2026-12-12 12:00"
		}
		return structured(map[string]any{"entries": []any{out}})
	})
	add("medical.log_sleep", func(args map[string]any) (*mcp.CallToolResult, error) {
		entries, _ := args["entries"].([]any)
		entry, _ := entries[0].(map[string]any)
		out := map[string]any{"sleepId": "s-new"}
		for k, v := range entry {
			out[k] = v
		}
		if out["startedAt"] == nil {
			out["startedAt"] = "2026-12-12 12:00"
		}
		if out["endedAt"] == nil {
			out["open"] = true
		}
		return structured(map[string]any{"entries": []any{out}})
	})
	add("medical.finish_sleep", func(args map[string]any) (*mcp.CallToolResult, error) {
		ended, _ := args["endedAt"].(string)
		if ended == "" {
			ended = "2026-12-12 12:30"
		}
		return structured(map[string]any{
			"sleepId": "s-open", "type": "nap", "startedAt": "2026-12-12 11:00", "endedAt": ended,
		})
	})
	add("medical.log_walk", func(args map[string]any) (*mcp.CallToolResult, error) {
		entries, _ := args["entries"].([]any)
		entry, _ := entries[0].(map[string]any)
		out := map[string]any{"walkId": "walk-new"}
		for k, v := range entry {
			out[k] = v
		}
		if out["startedAt"] == nil {
			out["startedAt"] = "2026-12-12 12:00"
		}
		if out["endedAt"] == nil {
			out["open"] = true
		}
		return structured(map[string]any{"entries": []any{out}})
	})
	add("medical.finish_walk", func(args map[string]any) (*mcp.CallToolResult, error) {
		ended, _ := args["endedAt"].(string)
		if ended == "" {
			ended = "2026-12-12 12:30"
		}
		return structured(map[string]any{
			"walkId": "walk-open", "startedAt": "2026-12-12 11:00", "endedAt": ended,
		})
	})
	for _, tool := range []string{"medical.delete_feeding", "medical.delete_diaper", "medical.delete_sleep", "medical.delete_walk"} {
		add(tool, func(map[string]any) (*mcp.CallToolResult, error) {
			return structured(map[string]any{"deleted": true})
		})
	}

	add("medical.profile", func(map[string]any) (*mcp.CallToolResult, error) {
		return structured(map[string]any{
			"patient":         map[string]any{"name": "Малыш", "birthDate": "2026-01-01"},
			"activeDiagnoses": []any{},
			"allergies":       []any{},
			"vaccinations":    []any{},
		})
	})
	add("medical.planned_actions", func(map[string]any) (*mcp.CallToolResult, error) {
		return structured(map[string]any{"actions": []any{
			map[string]any{"plannedActionId": "plan1", "type": "vaccination", "description": "АКДС", "dueDateFrom": "2026-12-20", "overdue": false, "status": "pending"},
		}})
	})
	add("medical.list_vital_signs", func(args map[string]any) (*mcp.CallToolResult, error) {
		f.mu.Lock()
		seeded := f.lists["medical.list_vital_signs"]
		f.mu.Unlock()
		entries := []any{}
		for _, e := range seeded {
			if m, ok := e.(map[string]any); ok && m["type"] == args["type"] {
				entries = append(entries, m)
			}
		}
		return structured(map[string]any{"entries": entries, "truncated": false})
	})

	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
}

// --- test environment: real clients against the fakes ---

type testEnv struct {
	handler  http.Handler
	authSrv  *httptest.Server
	cardSrv  *httptest.Server
	auth     *fakeAuth
	card     *fakeCard
	cardReqs *atomic.Int64
	logs     *bytes.Buffer
	push     PushSource // nil by default; ws_test.go sets it before newTestEnv builds the handler
	pusher   Pusher     // nil by default; push_test.go sets it via newTestEnvWithPusher
}

func newTestEnv(t *testing.T, children []config.ChildConfig) *testEnv {
	t.Helper()
	return newTestEnvWithPush(t, children, nil)
}

func newTestEnvWithPush(t *testing.T, children []config.ChildConfig, push PushSource) *testEnv {
	t.Helper()
	return newTestEnvFull(t, children, push, nil)
}

func newTestEnvWithPusher(t *testing.T, children []config.ChildConfig, pusher Pusher) *testEnv {
	t.Helper()
	return newTestEnvFull(t, children, nil, pusher)
}

func newTestEnvFull(t *testing.T, children []config.ChildConfig, push PushSource, pusher Pusher, extra ...Option) *testEnv {
	t.Helper()
	env := &testEnv{
		auth:   &fakeAuth{loggedOut: make(map[string]bool)},
		card:   &fakeCard{errCode: make(map[string]string), lists: make(map[string][]any)},
		logs:   &bytes.Buffer{},
		push:   push,
		pusher: pusher,
	}
	env.cardReqs = &env.card.requests
	logger := slog.New(slog.NewTextHandler(env.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	env.authSrv = httptest.NewTLSServer(env.auth.handler())
	t.Cleanup(env.authSrv.Close)
	env.cardSrv = httptest.NewTLSServer(env.card.handler())
	t.Cleanup(env.cardSrv.Close)

	authCA := filepath.Join(t.TempDir(), "auth-ca.pem")
	require.NoError(t, os.WriteFile(authCA, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: env.authSrv.Certificate().Raw}), 0o644))
	cardCA := filepath.Join(t.TempDir(), "card-ca.pem")
	require.NoError(t, os.WriteFile(cardCA, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: env.cardSrv.Certificate().Raw}), 0o644))

	auth, err := authclient.New(authclient.Config{URL: env.authSrv.URL, Token: "auth-client-token", CACert: authCA, CacheTTL: time.Minute}, logger)
	require.NoError(t, err)
	card, err := mcpclient.New(mcpclient.Config{URL: env.cardSrv.URL, Token: "card-token", CACert: cardCA, Timeout: 2 * time.Second}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = card.Close() })

	cfg := config.Default()
	cfg.PublicOrigin = "https://baby.example.com"
	cfg.Children = children
	var opts []Option
	if env.pusher != nil {
		opts = append(opts, WithPusher(env.pusher))
	}
	opts = append(opts, extra...)
	env.handler = New(cfg, auth, card, env.push, logger, opts...)
	return env
}

func kidChildren() []config.ChildConfig {
	return []config.ChildConfig{
		{ID: "kid", DisplayName: "Малыш", BirthDate: "2026-01-01", Timezone: "Europe/Minsk"},
	}
}

func twoChildren() []config.ChildConfig {
	return append(kidChildren(), config.ChildConfig{ID: "hidden", DisplayName: "Скрытый", BirthDate: "2025-01-01", Timezone: "UTC"})
}

func doJSON(t *testing.T, h http.Handler, method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func sessionCookieFrom(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatalf("no %s cookie in response", sessionCookie)
	return nil
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), "body: %s", rec.Body.String())
	return body.Error.Code
}

// --- tests ---

func TestHealthz_OK_NoDetail(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	rec := doJSON(t, env.handler, http.MethodGet, "/healthz", "")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ok", rec.Body.String())
}

func TestPasswordLogin_SetsHostOnlySecureCookie(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	rec := doJSON(t, env.handler, http.MethodPost, "/api/auth/password", `{"username":"alice","password":"good"}`)
	require.Equal(t, http.StatusOK, rec.Code)

	cookie := sessionCookieFrom(t, rec)
	assert.Equal(t, "tok-alice", cookie.Value)
	assert.Empty(t, cookie.Domain, "host-only: Miranda's cookie on the parent host must never cross (S-71)")
	assert.True(t, cookie.HttpOnly)
	assert.True(t, cookie.Secure)
	assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	assert.Equal(t, "/", cookie.Path)
	assert.Contains(t, rec.Body.String(), `"username":"alice"`)
}

func TestPasswordLogin_InvalidCredentials_401(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	rec := doJSON(t, env.handler, http.MethodPost, "/api/auth/password", `{"username":"alice","password":"wrong"}`)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, "INVALID_CREDENTIALS", errorCode(t, rec))
}

func TestPasswordLogin_RateLimited_429_PassesRetryAfter(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	rec := doJSON(t, env.handler, http.MethodPost, "/api/auth/password", `{"username":"limited","password":"good"}`)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Equal(t, "RATE_LIMITED", errorCode(t, rec))
	assert.Equal(t, "120", rec.Header().Get("Retry-After"))
}

func TestWebAuthnBeginFinish_RelaysCredentialUnchanged(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	rec := doJSON(t, env.handler, http.MethodPost, "/api/auth/webauthn/begin", `{}`)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"challenge_id":"ch1"`)
	// The upstream nests the browser options under publicKey; the relay
	// passes the whole structure through unchanged (the PWA unwraps it).
	assert.Contains(t, rec.Body.String(), `"public_key_options":{"publicKey":{"challenge":"abc","rpId":"miranda.example"}}`)

	credential := `{"id":"cred1","response":{"clientDataJSON":"eyJ0eXBlIjoid2ViYXV0aG4uZ2V0In0="}}`
	rec = doJSON(t, env.handler, http.MethodPost, "/api/auth/webauthn/finish",
		fmt.Sprintf(`{"challenge_id":"ch1","credential":%s}`, credential))
	require.Equal(t, http.StatusOK, rec.Code)
	sessionCookieFrom(t, rec)

	env.auth.mu.Lock()
	assert.JSONEq(t, credential, string(env.auth.lastCredential))
	env.auth.mu.Unlock()
}

func TestWebAuthnFinish_ErrorMapping(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	rec := doJSON(t, env.handler, http.MethodPost, "/api/auth/webauthn/finish", `{"challenge_id":"badassert","credential":{}}`)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, "PASSKEY_FAILED", errorCode(t, rec))

	rec = doJSON(t, env.handler, http.MethodPost, "/api/auth/webauthn/finish", `{"challenge_id":"badorigin","credential":{}}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "PASSKEY_FAILED", errorCode(t, rec))
}

func TestLogout_ClearsCookieAndKillsSession(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	rec := doJSON(t, env.handler, http.MethodPost, "/api/auth/password", `{"username":"alice","password":"good"}`)
	cookie := sessionCookieFrom(t, rec)

	rec = doJSON(t, env.handler, http.MethodPost, "/api/auth/logout", `{}`, cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	cleared := sessionCookieFrom(t, rec)
	assert.Negative(t, cleared.MaxAge)

	// The dead token must not pass the middleware anymore.
	rec = doJSON(t, env.handler, http.MethodGet, "/api/session", "", cookie)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestSession_NoCookie_401(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	rec := doJSON(t, env.handler, http.MethodGet, "/api/session", "")
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, "UNAUTHENTICATED", errorCode(t, rec))
}

func TestSession_AuthDown_502_KeepsCookie(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	cookie := &http.Cookie{Name: sessionCookie, Value: "tok-alice"}

	env.authSrv.Close() // introspection now fails at transport level

	rec := doJSON(t, env.handler, http.MethodGet, "/api/session", "", cookie)
	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.Equal(t, "AUTH_UNAVAILABLE", errorCode(t, rec))
	assert.Empty(t, rec.Result().Cookies(), "an outage must never clear the cookie (S-4)")
}

func TestSession_OmitsInaccessibleChildren(t *testing.T) {
	env := newTestEnv(t, twoChildren())
	cookie := &http.Cookie{Name: sessionCookie, Value: "tok-alice"}

	rec := doJSON(t, env.handler, http.MethodGet, "/api/session", "", cookie)
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Children []childView `json:"children"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Children, 1)
	assert.Equal(t, "kid", body.Children[0].ID)
	assert.NotContains(t, rec.Body.String(), "Скрытый", "unreadable children's names must never be shown")
}

func TestSession_ReportsBanners(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	cookie := &http.Cookie{Name: sessionCookie, Value: "tok-alice"}

	rec := doJSON(t, env.handler, http.MethodGet, "/api/session", "", cookie)
	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Banners []bannerView `json:"banners"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Banners, 1, "the vitamin D banner is on by default")
	assert.Equal(t, "vitamin_d", body.Banners[0].ID)
	assert.Equal(t, "daily", body.Banners[0].Frequency.Mode)
	assert.Equal(t, "08:00", body.Banners[0].Frequency.At)
	assert.NotEmpty(t, body.Banners[0].Message["ru"])
}

func TestSession_DisabledBannerNotPublished(t *testing.T) {
	s := &Server{banners: []config.BannerConfig{{ID: "x", Enabled: false}}}
	assert.Empty(t, s.bannerViews())
	assert.NotNil(t, s.bannerViews(), "empty list must encode as [] not null")
}

func TestSession_ProbeCachedPerSession(t *testing.T) {
	env := newTestEnv(t, twoChildren())
	cookie := &http.Cookie{Name: sessionCookie, Value: "tok-alice"}

	for range 2 {
		rec := doJSON(t, env.handler, http.MethodGet, "/api/session", "", cookie)
		require.Equal(t, http.StatusOK, rec.Code)
	}
	assert.Equal(t, int64(2), env.cardReqs.Load(), "second call must use the 10-min probe cache, not re-probe")
}

func TestResolveChild(t *testing.T) {
	single := &Server{children: kidChildren()}
	multi := &Server{children: twoChildren()}

	child, apiErr := single.resolveChild(httptest.NewRequest(http.MethodGet, "/api/state", nil))
	assert.Nil(t, apiErr)
	assert.Equal(t, "kid", child.ID)

	_, apiErr = multi.resolveChild(httptest.NewRequest(http.MethodGet, "/api/state", nil))
	require.NotNil(t, apiErr)
	assert.Equal(t, "CHILD_REQUIRED", apiErr.code)

	_, apiErr = multi.resolveChild(httptest.NewRequest(http.MethodGet, "/api/state?child=nope", nil))
	require.NotNil(t, apiErr)
	assert.Equal(t, "UNKNOWN_CHILD", apiErr.code)

	child, apiErr = multi.resolveChild(httptest.NewRequest(http.MethodGet, "/api/state?child=hidden", nil))
	assert.Nil(t, apiErr)
	assert.Equal(t, "hidden", child.ID)
}

func TestWriteCardError_Mapping(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		stateRoute bool
		wantStatus int
		wantCode   string
		wantCause  string
	}{
		{"user not found", &mcpclient.CardError{Code: "USER_NOT_FOUND"}, false, http.StatusForbidden, "NO_ACCESS", ""},
		{"invalid on state route", &mcpclient.CardError{Code: "INVALID_FEEDING"}, true, http.StatusConflict, "STATE_CONFLICT", "INVALID_FEEDING"},
		{"invalid on input route", &mcpclient.CardError{Code: "INVALID_FEEDING"}, false, http.StatusUnprocessableEntity, "INVALID_FEEDING", ""},
		{"upstream down", mcpclient.ErrUpstream, false, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", ""},
		{"unexpected", fmt.Errorf("boom"), false, http.StatusInternalServerError, "INTERNAL", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeCardError(rec, tc.err, tc.stateRoute)
			assert.Equal(t, tc.wantStatus, rec.Code)
			assert.Equal(t, tc.wantCode, errorCode(t, rec))
			if tc.wantCause != "" {
				assert.Contains(t, rec.Body.String(), `"cause":"`+tc.wantCause+`"`)
			}
		})
	}
}

func TestLoginBody_UnknownField_400(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	rec := doJSON(t, env.handler, http.MethodPost, "/api/auth/password", `{"username":"alice","password":"good","extra":1}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "BAD_REQUEST", errorCode(t, rec))
}

func TestNoSecretsInLogs(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	rec := doJSON(t, env.handler, http.MethodPost, "/api/auth/password", `{"username":"alice","password":"good"}`)
	require.Equal(t, http.StatusOK, rec.Code)
	cookie := sessionCookieFrom(t, rec)
	doJSON(t, env.handler, http.MethodGet, "/api/session", "", cookie)

	logs := env.logs.String()
	assert.NotContains(t, logs, "auth-client-token")
	assert.NotContains(t, logs, "card-token")
	assert.NotContains(t, logs, cookie.Value)
	assert.NotContains(t, logs, `"password"`)
}
