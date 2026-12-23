package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"psd2-issuer/credentials"
	"psd2-issuer/enablenow"
	"psd2-issuer/logging"
	rate "psd2-issuer/rate_limiter"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/mux"
)

// maxRequestBodyBytes caps the number of bytes read from any request body.
// The JSON payloads we accept are tiny (a consent id and state, or a list of
// credential keys), so 4 KiB is a generous ceiling.
const maxRequestBodyBytes = 4096

// sessionCookieName holds the session id. The cookie is HttpOnly and
// SameSite=Strict: no request another site starts carries it. That includes
// the page load when enablenow redirects back to /callback, which does not
// need it; the API calls that page then makes are our own and do carry it.
// Over HTTPS the name gets the __Host- prefix, so the browser only accepts
// it from this exact host, with Secure and Path=/.
const sessionCookieName = "psd2_issuer_session"

func (state *ServerState) sessionCookieName() string {
	if state.secureCookies {
		return "__Host-" + sessionCookieName
	}
	return sessionCookieName
}

// setSessionCookie sets the session cookie, or clears it for an empty value.
func setSessionCookie(state *ServerState, w http.ResponseWriter, value string) {
	maxAge := int(SessionTTL.Seconds())
	if value == "" {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name:     state.sessionCookieName(),
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   state.secureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}

const ErrorRateLimit = "error:ratelimit"
const ErrorInternal = "error:internal"
const ErrorBadRequest = "error:bad-request"
const ErrorSessionNotFound = "error:session-not-found"
const ErrorInvalidState = "error:invalid-state"
const ErrorNotReady = "error:not-ready"
const ErrorNotInspectable = "error:not-inspectable"
const ErrorTooManyBanks = "error:too-many-banks"
const ErrorNoConsent = "error:no-consent"

type ServerConfig struct {
	Host           string `json:"host"`
	Port           int    `json:"port"`
	UseTls         bool   `json:"use_tls,omitempty"`
	TlsPrivKeyPath string `json:"tls_priv_key_path,omitempty"`
	TlsCertPath    string `json:"tls_cert_path,omitempty"`
}

type ServerState struct {
	irmaServerURL string
	// publicURL is the externally reachable base URL of this issuer; the
	// AppScreen redirects back to <publicURL>/callback.
	publicURL        string
	secureCookies    bool
	enablenow        enablenow.Client
	flow             *Flow
	sessionStorage   SessionStorage
	jwtCreator       JwtCreator
	startRateLimiter rate.RateLimiter
	// trustedProxies lists the CIDR ranges of reverse proxies we trust to
	// set the X-Real-IP header.
	trustedProxies []*net.IPNet
	// staticPath is the directory with the built frontend.
	staticPath string
	// verifier is the demo verifier, nil when it is disabled.
	verifier *Verifier
	// providers caches the banks enablenow knows, for their names and logos.
	providers providerCache
}

type SpaHandler struct {
	staticPath string
	indexPath  string
}

type Server struct {
	server *http.Server
	config ServerConfig
}

func (s *Server) ListenAndServe() error {
	if s.config.UseTls {
		return s.server.ListenAndServeTLS(s.config.TlsCertPath, s.config.TlsPrivKeyPath)
	}

	return s.server.ListenAndServe()
}

func (s *Server) Stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return s.server.Shutdown(ctx)
}

// ServeHTTP serves a file from the static dir when it exists and the SPA's
// index.html otherwise.
// https://github.com/gorilla/mux?tab=readme-ov-file#serving-single-page-applications
func (h SpaHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/callback" {
		logCallback(r)
	}
	// Join internally call path.Clean to prevent directory traversal
	path := filepath.Join(h.staticPath, r.URL.Path)
	fi, err := os.Stat(path)
	if os.IsNotExist(err) || (err == nil && fi.IsDir()) {
		http.ServeFile(w, r, filepath.Join(h.staticPath, h.indexPath))
		return
	}

	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	http.FileServer(http.Dir(h.staticPath)).ServeHTTP(w, r)
}

