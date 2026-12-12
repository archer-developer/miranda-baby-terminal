package mcpclient

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testCardToken = "card-token-secret"

type diaperEntry struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

type listDiapersInput struct {
	UserID string `json:"userId"`
	Limit  int    `json:"limit"`
}

type listDiapersOutput struct {
	Entries   []diaperEntry `json:"entries"`
	Truncated bool          `json:"truncated"`
}

type logDiaperInput struct {
	UserID string `json:"userId"`
	Type   string `json:"type"`
}

type logDiaperOutput struct {
	ID string `json:"id"`
}

// fakeCard runs a real go-sdk MCP server over TLS with the terminal's bearer
// check, counting every request that reaches it so "refused before network"
// is observable.
type fakeCard struct {
	requests atomic.Int64
}

func (f *fakeCard) server() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "fake-card", Version: "0.1.0"}, nil)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "medical.list_diapers",
		Description: "fake: one diaper entry",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in listDiapersInput) (*mcp.CallToolResult, listDiapersOutput, error) {
		out := listDiapersOutput{Entries: []diaperEntry{{ID: "diap1", Type: "wet"}}}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "1 diaper"}}}, out, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "medical.log_diaper",
		Description: "fake: logs a diaper",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in logDiaperInput) (*mcp.CallToolResult, logDiaperOutput, error) {
		return nil, logDiaperOutput{ID: "diap-new"}, nil
	})

	// An LLM tool the card exposes but the terminal must never reach.
	mcp.AddTool(s, &mcp.Tool{
		Name:        "medical.ask",
		Description: "fake: LLM tool",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, struct{}, error) {
		return nil, struct{}{}, nil
	})

	// Allowed tools with controlled failure modes (raw handlers give full
	// control over IsError and the error text).
	objectSchema := &jsonschema.Schema{Type: "object"}
	s.AddTool(&mcp.Tool{
		Name:        "medical.profile",
		Description: "fake: returns a card tool error",
		InputSchema: objectSchema,
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: `{"code":"USER_NOT_FOUND","message":"no access"}`}},
		}, nil
	})
	s.AddTool(&mcp.Tool{
		Name:        "medical.list_vital_signs",
		Description: "fake: non-JSON tool error text",
		InputSchema: objectSchema,
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: "plain failure text"}},
		}, nil
	})
	s.AddTool(&mcp.Tool{
		Name:        "medical.planned_actions",
		Description: "fake: slower than the test timeout",
		InputSchema: objectSchema,
	}, func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &mcp.CallToolResult{StructuredContent: map[string]any{"ok": true}}, nil
	})

	return s
}

func startFakeCard(t *testing.T, timeout time.Duration, logger *slog.Logger) (*Client, *httptest.Server, *fakeCard) {
	t.Helper()
	f := &fakeCard{}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return f.server() }, nil)
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testCardToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.requests.Add(1)
		handler.ServeHTTP(w, r)
	})
	srv := httptest.NewTLSServer(wrapped)
	t.Cleanup(srv.Close)

	caPath := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{
		Type: "CERTIFICATE", Bytes: srv.Certificate().Raw,
	}), 0o644))

	c, err := New(Config{URL: srv.URL, Token: testCardToken, CACert: caPath, Timeout: timeout}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c, srv, f
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
}

func TestCall_DecodesStructuredContent(t *testing.T) {
	c, _, _ := startFakeCard(t, 2*time.Second, discardLogger())

	var out listDiapersOutput
	err := c.Call(context.Background(), "medical.list_diapers", listDiapersInput{UserID: "alice", Limit: 1}, &out)
	require.NoError(t, err)
	require.Len(t, out.Entries, 1)
	assert.Equal(t, "diap1", out.Entries[0].ID)
	assert.False(t, out.Truncated)
}

func TestCall_DisallowedTool_RefusedBeforeNetwork(t *testing.T) {
	c, _, f := startFakeCard(t, 2*time.Second, discardLogger())

	err := c.Call(context.Background(), "medical.ask", struct{}{}, nil)
	assert.ErrorIs(t, err, ErrToolNotAllowed)
	assert.Equal(t, int64(0), f.requests.Load(), "no request may reach the card")
}

