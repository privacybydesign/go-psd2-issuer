package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSessionIsEncryptedWithItsId(t *testing.T) {
	session := NewSession(time.Now())
	session.UserId = "enablenow-user"
	data, err := sealSession(session)
	require.NoError(t, err)
	require.NotContains(t, string(data), "enablenow-user")

	opened, err := openSession(session.Id, data)
	require.NoError(t, err)
	require.Equal(t, session.UserId, opened.UserId)

	// another id cannot open it, and neither can a changed text
	_, err = openSession(NewSession(time.Now()).Id, data)
	require.ErrorIs(t, err, errSessionCorrupt)
	data[len(data)-1] ^= 1
	_, err = openSession(session.Id, data)
	require.ErrorIs(t, err, errSessionCorrupt)
	_, err = openSession(session.Id, nil)
	require.ErrorIs(t, err, errSessionCorrupt)

	// the same session never encrypts to the same text
	a, err := sealSession(session)
	require.NoError(t, err)
	b, err := sealSession(session)
	require.NoError(t, err)
	require.NotEqual(t, a, b)
}

func TestSecurityHeaders(t *testing.T) {
	env := newTestEnv(t)

	for _, path := range []string{"/", "/api/health", "/api/session/status"} {
		resp, err := env.client.Get(env.server.URL + path)
		require.NoError(t, err)
		_ = resp.Body.Close()
		h := resp.Header
		csp := h.Get("Content-Security-Policy")
		require.Contains(t, csp, "default-src 'none'", path)
		require.Contains(t, csp, "script-src 'self';", path)
		require.Contains(t, csp, "frame-ancestors 'none'", path)
		// the Yivi server the popup talks to, and nothing else
		require.Contains(t, csp, "connect-src 'self' http://irma.example;", path)
		require.Equal(t, "nosniff", h.Get("X-Content-Type-Options"), path)
		require.Equal(t, "DENY", h.Get("X-Frame-Options"), path)
		require.Equal(t, "no-referrer", h.Get("Referrer-Policy"), path)
		// not over plain http
		require.Empty(t, h.Get("Strict-Transport-Security"), path)
		if strings.HasPrefix(path, "/api/") {
			require.Equal(t, "no-store", h.Get("Cache-Control"), path)
		}
	}
}

func TestHstsAndHostCookieOverHttps(t *testing.T) {
	state := &ServerState{secureCookies: true}
	recorder := httptest.NewRecorder()
	securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSessionCookie(state, w, "abc")
	}), state).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

	require.Contains(t, recorder.Header().Get("Strict-Transport-Security"), "max-age=")
	cookie := recorder.Result().Cookies()[0]
	require.Equal(t, "__Host-psd2_issuer_session", cookie.Name)
	require.True(t, cookie.Secure)
	require.True(t, cookie.HttpOnly)
	require.Equal(t, "/", cookie.Path)
	require.Empty(t, cookie.Domain)
	require.Equal(t, http.SameSiteStrictMode, cookie.SameSite)

	// the cookie without the prefix is not accepted over https
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "planted"})
	require.Empty(t, sessionIdFromCookie(state, request))
}

func TestRequestsFromOtherSitesAreRefused(t *testing.T) {
	env := newTestEnv(t)
	env.start(t)

	post := func(headers map[string]string) int {
		req, err := http.NewRequest(http.MethodPost, env.server.URL+"/api/session/finish", strings.NewReader("{}"))
		require.NoError(t, err)
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		resp, err := env.client.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// what a browser sends for a form or script on another site
	require.Equal(t, http.StatusForbidden, post(map[string]string{"Sec-Fetch-Site": "cross-site"}))
	require.Equal(t, http.StatusForbidden, post(map[string]string{"Origin": "https://evil.example"}))
	// the session is untouched
	require.Equal(t, StatusAwaitingConsent, env.session(t).Status)
	// our own page
	require.NotEqual(t, http.StatusForbidden, post(map[string]string{"Sec-Fetch-Site": "same-origin"}))
}

func TestOnlySafeLogoUrlsAreShown(t *testing.T) {
	require.Equal(t, "https://api.example/logo.svg", safeLogoURL("https://api.example/logo.svg"))
	require.Equal(t, "data:image/svg+xml,x", safeLogoURL("data:image/svg+xml,x"))
	require.Empty(t, safeLogoURL("http://api.example/logo.svg"))
	require.Empty(t, safeLogoURL("javascript:alert(1)"))
	require.Empty(t, safeLogoURL("data:text/html,x"))
}

func TestPlainHttpIsForLocalhostOnly(t *testing.T) {
	require.True(t, isLocalURL("http://localhost:8080"))
	require.True(t, isLocalURL("http://127.0.0.1:8080"))
	require.False(t, isLocalURL("http://issuer.example"))
	require.False(t, isLocalURL("http://localhost.evil.example"))
}