// logCallback logs which query parameters the AppScreen redirected back with
// (names only, the values are identifiers), to debug the redirect.
func logCallback(r *http.Request) {
	names := slices.Sorted(maps.Keys(r.URL.Query()))
	slog.Info("redirected back from AppScreen", "params", names)
}

func NewServer(state *ServerState, config ServerConfig) (*Server, error) {
	router := mux.NewRouter()

	router.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJson(w, http.StatusOK, map[string]bool{"ok": true})
	})

	// the credential and attribute definitions with their translations, so
	// the frontend doesn't keep its own copy
	router.HandleFunc("/api/definitions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(credentials.DefinitionsJSON)
	}).Methods(http.MethodGet)

	router.HandleFunc("/api/session/start", func(w http.ResponseWriter, r *http.Request) {
		handleStart(state, w, r)
	}).Methods(http.MethodPost)
	router.HandleFunc("/api/session/consent", func(w http.ResponseWriter, r *http.Request) {
		handleConsent(state, w, r)
	}).Methods(http.MethodPost)
	router.HandleFunc("/api/session/add-bank", func(w http.ResponseWriter, r *http.Request) {
		handleAddBank(state, w, r)
	}).Methods(http.MethodPost)
	router.HandleFunc("/api/session/remove-bank", func(w http.ResponseWriter, r *http.Request) {
		handleRemoveBank(state, w, r)
	}).Methods(http.MethodPost)
	router.HandleFunc("/api/session/finish", func(w http.ResponseWriter, r *http.Request) {
		handleFinish(state, w, r)
	}).Methods(http.MethodPost)
	router.HandleFunc("/api/session/status", func(w http.ResponseWriter, r *http.Request) {
		handleStatus(state, w, r)
	}).Methods(http.MethodGet)
	router.HandleFunc("/api/session/transactions", func(w http.ResponseWriter, r *http.Request) {
		handleTransactions(state, w, r)
	}).Methods(http.MethodGet)
	router.HandleFunc("/api/session/issue", func(w http.ResponseWriter, r *http.Request) {
		handleIssue(state, w, r)
	}).Methods(http.MethodPost)
	router.HandleFunc("/api/session", func(w http.ResponseWriter, r *http.Request) {
		handleDelete(state, w, r)
	}).Methods(http.MethodDelete)

	router.HandleFunc("/api/verifier/laws", func(w http.ResponseWriter, r *http.Request) {
		handleVerifierLaws(state, w, r)
	}).Methods(http.MethodGet)
	router.HandleFunc("/api/verifier/start", func(w http.ResponseWriter, r *http.Request) {
		handleVerifierStart(state, w, r)
	}).Methods(http.MethodPost)
	router.HandleFunc("/api/verifier/result", func(w http.ResponseWriter, r *http.Request) {
		handleVerifierResult(state, w, r)
	}).Methods(http.MethodGet)

	staticPath := state.staticPath
	if staticPath == "" {
		staticPath = "../frontend/build"
	}
	router.PathPrefix("/").Handler(SpaHandler{staticPath: staticPath, indexPath: "index.html"})

	addr := fmt.Sprintf("%v:%v", config.Host, config.Port)
	// requests that change something are only accepted from our own pages:
	// a browser says where a request comes from (Sec-Fetch-Site, Origin)
	csrf := http.NewCrossOriginProtection()
	srv := &http.Server{
		Handler: securityHeaders(csrf.Handler(router), state),
		Addr:    addr,
		// a slow or oversized request cannot hold a connection
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		// fetching a year of transactions can take a while
		WriteTimeout: 60 * time.Second,
		ReadTimeout:  15 * time.Second,
	}

	return &Server{
		server: srv,
		config: config,
	}, nil
}

// -----------------------------------------------------------------------------------

type StartResponse struct {
	// Url is the enablenow AppScreen URL to send the user to.
	Url string `json:"url"`
}

