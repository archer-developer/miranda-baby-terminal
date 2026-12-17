package cardstream_test

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-baby-terminal/internal/cardstream"
)

// startClient runs a real Client against an in-memory fake of the card's
// SSE contract (httptest TLS + pinned CA, the family's fake-upstream
// pattern) and returns its subscription channel.
func startClient(t *testing.T, handler http.HandlerFunc) <-chan cardstream.Message {
	t.Helper()
	ts := httptest.NewTLSServer(handler)
	t.Cleanup(ts.Close)
	ca := filepath.Join(t.TempDir(), "card-ca.pem")
	require.NoError(t, os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw}), 0o644))

	c, err := cardstream.New(cardstream.Config{
		URL:      ts.URL + "/mcp", // the SSE endpoint is derived: /events
		Token:    "card-token",
		CACert:   ca,
		Children: []string{"kid"},
	}, nil)
	require.NoError(t, err)
	ch, unsub := c.Subscribe()
	t.Cleanup(unsub)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go c.Run(ctx)
	return ch
}

func nextMsg(t *testing.T, ch <-chan cardstream.Message) cardstream.Message {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a cardstream message")
		return cardstream.Message{}
	}
}

func writeFrame(w http.ResponseWriter, id int64, event, data string) {
	if id > 0 {
		_, _ = fmt.Fprintf(w, "id: %d\n", id)
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
	w.(http.Flusher).Flush()
}

func TestStream_ChangedFilteredAndResync(t *testing.T) {
	ch := startClient(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer card-token", r.Header.Get("Authorization"))
		require.Equal(t, "/events", r.URL.Path)
		require.Equal(t, []string{"kid"}, r.URL.Query()["user"], "server-side filter asks for the configured children")
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		writeFrame(w, 1, "journal_changed", `{"user":"kid","kind":"feeding","action":"created","entryId":"f1","loggedBy":"mom"}`)
		writeFrame(w, 2, "journal_changed", `{"user":"other","kind":"diaper","action":"created","entryId":"d1"}`)
		writeFrame(w, 0, "resync", "{}")
		<-r.Context().Done()
	})

	msg := nextMsg(t, ch)
	require.Equal(t, cardstream.Message{Type: "changed", Kind: "feeding", Action: "created", Child: "kid", EntryID: "f1", LoggedBy: "mom"}, msg)
	raw, err := json.Marshal(msg)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "mom", "the actor is for the push notifier only, never the browser")
	// The other user's event is dropped client-side too; the resync behind
	// it proves that.
	require.Equal(t, cardstream.Message{Type: "resync"}, nextMsg(t, ch))
}

func TestStream_ReconnectSendsLastEventID(t *testing.T) {
	var reqs atomic.Int64
	ch := startClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := reqs.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if n == 1 {
			writeFrame(w, 7, "journal_changed", `{"user":"kid","kind":"sleep","action":"created","entryId":"s1"}`)
			return // drop the stream: the client must resync and reconnect
		}
		require.Equal(t, "7", r.Header.Get("Last-Event-ID"), "reconnect resumes from the last seen id")
		writeFrame(w, 8, "journal_changed", `{"user":"kid","kind":"sleep","action":"updated","entryId":"s1"}`)
		<-r.Context().Done()
	})

	require.Equal(t, cardstream.Message{Type: "changed", Kind: "sleep", Action: "created", Child: "kid", EntryID: "s1"}, nextMsg(t, ch))
	require.Equal(t, cardstream.Message{Type: "resync"}, nextMsg(t, ch), "a disconnect asks every tab to refetch")
	require.Equal(t, cardstream.Message{Type: "changed", Kind: "sleep", Action: "updated", Child: "kid", EntryID: "s1"}, nextMsg(t, ch))
}
