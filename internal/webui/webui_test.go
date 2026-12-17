package webui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-baby-terminal/internal/authclient"
)

type fakeInfo struct {
	enabled bool
	err     error
}

func (f fakeInfo) Info(context.Context) (authclient.Info, error) {
	return authclient.Info{WebAuthnEnabled: f.enabled}, f.err
}

func newHandler(t *testing.T, info InfoProvider) *Handler {
	t.Helper()
	h, err := New("baby_terminal_session", info, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	return h
}

func do(t *testing.T, h *Handler, method, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

var versionRe = regexp.MustCompile(`/static/v([a-f0-9]{12})/css/styles\.css`)

func assetVersionOf(t *testing.T, body string) string {
	t.Helper()
	m := versionRe.FindStringSubmatch(body)
	require.Len(t, m, 2, "no versioned stylesheet URL in shell")
	return m[1]
}

func TestLogin_RendersLocalized(t *testing.T) {
	h := newHandler(t, fakeInfo{enabled: true})

	rec := do(t, h, http.MethodGet, "/login")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `<html lang="ru"`, "default fallback is ru (S-68)")
	assert.Contains(t, rec.Body.String(), "Войти по биометрии")
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))

	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.Header.Set("Accept-Language", "be-BY,ru;q=0.9")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Contains(t, rec.Body.String(), `<html lang="be"`)
	assert.Contains(t, rec.Body.String(), "Увайсці па біяметрыі")

	rec = do(t, h, http.MethodGet, "/login", &http.Cookie{Name: "baby_terminal_lang", Value: "en"})
	assert.Contains(t, rec.Body.String(), `<html lang="en"`)
	assert.Contains(t, rec.Body.String(), "Sign in with biometrics")
}

func TestLogin_PasskeysDisabledOrDown(t *testing.T) {
	h := newHandler(t, fakeInfo{enabled: false})
	rec := do(t, h, http.MethodGet, "/login")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "biometric-login")

	// An auth outage hides the passkey button but never blocks the page.
	h = newHandler(t, fakeInfo{err: errors.New("auth down")})
	rec = do(t, h, http.MethodGet, "/login")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "biometric-login")
	assert.Contains(t, rec.Body.String(), "password-form")
}

func TestIndex_RedirectsWithoutCookie(t *testing.T) {
	h := newHandler(t, fakeInfo{enabled: true})
	rec := do(t, h, http.MethodGet, "/")
	assert.Equal(t, http.StatusFound, rec.Code)
	assert.Equal(t, "/login", rec.Header().Get("Location"))
}

func TestIndex_ShellWithCookie(t *testing.T) {
	h := newHandler(t, fakeInfo{enabled: true})
	rec := do(t, h, http.MethodGet, "/", &http.Cookie{Name: "baby_terminal_session", Value: "tok"})
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	assert.Contains(t, body, `href="#/"`)
	assert.Contains(t, body, `href="#/day"`)
	assert.Contains(t, body, `href="#/card"`)
	assert.Contains(t, body, `href="#/settings"`)
	assert.Contains(t, body, "data-nav-link")
	assert.Contains(t, body, "safe-area-inset-bottom")
	assert.Contains(t, body, "window.BABY_I18N")
	assert.Contains(t, body, "fouc-lock")
	assert.Regexp(t, `window\.BABY_VERSION = "[a-f0-9]{12}";`, body, "settings shows a build identifier")
}

func TestStatic_VersionedCacheForever(t *testing.T) {
	h := newHandler(t, fakeInfo{enabled: true})
	rec := do(t, h, http.MethodGet, "/login")
	version := assetVersionOf(t, rec.Body.String())

	rec = do(t, h, http.MethodGet, "/static/v"+version+"/css/styles.css")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"))
	assert.Contains(t, rec.Body.String(), "--color-feed", "terminal accents are compiled in")

	// The unversioned alias serves the same bytes without cache-forever.
	rec = do(t, h, http.MethodGet, "/static/css/styles.css")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotEqual(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"))
}

func TestSwJS_NetworkOnlyWithPushHandlers(t *testing.T) {
	h := newHandler(t, fakeInfo{enabled: true})
	rec := do(t, h, http.MethodGet, "/sw.js")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
	body := rec.Body.String()
	assert.Contains(t, body, "fetch(e.request)")
	assert.NotContains(t, body, "caches.")
	// Push (spec rev 5): handlers exist, but the worker still caches nothing.
	assert.Contains(t, body, "addEventListener('push'")
	assert.Contains(t, body, "notificationclick")
}

func TestManifest_OwnNameAndPortrait(t *testing.T) {
	h := newHandler(t, fakeInfo{enabled: true})
	rec := do(t, h, http.MethodGet, "/static/manifest.webmanifest")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/manifest+json", rec.Header().Get("Content-Type"))

	var m struct {
		Name        string `json:"name"`
		ShortName   string `json:"short_name"`
		Orientation string `json:"orientation"`
		StartURL    string `json:"start_url"`
		Icons       []struct {
			Src  string `json:"src"`
			Size string `json:"sizes"`
		} `json:"icons"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &m))
	assert.Equal(t, "Малыш", m.Name)
	assert.Equal(t, "Малыш", m.ShortName)
	assert.Equal(t, "portrait-primary", m.Orientation)
	assert.Equal(t, "/", m.StartURL)
	require.Len(t, m.Icons, 4)
	for _, icon := range m.Icons {
		assert.Contains(t, icon.Src, "/static/v", "icon URLs are content-versioned")
	}
}

func TestSetLang_CookieAndSafeRedirect(t *testing.T) {
	h := newHandler(t, fakeInfo{enabled: true})

	rec := do(t, h, http.MethodGet, "/set-lang?lang=be&next=/login")
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, "/login", rec.Header().Get("Location"))
	var langCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "baby_terminal_lang" {
			langCookie = c
		}
	}
	require.NotNil(t, langCookie)
	assert.Equal(t, "be", langCookie.Value)
	assert.Empty(t, langCookie.Domain)

	// Open redirect guard: off-site targets fall back to /.
	rec = do(t, h, http.MethodGet, "/set-lang?lang=en&next=https://evil.example")
	assert.Equal(t, "/", rec.Header().Get("Location"))
	rec = do(t, h, http.MethodGet, "/set-lang?lang=en&next=//evil.example")
	assert.Equal(t, "/", rec.Header().Get("Location"))
}

func TestLocaleJSON_ServedFromSharedCatalog(t *testing.T) {
	h := newHandler(t, fakeInfo{enabled: true})
	rec := do(t, h, http.MethodGet, "/static/i18n/en.json")
	require.Equal(t, http.StatusOK, rec.Code)
	var strings map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &strings))
	assert.Equal(t, "Baby", strings["app_name"])
	assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))

	rec = do(t, h, http.MethodGet, "/static/i18n/xx.json")
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestUnknownPath_404(t *testing.T) {
	h := newHandler(t, fakeInfo{enabled: true})
	rec := do(t, h, http.MethodGet, "/nope")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.False(t, strings.Contains(rec.Body.String(), "<html"), "no shell leak on unknown paths")
}