// handleStart creates a new session with an enablenow user and returns the
// AppScreen URL. The session id is stored in a cookie; the state travels
// through the AppScreen.
func handleStart(state *ServerState, w http.ResponseWriter, r *http.Request) {
	endpoint := r.URL.Path
	ip := getIpAddressForRequest(r, state.trustedProxies)
	logReceivedRequest(r, ip)

	allow, timeout, err := state.startRateLimiter.Allow("ip:" + ip)
	if err != nil {
		respondWithErr(w, http.StatusInternalServerError, ErrorInternal, "rate limiter failed", err, "endpoint", endpoint)
		return
	}
	if !allow {
		respondWithRateLimitErr(w, endpoint, ip, timeout)
		return
	}

	// a new start replaces any previous session of this browser
	if old := sessionIdFromCookie(state, r); old != "" {
		deleteSession(r.Context(), state, old)
	}

	session := NewSession(time.Now())
	// every bank the user connects is linked to this user, so they can be
	// categorized together; the external id is random, never personal data
	user, err := state.enablenow.CreateUser(r.Context(), rand.Text())
	if err != nil {
		respondWithErr(w, http.StatusBadGateway, ErrorEnablenow, "failed to create enablenow user", err, "endpoint", endpoint)
		return
	}
	session.UserId = user.Id
	session.ExternalUserId = user.ExternalUserId
	// from here on the user is deleted, by the flow or else by the sweep
	state.flow.track(session)
	if err := state.sessionStorage.Put(session); err != nil {
		state.flow.cleanup(r.Context(), session)
		respondWithErr(w, http.StatusInternalServerError, ErrorInternal, "failed to store session", err, "endpoint", endpoint)
		return
	}

	setSessionCookie(state, w, session.Id)

	writeJson(w, http.StatusOK, StartResponse{Url: consentURL(state, session)})
}

// consentURL returns the AppScreen URL that links a bank to the session's
// enablenow user. The AppScreen forwards query parameters of the redirect URI
// back to it, so the state travels inside the redirect URI.
func consentURL(state *ServerState, session *Session) string {
	redirectURI := strings.TrimRight(state.publicURL, "/") + "/callback?" + url.Values{"state": {session.State}}.Encode()
	return state.enablenow.ConsentURL(redirectURI, url.Values{"user_id": {session.UserId}})
}

// handleAddBank returns the AppScreen URL to connect another bank.
func handleAddBank(state *ServerState, w http.ResponseWriter, r *http.Request) {
	endpoint := r.URL.Path
	ip := getIpAddressForRequest(r, state.trustedProxies)
	logReceivedRequest(r, ip)

	session, ok := sessionFromRequest(state, w, r)
	if !ok {
		return
	}
	if session.Status != StatusAwaitingConsent {
		respondWithErr(w, http.StatusConflict, ErrorInvalidState, "session is done connecting banks", nil, "endpoint", endpoint, "status", session.Status)
		return
	}
	if len(session.Consents) >= MaxBanks {
		respondWithErr(w, http.StatusConflict, ErrorTooManyBanks, "too many banks", nil, "endpoint", endpoint)
		return
	}
	writeJson(w, http.StatusOK, StartResponse{Url: consentURL(state, session)})
}

type FinishPayload struct {
	// Inspect asks to keep the classified transactions with the session, so
	// the user can see how each of them was counted.
	Inspect bool `json:"inspect,omitempty"`
}

// handleFinish ends connecting banks and starts fetching the transactions.
func handleFinish(state *ServerState, w http.ResponseWriter, r *http.Request) {
	endpoint := r.URL.Path
	ip := getIpAddressForRequest(r, state.trustedProxies)
	logReceivedRequest(r, ip)

	var body FinishPayload
	if !readJson(w, r, &body) {
		return
	}

	session, ok := sessionFromRequest(state, w, r)
	if !ok {
		return
	}
	// finishing twice (e.g. a double click) is fine
	if session.Status != StatusAwaitingConsent {
		writeJson(w, http.StatusOK, statusResponse(r.Context(), state, session))
		return
	}
	if len(session.Consents) == 0 {
		respondWithErr(w, http.StatusConflict, ErrorNoConsent, "no bank connected", nil, "endpoint", endpoint)
		return
	}

	session.Inspect = body.Inspect
	session.setStatus(StatusAwaitingTransactions, time.Now())
	if err := state.sessionStorage.Put(session); err != nil {
		respondWithErr(w, http.StatusInternalServerError, ErrorInternal, "failed to store session", err, "endpoint", endpoint)
		return
	}
	slog.Info("done connecting banks", "banks", len(session.Consents), "inspect", session.Inspect)
	writeJson(w, http.StatusOK, statusResponse(r.Context(), state, session))
}