func TestCall_LLMAndDocumentTools_Refused(t *testing.T) {
	c, _, f := startFakeCard(t, 2*time.Second, discardLogger())

	// S-22: every LLM/document tool name is refused client-side, even ones
	// the fake does not register.
	for _, name := range []string{
		"medical.ask", "medical.upload_document", "medical.get_document",
		"medical.export_profile", "execute_code", "speak",
	} {
		err := c.Call(context.Background(), name, struct{}{}, nil)
		assert.ErrorIs(t, err, ErrToolNotAllowed, name)
	}
	assert.Equal(t, int64(0), f.requests.Load())
}

func TestCall_CardErrorCarriesCode(t *testing.T) {
	c, _, _ := startFakeCard(t, 2*time.Second, discardLogger())

	err := c.Call(context.Background(), "medical.profile", struct{}{}, nil)
	var cardErr *CardError
	require.ErrorAs(t, err, &cardErr)
	assert.Equal(t, "USER_NOT_FOUND", cardErr.Code)
	assert.Equal(t, "no access", cardErr.Message)
}

func TestCall_NonJSONToolErrorStillCardError(t *testing.T) {
	c, _, _ := startFakeCard(t, 2*time.Second, discardLogger())

	err := c.Call(context.Background(), "medical.list_vital_signs", struct{}{}, nil)
	var cardErr *CardError
	require.ErrorAs(t, err, &cardErr)
	assert.Empty(t, cardErr.Code)
	assert.Equal(t, "plain failure text", cardErr.Message)
}

func TestCall_TimeoutIsUpstream(t *testing.T) {
	c, _, _ := startFakeCard(t, 50*time.Millisecond, discardLogger())

	err := c.Call(context.Background(), "medical.planned_actions", struct{}{}, nil)
	assert.ErrorIs(t, err, ErrUpstream)
}

func TestCall_ReconnectsAfterSessionClose(t *testing.T) {
	c, _, _ := startFakeCard(t, 2*time.Second, discardLogger())

	var out listDiapersOutput
	require.NoError(t, c.Call(context.Background(), "medical.list_diapers", listDiapersInput{UserID: "alice"}, &out))
	require.NoError(t, c.Close())
	// The next call must establish a fresh session, not fail on the dead one.
	require.NoError(t, c.Call(context.Background(), "medical.list_diapers", listDiapersInput{UserID: "alice"}, &out))
	assert.Len(t, out.Entries, 1)
}

func TestCall_TransportFailureIsUpstream(t *testing.T) {
	c, srv, _ := startFakeCard(t, 2*time.Second, discardLogger())
	srv.Close()

	err := c.Call(context.Background(), "medical.list_diapers", listDiapersInput{UserID: "alice"}, nil)
	assert.ErrorIs(t, err, ErrUpstream)
}

func TestTLS_WrongCA_Fails(t *testing.T) {
	f := &fakeCard{}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return f.server() }, nil)
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)

	caPath := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caPath, unrelatedCertPEM(t), 0o644))
	c, err := New(Config{URL: srv.URL, Token: testCardToken, CACert: caPath, Timeout: 2 * time.Second}, discardLogger())
	require.NoError(t, err)

	err = c.Call(context.Background(), "medical.list_diapers", listDiapersInput{UserID: "alice"}, nil)
	assert.ErrorIs(t, err, ErrUpstream)
}

func TestNew_RejectsBadConfig(t *testing.T) {
	logger := discardLogger()

	_, err := New(Config{URL: "http://127.0.0.1:8791/mcp", Token: "t", Timeout: time.Second}, logger)
	assert.ErrorContains(t, err, "https")

	_, err = New(Config{URL: "https://127.0.0.1:8791/mcp", Token: "", Timeout: time.Second}, logger)
	assert.ErrorContains(t, err, "token")

	_, err = New(Config{URL: "https://127.0.0.1:8791/mcp", Token: "t", Timeout: 0}, logger)
	assert.ErrorContains(t, err, "timeout")

	_, err = New(Config{URL: "https://127.0.0.1:8791/mcp", Token: "t", Timeout: time.Second, CACert: "/nonexistent.pem"}, logger)
	assert.ErrorContains(t, err, "ca_cert")
}

func TestNoTokenInLogs(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c, _, _ := startFakeCard(t, 2*time.Second, logger)

	var out listDiapersOutput
	require.NoError(t, c.Call(context.Background(), "medical.list_diapers", listDiapersInput{UserID: "alice"}, &out))
	assert.NotContains(t, buf.String(), testCardToken)
}

// unrelatedCertPEM generates a fresh self-signed certificate that no
// httptest server trusts or serves (httptest's built-in cert is shared).
func unrelatedCertPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "unrelated"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
