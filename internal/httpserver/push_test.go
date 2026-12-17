package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-baby-terminal/internal/push"
)

type fakePusher struct {
	saved   []push.Subscription
	removed [][2]string
	marks   [][4]string
}

func (f *fakePusher) PublicKey() string { return "vapid-public" }
func (f *fakePusher) Save(_ context.Context, s push.Subscription) error {
	f.saved = append(f.saved, s)
	return nil
}
func (f *fakePusher) Remove(_ context.Context, endpoint, user string) error {
	f.removed = append(f.removed, [2]string{endpoint, user})
	return nil
}
func (f *fakePusher) MarkOrigin(child, kind, user, device string) {
	f.marks = append(f.marks, [4]string{child, kind, user, device})
}

const goodSub = `{"endpoint":"https://fcm.googleapis.com/fcm/send/abc","keys":{"p256dh":"P","auth":"A"},"lang":"be"}`

func doWithDevice(t *testing.T, h http.Handler, method, path, body, device string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if device != "" {
		req.Header.Set(deviceHeader, device)
	}
	req.AddCookie(authCookie())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPushConfig_DisabledWithoutPusher(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	rec := doJSON(t, env.handler, http.MethodGet, "/api/push/config", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"enabled":false}`, rec.Body.String())

	rec = doJSON(t, env.handler, http.MethodPut, "/api/push/subscription", goodSub, authCookie())
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, "registration is not mounted without a pusher")
}

func TestPushConfig_ExposesPublicKey_AndNeedsSession(t *testing.T) {
	env := newTestEnvWithPusher(t, kidChildren(), &fakePusher{})

	rec := doJSON(t, env.handler, http.MethodGet, "/api/push/config", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"enabled":true,"publicKey":"vapid-public"}`, rec.Body.String())

	rec = doJSON(t, env.handler, http.MethodGet, "/api/push/config", "")
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestPushSubscribe_BindsSessionUserAndDevice(t *testing.T) {
	p := &fakePusher{}
	env := newTestEnvWithPusher(t, kidChildren(), p)

	rec := doWithDevice(t, env.handler, http.MethodPut, "/api/push/subscription", goodSub, "dev-12345678")
	require.Equal(t, http.StatusNoContent, rec.Code)

	require.Len(t, p.saved, 1)
	assert.Equal(t, "alice", p.saved[0].User, "the user is the introspected session, never the body")
	assert.Equal(t, "dev-12345678", p.saved[0].DeviceID)
	assert.Equal(t, "be", p.saved[0].Lang)
}

func TestPushSubscribe_Rejections(t *testing.T) {
	cases := []struct {
		name, body, device string
	}{
		{"http endpoint", `{"endpoint":"http://push.example.com/x","keys":{"p256dh":"P","auth":"A"}}`, "dev-12345678"},
		{"ip literal endpoint", `{"endpoint":"https://10.0.0.5/x","keys":{"p256dh":"P","auth":"A"}}`, "dev-12345678"},
		{"localhost endpoint", `{"endpoint":"https://localhost/x","keys":{"p256dh":"P","auth":"A"}}`, "dev-12345678"},
		{"missing keys", `{"endpoint":"https://push.example.com/x","keys":{"p256dh":"","auth":""}}`, "dev-12345678"},
		{"missing device id", goodSub, ""},
		{"bad device id", goodSub, "x"},
		{"unknown field", `{"endpoint":"https://push.example.com/x","keys":{"p256dh":"P","auth":"A"},"user":"bob"}`, "dev-12345678"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &fakePusher{}
			env := newTestEnvWithPusher(t, kidChildren(), p)
			rec := doWithDevice(t, env.handler, http.MethodPut, "/api/push/subscription", tc.body, tc.device)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Empty(t, p.saved)
		})
	}
}

func TestPushUnsubscribe_ScopedToSessionUser(t *testing.T) {
	p := &fakePusher{}
	env := newTestEnvWithPusher(t, kidChildren(), p)

	rec := doWithDevice(t, env.handler, http.MethodDelete, "/api/push/subscription", `{"endpoint":"https://push.example.com/x"}`, "")
	require.Equal(t, http.StatusNoContent, rec.Code)
	assert.Equal(t, [][2]string{{"https://push.example.com/x", "alice"}}, p.removed)
}

func TestWrites_MarkTheWritingDevice(t *testing.T) {
	p := &fakePusher{}
	env := newTestEnvWithPusher(t, kidChildren(), p)

	rec := doWithDevice(t, env.handler, http.MethodPost, "/api/sleeps/start?child=kid", `{}`, "dev-12345678")
	require.Equal(t, http.StatusOK, rec.Code)
	rec = doWithDevice(t, env.handler, http.MethodPost, "/api/diapers?child=kid", `{"type":"wet"}`, "dev-12345678")
	require.Equal(t, http.StatusOK, rec.Code)

	assert.Equal(t, [][4]string{
		{"kid", "sleep", "alice", "dev-12345678"},
		{"kid", "diaper", "alice", "dev-12345678"},
	}, p.marks)
}

func TestWrites_WithoutDeviceHeaderMarkNothing(t *testing.T) {
	p := &fakePusher{}
	env := newTestEnvWithPusher(t, kidChildren(), p)

	rec := doWithDevice(t, env.handler, http.MethodPost, "/api/sleeps/start?child=kid", `{}`, "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, p.marks)
}