type ConsentPayload struct {
	ConsentId string `json:"consent_id"`
	State     string `json:"state"`
}

// handleConsent adds the consent id enablenow redirected back with to the
// session, after checking the state matches the one we handed out. The user
// then connects another bank or finishes.
func handleConsent(state *ServerState, w http.ResponseWriter, r *http.Request) {
	endpoint := r.URL.Path
	ip := getIpAddressForRequest(r, state.trustedProxies)
	logReceivedRequest(r, ip)

	var body ConsentPayload
	if !readJson(w, r, &body) {
		return
	}

	session, ok := sessionFromRequest(state, w, r)
	if !ok {
		return
	}

	if body.ConsentId == "" || subtle.ConstantTimeCompare([]byte(body.State), []byte(session.State)) != 1 {
		respondWithErr(w, http.StatusBadRequest, ErrorInvalidState, "state mismatch or missing consent id", nil, "endpoint", endpoint)
		return
	}

	// the same consent may be posted twice (e.g. a page reload)
	if session.hasConsent(body.ConsentId) {
		writeJson(w, http.StatusOK, statusResponse(r.Context(), state, session))
		return
	}
	if session.Status != StatusAwaitingConsent {
		respondWithErr(w, http.StatusConflict, ErrorInvalidState, "session is done connecting banks", nil, "endpoint", endpoint)
		return
	}
	if len(session.Consents) >= MaxBanks {
		respondWithErr(w, http.StatusConflict, ErrorTooManyBanks, "too many banks", nil, "endpoint", endpoint)
		return
	}

	// the bank is shown to the user; the flow fills it in when this fails
	providerKey := ""
	if consent, err := state.enablenow.GetConsent(r.Context(), body.ConsentId); err == nil {
		providerKey = consent.ProviderKey
	} else {
		slog.Warn("failed to look up consent", "error", err, "consent", logging.MaskIdentifier(body.ConsentId))
	}

	session.Consents = append(session.Consents, SessionConsent{Id: body.ConsentId, ProviderKey: providerKey, Status: ConsentPending})
	if err := state.sessionStorage.Put(session); err != nil {
		respondWithErr(w, http.StatusInternalServerError, ErrorInternal, "failed to store session", err, "endpoint", endpoint)
		return
	}
	slog.Info("consent received", "consent", logging.MaskIdentifier(body.ConsentId))
	writeJson(w, http.StatusOK, statusResponse(r.Context(), state, session))
}

type StatusResponse struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	// Banks lists the connected banks in the order they were connected.
	Banks []BankStatus `json:"banks,omitempty"`
	// Credentials holds the computed values once the status is ready, so
	// the user can review them before adding them to Yivi.
	Credentials []credentials.Credential `json:"credentials,omitempty"`
	// Inspect is set when the user chose to inspect the transactions; once
	// the status is ready they are at GET /api/session/transactions.
	Inspect bool `json:"inspect,omitempty"`
}

// BankStatus is a connected bank as shown to the user.
type BankStatus struct {
	// Id identifies the bank within the session, for remove-bank.
	Id int `json:"id"`
	// Provider is the enablenow provider key, e.g. RABONL2U.
	Provider string `json:"provider"`
	// Name and LogoUrl are how enablenow presents the bank; empty when the
	// list of banks is not available.
	Name    string `json:"name,omitempty"`
	LogoUrl string `json:"logo_url,omitempty"`
	// Status is pending, ready or failed.
	Status string `json:"status"`
}

