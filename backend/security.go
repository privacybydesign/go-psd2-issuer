package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// originOf returns the origin (scheme://host[:port]) of a URL, or "" when
// it has none.
func originOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// contentSecurityPolicy allows only what the frontend needs: its own script,
// styles and fonts, the bank logos enablenow links to, and connections to
// this backend and the Yivi servers the popup talks to.
func contentSecurityPolicy(connectOrigins []string) string {
	connect := []string{"'self'"}
	for _, origin := range connectOrigins {
		if origin != "" && !strings.Contains(strings.Join(connect, " "), origin) {
			connect = append(connect, origin)
		}
	}
	return strings.Join([]string{
		"default-src 'none'",
		"script-src 'self'",
		// React and the Yivi popup set inline styles
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: https:",
		"font-src 'self'",
		"connect-src " + strings.Join(connect, " "),
		"frame-ancestors 'none'",
		"base-uri 'none'",
		"form-action 'self'",
		"object-src 'none'",
	}, "; ")
}

// securityHeaders sets the response headers that protect the pages and the
// API: what may load and where it may connect to, no framing, no referrer
// (the callback URL carries the state and the consent id, which must not
// reach the hosts of the bank logos), and no caching of anything under /api
// unless the handler says otherwise.
func securityHeaders(next http.Handler, state *ServerState) http.Handler {
	connect := []string{originOf(state.irmaServerURL)}
	if state.verifier != nil {
		connect = append(connect, originOf(state.verifier.irmaServerURL))
	}
	csp := contentSecurityPolicy(connect)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if state.secureCookies {
			h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// isLocalURL reports whether a URL points at this machine, where plain HTTP
// is acceptable for development.
func isLocalURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// safeLogoURL returns a bank logo URL only when the browser can load it
// without it being anything but an image over HTTPS (or an inline image).
func safeLogoURL(logo string) string {
	if strings.HasPrefix(logo, "https://") || strings.HasPrefix(logo, "data:image/") {
		return logo
	}
	return ""
}

// -----------------------------------------------------------------------------
// Sessions at rest.
//
// The session id in the cookie is the only secret. The storage never sees
// it: a session is stored under a hash of the id and encrypted with a key
// derived from the id (AES-256-GCM). Whoever can read the storage, or a
// backup of it, can therefore neither read a session nor use what is there
// to take one over.

var errSessionCorrupt = errors.New("session could not be decrypted")

func derive(purpose, id string) [32]byte {
	return sha256.Sum256([]byte("psd2-issuer/" + purpose + "/" + id))
}

// storageKey is the name a session is stored under.
func storageKey(id string) string {
	sum := derive("session-name", id)
	return hex.EncodeToString(sum[:])
}

func sessionCipher(id string) (cipher.AEAD, error) {
	key := derive("session-key", id)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// sealSession serializes and encrypts a session for the storage.
func sealSession(session *Session) ([]byte, error) {
	plain, err := json.Marshal(session)
	if err != nil {
		return nil, err
	}
	aead, err := sessionCipher(session.Id)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	// bound to the name it is stored under, so it cannot be moved
	return aead.Seal(nonce, nonce, plain, []byte(storageKey(session.Id))), nil
}

// openSession decrypts what sealSession made, with the id from the cookie.
func openSession(id string, data []byte) (*Session, error) {
	aead, err := sessionCipher(id)
	if err != nil {
		return nil, err
	}
	if len(data) < aead.NonceSize() {
		return nil, errSessionCorrupt
	}
	plain, err := aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], []byte(storageKey(id)))
	if err != nil {
		return nil, errSessionCorrupt
	}
	var session Session
	if err := json.Unmarshal(plain, &session); err != nil {
		return nil, fmt.Errorf("%w: %v", errSessionCorrupt, err)
	}
	if session.Id != id {
		return nil, errSessionCorrupt
	}
	return &session, nil
}
