// Package httpserver is the terminal's browser-facing HTTP surface
// (spec §3.2). It grows route by route: this increment ships /healthz only;
// login relays, the session middleware, child selection and the data routes
// land with internal/authclient and internal/mcpclient.
//
// The package knows nothing about MCP or miranda-auth internals — it wraps
// handlers behind the session check and maps upstream errors to the spec's
// error shape, so the upstream clients stay swappable in tests.
package httpserver

import (
	"log/slog"
	"net/http"
)

// New builds the terminal's HTTP handler. logger is the service logger;
// request logging (method, path, user, child, status, duration_ms,
// request_id — spec §5.8) lands with the session middleware.
func New(logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()

	// The only unauthenticated endpoint; leaks nothing beyond liveness —
	// no version strings, no config values (family security rule).
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	return mux
}