func statusResponse(ctx context.Context, state *ServerState, s *Session) StatusResponse {
	return StatusResponse{Status: s.Status, Error: s.Error, Credentials: s.Credentials, Inspect: s.Inspect, Banks: bankStatuses(ctx, state, s)}
}

func bankStatuses(ctx context.Context, state *ServerState, s *Session) []BankStatus {
	var banks []BankStatus
	for i, c := range s.Consents {
		// a bank that was connected again is shown once
		if c.Status == ConsentReplaced {
			continue
		}
		bank := BankStatus{Id: i, Provider: c.ProviderKey, Status: c.Status}
		if provider, ok := state.providers.get(ctx, state.enablenow, c.ProviderKey); ok {
			bank.Name = provider.Name
			bank.LogoUrl = safeLogoURL(provider.LogoUrl)
		}
		banks = append(banks, bank)
	}
	return banks
}

type RemoveBankPayload struct {
	// Bank is the id of the bank in the status response.
	Bank int `json:"bank"`
}

// handleRemoveBank withdraws the consent of one connected bank: it is deleted
// at enablenow, with its bank data, and leaves the session.
func handleRemoveBank(state *ServerState, w http.ResponseWriter, r *http.Request) {
	endpoint := r.URL.Path
	ip := getIpAddressForRequest(r, state.trustedProxies)
	logReceivedRequest(r, ip)

	var body RemoveBankPayload
	if !readJson(w, r, &body) {
		return
	}
	session, ok := sessionFromRequest(state, w, r)
	if !ok {
		return
	}
	if session.Status != StatusAwaitingConsent {
		respondWithErr(w, http.StatusConflict, ErrorInvalidState, "session is done connecting banks", nil, "endpoint", endpoint, "status", session.Status)
		return
	}
	if body.Bank < 0 || body.Bank >= len(session.Consents) {
		respondWithErr(w, http.StatusBadRequest, ErrorBadRequest, "unknown bank", nil, "endpoint", endpoint)
		return
	}

	consent := session.Consents[body.Bank]
	if err := state.enablenow.DeleteConsent(r.Context(), consent.Id); err != nil && !enablenow.IsNotFound(err) {
		respondWithErr(w, http.StatusBadGateway, ErrorEnablenow, "failed to delete consent", err, "endpoint", endpoint)
		return
	}
	session.Consents = slices.Delete(session.Consents, body.Bank, body.Bank+1)
	if err := state.sessionStorage.Put(session); err != nil {
		respondWithErr(w, http.StatusInternalServerError, ErrorInternal, "failed to store session", err, "endpoint", endpoint)
		return
	}
	slog.Info("consent withdrawn", "consent", logging.MaskIdentifier(consent.Id), "provider", consent.ProviderKey)
	writeJson(w, http.StatusOK, statusResponse(r.Context(), state, session))
}

