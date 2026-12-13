package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-baby-terminal/internal/cardstream"
)

// fakePush is the hand-fake of PushSource: test-controlled fan-out of
// cardstream messages to every subscribed WebSocket connection.
type fakePush struct {
	mu   sync.Mutex
	subs map[chan cardstream.Message]struct{}
}

func newFakePush() *fakePush {
	return &fakePush{subs: make(map[chan cardstream.Message]struct{})}
}

func (f *fakePush) Subscribe() (<-chan cardstream.Message, func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := make(chan cardstream.Message, 8)
	f.subs[ch] = struct{}{}
	unsub := func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if _, ok := f.subs[ch]; ok {
			delete(f.subs, ch)
			close(ch)
		}
	}
	return ch, unsub
}

func (f *fakePush) send(msg cardstream.Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch := range f.subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

func wsURL(ts *httptest.Server) string {
	return "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/state"
}

func dialWS(t *testing.T, ts *httptest.Server, cookie *http.Cookie) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	opts := &websocket.DialOptions{}
	if cookie != nil {
		opts.HTTPHeader = http.Header{"Cookie": []string{cookie.String()}}
	}
	conn, resp, err := websocket.Dial(ctx, wsURL(ts), opts)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func TestWSState_RequiresSession(t *testing.T) {
	env := newTestEnvWithPush(t, kidChildren(), newFakePush())
	ts := httptest.NewServer(env.handler)
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, resp, err := websocket.Dial(ctx, wsURL(ts), nil)
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err, "no cookie must not upgrade")
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestWSState_UnmountedWithoutPush(t *testing.T) {
	env := newTestEnv(t, kidChildren()) // nil push
	ts := httptest.NewServer(env.handler)
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, resp, err := websocket.Dial(ctx, wsURL(ts), &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": []string{authCookie().String()}},
	})
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestWSState_DeliversVisibleChildrenAndResync(t *testing.T) {
	push := newFakePush()
	env := newTestEnvWithPush(t, twoChildren(), push)
	ts := httptest.NewServer(env.handler)
	t.Cleanup(ts.Close)
	conn := dialWS(t, ts, authCookie())

	push.send(cardstream.Message{Type: "changed", Kind: "feeding", Action: "created", Child: "kid", EntryID: "f1"})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var msg cardstream.Message
	require.NoError(t, wsjson.Read(ctx, conn, &msg))
	require.Equal(t, cardstream.Message{Type: "changed", Kind: "feeding", Action: "created", Child: "kid", EntryID: "f1"}, msg)

	// "hidden" answers USER_NOT_FOUND on the access probe: its change must
	// not reach the tab. The resync behind it proves the filter dropped it.
	push.send(cardstream.Message{Type: "changed", Kind: "diaper", Action: "created", Child: "hidden", EntryID: "h1"})
	push.send(cardstream.Message{Type: "resync"})
	require.NoError(t, wsjson.Read(ctx, conn, &msg))
	require.Equal(t, "resync", msg.Type, "the hidden child's change must not reach the tab")
}
