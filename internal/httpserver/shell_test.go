package httpserver

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The PWA shells mount under the same handler as the API: route precedence
// keeps /api/* and /healthz winning over the webui catch-all, and request
// logging covers the shells too (spec §5.8).

func TestShells_MountedAlongsideAPI(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	rec := doJSON(t, env.handler, http.MethodGet, "/login", "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "password-form")

	rec = doJSON(t, env.handler, http.MethodGet, "/", "")
	assert.Equal(t, http.StatusFound, rec.Code, "no session cookie → /login")

	rec = doJSON(t, env.handler, http.MethodGet, "/", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "tab-bar")

	rec = doJSON(t, env.handler, http.MethodGet, "/healthz", "")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "ok", rec.Body.String())

	rec = doJSON(t, env.handler, http.MethodGet, "/api/state?child=kid", "")
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "API precedence over the shell catch-all")

	rec = doJSON(t, env.handler, http.MethodGet, "/sw.js", "")
	assert.Equal(t, http.StatusOK, rec.Code)

	assert.Contains(t, env.logs.String(), "path=/login", "shells are request-logged")
}
