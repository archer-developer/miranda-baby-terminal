// Package cardstream is the terminal's SSE subscription to the medical
// card's journal-change signals (card ADR 015, GET /events). It turns the
// card's thin invalidation events into Messages the browser-facing
// WebSocket (/ws/state) fans out to open tabs, so the home screen updates
// in real time even when Miranda logged a feeding by voice.
//
// The BFF holds no domain data (spec C3): a Message says only "something
// changed for this child" or "resync"; the browser refetches the actual
// state through the existing REST routes. Any disconnect therefore costs
// nothing but a refetch — which is exactly what a resync broadcast asks
// every connected tab to do.
//
// Reconnect is a capped exponential backoff loop with Last-Event-ID: the
// card replays what it still buffers, and answers with a `resync` frame
// when the position is gone (trimmed ring or a card restart). The same
// pinned-TLS bearer client as the MCP session is reused (mcpclient.HTTPClient).
package cardstream

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/archer-developer/miranda-baby-terminal/internal/mcpclient"
)

const (
	reconnectBase = time.Second
	reconnectMax  = 30 * time.Second
)

// Message is what /ws/state sends to the browser. Type is "changed" (one
// journal entry changed for Child) or "resync" (refetch everything — the
// stream lost its position, or the card connection dropped and may have
// missed changes).
type Message struct {
	Type    string `json:"type"`
	Kind    string `json:"kind,omitempty"`
	Action  string `json:"action,omitempty"`
	Child   string `json:"child,omitempty"`
	EntryID string `json:"entryId,omitempty"`

	// LoggedBy is the card user that recorded the change (empty for
	// deletes). It is server-side only — the push notifier needs it to read
	// the child's state with that user's access — and never goes to the
	// browser.
	LoggedBy string `json:"-"`
}

// Config carries what New needs. URL is the card's MCP endpoint (the same
// config value mcpclient gets); the SSE endpoint is derived from its origin
// with the /events path. Children are the configured child ids to watch —
// events for anyone else are dropped (the card also filters server-side via
// ?user=; this is the client-side half of the same rule).
type Config struct {
	URL      string
	Token    string
	CACert   string
	Children []string
}

// Client is safe for concurrent use: Run is the single reconnect loop,
// Subscribe/broadcast serve any number of WebSocket connections.
type Client struct {
	url        string
	children   map[string]bool
	httpClient *http.Client
	logger     *slog.Logger

	mu   sync.Mutex
	subs map[chan Message]struct{}

	// lastID is the Last-Event-ID position; touched only by Run's loop.
	lastID int64
}

// New validates the configuration and builds the pinned-TLS bearer client.
// Like mcpclient.New it never dials: Run starts connecting in the
// background, so the service starts even while the card is down.
func New(cfg Config, logger *slog.Logger) (*Client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("cardstream: url must be an absolute https URL, got %q", cfg.URL)
	}
	if cfg.Token == "" {
		return nil, fmt.Errorf("cardstream: token must not be empty")
	}
	if len(cfg.Children) == 0 {
		return nil, fmt.Errorf("cardstream: at least one child must be configured")
	}
	u.Path = "/events"
	u.RawQuery = ""
	u.Fragment = ""

	httpClient, err := mcpclient.HTTPClient(cfg.Token, cfg.CACert)
	if err != nil {
		return nil, err
	}

	children := make(map[string]bool, len(cfg.Children))
	for _, id := range cfg.Children {
		children[id] = true
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{
		url:        u.String(),
		children:   children,
		httpClient: httpClient,
		logger:     logger,
		subs:       make(map[chan Message]struct{}),
	}, nil
}

// Subscribe registers a WebSocket connection's channel. A subscriber with
// a full channel is skipped, never blocked on — a stalled tab must not
// stall the stream; it resyncs on its next reconnect anyway.
func (c *Client) Subscribe() (ch <-chan Message, unsubscribe func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sub := make(chan Message, 16)
	c.subs[sub] = struct{}{}
	unsubscribe = func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if _, ok := c.subs[sub]; ok {
			delete(c.subs, sub)
			close(sub)
		}
	}
	return sub, unsubscribe
}

func (c *Client) broadcast(msg Message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for sub := range c.subs {
		select {
		case sub <- msg:
		default:
		}
	}
}

// Run is the reconnect loop; it blocks until ctx is cancelled. Every
// disconnect broadcasts a resync (changes may have been missed while the
// stream was down) and retries with capped backoff; a successful connect
// resets the backoff.
func (c *Client) Run(ctx context.Context) {
	backoff := reconnectBase
	for ctx.Err() == nil {
		connected, err := c.stream(ctx)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = reconnectBase
		}
		c.logger.Warn("cardstream: events stream disconnected", "error", err, "retry_in", backoff.String())
		c.broadcast(Message{Type: "resync"})
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, reconnectMax)
	}
}

// stream opens one SSE connection and consumes frames until it ends.
// connected reports whether the server accepted the subscription (200),
// which resets the reconnect backoff.
func (c *Client) stream(ctx context.Context) (connected bool, err error) {
	q := url.Values{}
	for id := range c.children {
		q.Add("user", id)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"?"+q.Encode(), nil)
	if err != nil {
		return false, fmt.Errorf("cardstream: build request: %w", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	if c.lastID > 0 {
		req.Header.Set("Last-Event-ID", strconv.FormatInt(c.lastID, 10))
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("cardstream: connect: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("cardstream: connect: status %d", resp.StatusCode)
	}

	var event, data string
	var id int64
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			if event != "" || data != "" {
				c.dispatch(event, data, id)
			}
			event, data, id = "", "", 0
		case strings.HasPrefix(line, ":"):
			// keepalive comment — nothing to do
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		case strings.HasPrefix(line, "id: "):
			if n, err := strconv.ParseInt(strings.TrimPrefix(line, "id: "), 10, 64); err == nil {
				id = n
			}
		}
	}
	return true, scanner.Err()
}

// dispatch turns one SSE frame into a Message. The card's journal_changed
// data is its journalbus.Event JSON; only the metadata fields are read.
func (c *Client) dispatch(event, data string, id int64) {
	switch event {
	case "resync":
		c.lastID = 0
		c.broadcast(Message{Type: "resync"})
	case "journal_changed":
		if id > 0 {
			c.lastID = id
		}
		var ev struct {
			UserID   string `json:"user"`
			Kind     string `json:"kind"`
			Action   string `json:"action"`
			EntryID  string `json:"entryId"`
			LoggedBy string `json:"loggedBy"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			c.logger.Warn("cardstream: malformed event frame", "error", err)
			return
		}
		if !c.children[ev.UserID] {
			return
		}
		c.broadcast(Message{Type: "changed", Kind: ev.Kind, Action: ev.Action, Child: ev.UserID, EntryID: ev.EntryID, LoggedBy: ev.LoggedBy})
	}
}
