package httpserver

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/archer-developer/miranda-baby-terminal/internal/config"
)

// wsWriteTimeout bounds one frame write / ping so a dead connection is
// dropped instead of holding a goroutine forever.
const wsWriteTimeout = 5 * time.Second

// wsPingInterval keeps an idle connection alive through the host nginx
// (proxy_read_timeout) and detects dead peers; miranda's chat WS relies on
// reconnect alone, the terminal adds the ping because its nginx vhost is
// shared with ordinary short requests.
const wsPingInterval = 30 * time.Second

// handleWSState is the live journal-change stream for the PWA (card ADR
// 015): session-cookie gated like every /api route, one subscription to
// the cardstream fan-out per connection. Messages are thin invalidation
// signals — the browser refetches the actual data through the REST routes.
// No replay: a reconnecting tab resyncs on its own (the frontend refreshes
// on every open), the same philosophy as miranda's chat WS.
func (s *Server) handleWSState(w http.ResponseWriter, r *http.Request) {
	sess, _ := sessionFromCtx(r.Context())
	cookie, _ := r.Cookie(sessionCookie)

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()

	ch, unsubscribe := s.push.Subscribe()
	defer unsubscribe()

	ctx := r.Context()
	ping := time.NewTicker(wsPingInterval)
	defer ping.Stop()

	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				return
			}
			// A change reaches a tab only if its session can see that
			// child (the same probe /api/session uses, cached). A probe
			// failure drops the event — the manual refresh still works,
			// and the next event retries the probe.
			if msg.Type == "changed" {
				visible, err := s.visibleChildren(ctx, sess.User.Username, cookie.Value)
				if err != nil {
					continue
				}
				if !slices.ContainsFunc(visible, func(c config.ChildConfig) bool { return c.ID == msg.Child }) {
					continue
				}
			}
			wctx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
			err := wsjson.Write(wctx, conn, msg)
			cancel()
			if err != nil {
				return
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
			err := conn.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}
