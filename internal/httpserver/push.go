package httpserver

import (
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/archer-developer/miranda-baby-terminal/internal/i18n"
	"github.com/archer-developer/miranda-baby-terminal/internal/push"
)

// deviceHeader carries the PWA's random per-install id on every API call.
// Write routes record it (push.Origins) so the notifier skips the device
// that made the change.
const deviceHeader = "X-Device-Id"

var deviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

func deviceID(r *http.Request) string {
	id := r.Header.Get(deviceHeader)
	if deviceIDPattern.MatchString(id) {
		return id
	}
	return ""
}

// markOrigin wraps a journal write route: before the card call it notes
// which device is writing, because the card's change signal can arrive
// before the response does. An unresolvable child is left to the handler to
// reject — nothing is marked.
func (s *Server) markOrigin(kind string, next http.HandlerFunc) http.HandlerFunc {
	if s.pusher == nil {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if dev := deviceID(r); dev != "" {
			if sess, ok := sessionFromCtx(r.Context()); ok {
				if child, apiErr := s.resolveChild(r); apiErr == nil {
					s.pusher.MarkOrigin(child.ID, kind, sess.User.Username, dev)
				}
			}
		}
		next(w, r)
	}
}

func (s *Server) registerPushRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/push/config", s.requireSession(s.handlePushConfig))
	if s.pusher == nil {
		return
	}
	mux.HandleFunc("PUT /api/push/subscription", s.requireSession(s.handlePushSubscribe))
	mux.HandleFunc("DELETE /api/push/subscription", s.requireSession(s.handlePushUnsubscribe))
}

func (s *Server) handlePushConfig(w http.ResponseWriter, _ *http.Request) {
	if s.pusher == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "publicKey": s.pusher.PublicKey()})
}

func (s *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
		Lang string `json:"lang"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	dev := deviceID(r)
	if !validPushEndpoint(in.Endpoint) || in.Keys.P256dh == "" || in.Keys.Auth == "" || dev == "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid push subscription")
		return
	}
	lang := in.Lang
	if !i18n.IsSupported(lang) {
		lang = i18n.Default
	}
	sess, _ := sessionFromCtx(r.Context())
	err := s.pusher.Save(r.Context(), push.Subscription{
		Endpoint: in.Endpoint,
		P256dh:   in.Keys.P256dh,
		Auth:     in.Keys.Auth,
		User:     sess.User.Username,
		DeviceID: dev,
		Lang:     lang,
	})
	if err != nil {
		s.logger.Error("httpserver: save push subscription", "error", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not save the subscription")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	sess, _ := sessionFromCtx(r.Context())
	if err := s.pusher.Remove(r.Context(), in.Endpoint, sess.User.Username); err != nil {
		s.logger.Error("httpserver: remove push subscription", "error", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not remove the subscription")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// validPushEndpoint accepts only what a real push service looks like: an
// https URL on a DNS name. The server POSTs to this URL, so a logged-in
// user must not be able to aim it at an IP literal or loopback host.
func validPushEndpoint(raw string) bool {
	if len(raw) > 2048 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return false
	}
	host := u.Hostname()
	if net.ParseIP(host) != nil || host == "localhost" || strings.HasSuffix(host, ".localhost") || !strings.Contains(host, ".") {
		return false
	}
	return true
}