// handleStatus advances the session as far as possible and reports where it is.
func handleStatus(state *ServerState, w http.ResponseWriter, r *http.Request) {
	endpoint := r.URL.Path
	id := sessionIdFromCookie(state, r)
	if id == "" {
		respondWithErr(w, http.StatusNotFound, ErrorSessionNotFound, "no session cookie", nil, "endpoint", endpoint)
		return
	}

	session, err := state.flow.Advance(r.Context(), state.sessionStorage, id)
	if errors.Is(err, ErrSessionNotFound) {
		respondWithErr(w, http.StatusNotFound, ErrorSessionNotFound, "session not found", nil, "endpoint", endpoint)
		return
	}
	if err != nil {
		respondWithErr(w, http.StatusInternalServerError, ErrorInternal, "failed to advance session", err, "endpoint", endpoint)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJson(w, http.StatusOK, statusResponse(r.Context(), state, session))
}

type TransactionsResponse struct {
	// Transactions lists every transaction of the analysed period, newest
	// first, with its E1 category and how it was counted.
	Transactions []credentials.Classified `json:"transactions"`
	// Banks holds the names and logos of the banks the transactions are at.
	Banks []BankStatus `json:"banks,omitempty"`
}

// handleTransactions returns the classified transactions of a session whose
// user chose to inspect them.
func handleTransactions(state *ServerState, w http.ResponseWriter, r *http.Request) {
	endpoint := r.URL.Path
	session, ok := sessionFromRequest(state, w, r)
	if !ok {
		return
	}
	if !session.Inspect {
		respondWithErr(w, http.StatusNotFound, ErrorNotInspectable, "transactions were not kept for this session", nil, "endpoint", endpoint)
		return
	}
	if session.Status != StatusReady {
		respondWithErr(w, http.StatusConflict, ErrorNotReady, "session is not ready", nil, "endpoint", endpoint, "status", session.Status)
		return
	}
	transactions := session.Transactions
	if transactions == nil {
		transactions = []credentials.Classified{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJson(w, http.StatusOK, TransactionsResponse{Transactions: transactions, Banks: bankStatuses(r.Context(), state, session)})
}

type IssuePayload struct {
	// Credentials lists the credential keys the user chose to add.
	Credentials []string `json:"credentials"`
}

type IssueResponse struct {
	Jwt           string `json:"jwt"`
	IrmaServerURL string `json:"irma_server_url"`
}

// handleIssue returns a signed issuance request for the selected credentials.
func handleIssue(state *ServerState, w http.ResponseWriter, r *http.Request) {
	endpoint := r.URL.Path
	ip := getIpAddressForRequest(r, state.trustedProxies)
	logReceivedRequest(r, ip)

	var body IssuePayload
	if !readJson(w, r, &body) {
		return
	}

	session, ok := sessionFromRequest(state, w, r)
	if !ok {
		return
	}

	if session.Status != StatusReady {
		respondWithErr(w, http.StatusConflict, ErrorNotReady, "session is not ready for issuance", nil, "endpoint", endpoint, "status", session.Status)
		return
	}

	var selected []credentials.Credential
	for _, cred := range session.Credentials {
		if slices.Contains(body.Credentials, cred.Key) {
			selected = append(selected, cred)
		}
	}
	if len(selected) == 0 {
		respondWithErr(w, http.StatusBadRequest, ErrorBadRequest, "no known credentials selected", nil, "endpoint", endpoint)
		return
	}

	jwt, err := state.jwtCreator.CreateJwt(selected)
	if err != nil {
		respondWithErr(w, http.StatusInternalServerError, ErrorInternal, "failed to create JWT", err, "endpoint", endpoint)
		return
	}

	slog.Info("issuing credentials", "credentials", body.Credentials)
	writeJson(w, http.StatusOK, IssueResponse{Jwt: jwt, IrmaServerURL: state.irmaServerURL})
}

// handleDelete forgets the session and deletes its enablenow user.
func handleDelete(state *ServerState, w http.ResponseWriter, r *http.Request) {
	if id := sessionIdFromCookie(state, r); id != "" {
		deleteSession(r.Context(), state, id)
	}
	setSessionCookie(state, w, "")
	w.WriteHeader(http.StatusNoContent)
}

func deleteSession(ctx context.Context, state *ServerState, id string) {
	session, err := state.sessionStorage.Get(id)
	if err != nil {
		return
	}
	if session.Status != StatusReady && session.Status != StatusFailed {
		// the enablenow user is only still around while the flow is in
		// progress
		state.flow.cleanup(ctx, session)
	}
	if err := state.sessionStorage.Delete(id); err != nil {
		slog.Error("failed to delete session", "error", err)
	}
}

// -----------------------------------------------------------------------------------

func sessionIdFromCookie(state *ServerState, r *http.Request) string {
	cookie, err := r.Cookie(state.sessionCookieName())
	if err != nil {
		return ""
	}
	return cookie.Value
}

// sessionFromRequest loads the session of the request's cookie, writing an
// error response and returning false when there is none.
func sessionFromRequest(state *ServerState, w http.ResponseWriter, r *http.Request) (*Session, bool) {
	endpoint := r.URL.Path
	id := sessionIdFromCookie(state, r)
	if id == "" {
		respondWithErr(w, http.StatusNotFound, ErrorSessionNotFound, "no session cookie", nil, "endpoint", endpoint)
		return nil, false
	}
	session, err := state.sessionStorage.Get(id)
	if errors.Is(err, ErrSessionNotFound) {
		respondWithErr(w, http.StatusNotFound, ErrorSessionNotFound, "session not found", nil, "endpoint", endpoint)
		return nil, false
	}
	if err != nil {
		respondWithErr(w, http.StatusInternalServerError, ErrorInternal, "failed to load session", err, "endpoint", endpoint)
		return nil, false
	}
	return session, true
}

// readJson decodes a size limited JSON body, writing an error response and
// returning false when that fails.
func readJson(w http.ResponseWriter, r *http.Request, out any) bool {
	defer closeRequestBody(r)
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	content, err := io.ReadAll(r.Body)
	if err != nil {
		respondWithErr(w, http.StatusBadRequest, ErrorBadRequest, "failed to read request body", err, "endpoint", r.URL.Path)
		return false
	}
	if err := json.Unmarshal(content, out); err != nil {
		respondWithErr(w, http.StatusBadRequest, ErrorBadRequest, "failed to parse request body", err, "endpoint", r.URL.Path)
		return false
	}
	return true
}

func writeJson(w http.ResponseWriter, code int, body any) {
	payload, err := json.Marshal(body)
	if err != nil {
		respondWithErr(w, http.StatusInternalServerError, ErrorInternal, "failed to marshal response", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if _, err := w.Write(payload); err != nil {
		slog.Error("failed to write body to http response", "error", err)
	}
}

// logReceivedRequest logs an incoming request with enough context
// (method, endpoint, client ip) to be useful for request tracing
func logReceivedRequest(r *http.Request, ip string) {
	slog.Info("received request",
		"method", r.Method,
		"endpoint", r.URL.Path,
		"ip", ip)
}

// getIpAddressForRequest resolves the client IP used for rate limiting.
//
// The X-Real-IP header is client-controlled, so it is only trusted when the
// request's direct peer (RemoteAddr) is one of the configured trusted
// proxies. In every other case the peer address is used.
func getIpAddressForRequest(r *http.Request, trustedProxies []*net.IPNet) string {
	remoteIP, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		remoteIP = r.RemoteAddr
	}

	if isTrustedProxy(remoteIP, trustedProxies) {
		if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
			return realIP
		}
	}

	return remoteIP
}

// isTrustedProxy reports whether ip falls within any of the trusted-proxy
// CIDR ranges.
func isTrustedProxy(ip string, trustedProxies []*net.IPNet) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, cidr := range trustedProxies {
		if cidr != nil && cidr.Contains(parsed) {
			return true
		}
	}
	return false
}

func closeRequestBody(r *http.Request) {
	if err := r.Body.Close(); err != nil {
		slog.Error("failed to close request body", "error", err)
	}
}

// respondWithRateLimitErr writes a 429 response with a Retry-After header and
// logs the relevant rate limiting context
func respondWithRateLimitErr(w http.ResponseWriter, endpoint, ip string, timeout time.Duration) {
	roundedSecs := int(math.Round(timeout.Seconds()))
	w.Header().Set("Retry-After", fmt.Sprintf("%d", roundedSecs))
	respondWithErr(w, http.StatusTooManyRequests, ErrorRateLimit, "too many requests", nil,
		"endpoint", endpoint,
		"ip", ip,
		"retry_after_seconds", roundedSecs)
}

func respondWithErr(w http.ResponseWriter, code int, responseBody string, logMsg string, e error, extras ...any) {
	args := []any{"status_code", code, "response_body", responseBody}
	if e != nil {
		args = append(args, "error", e)
	}
	args = append(args, extras...)
	// client errors (4xx) are expected operational events; only server
	// errors (5xx) should count towards the error-rate signal
	if code >= 500 {
		slog.Error(logMsg, args...)
	} else {
		slog.Warn(logMsg, args...)
	}
	w.WriteHeader(code)
	if _, err := w.Write([]byte(responseBody)); err != nil {
		slog.Error("failed to write body to http response", "error", err)
	}
}
