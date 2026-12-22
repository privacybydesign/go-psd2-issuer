package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestListConsentsMarksTheOnesThatStillGiveAccess(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /connect/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok", "expires_in": 3600})
	})
	mux.HandleFunc("GET /v2/consents", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[
			{"id":"c-done","status":"UPDATED","providerKey":"INGBNL2A","dateRequested":"2026-12-01T10:00:00Z"},
			{"id":"c-timedout","status":"TIMEDOUT","providerKey":"RABONL2U"},
			{"id":"c-started","status":"INITIALIZED","providerKey":"TRIONL2U"}]}`))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	path := filepath.Join(t.TempDir(), "config.json")
	cfg, err := json.Marshal(map[string]any{"enablenow_config": map[string]string{"client_id": "id", "client_secret": "secret", "api_url": server.URL}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, cfg, 0o600))

	var out bytes.Buffer
	require.NoError(t, listConsents(path, &out))
	require.Contains(t, out.String(), "* c-done")
	require.Contains(t, out.String(), "requested 2026-12-01 10:00")
	require.Contains(t, out.String(), "  c-timedout")
	require.Contains(t, out.String(), "  c-started")
	require.Contains(t, out.String(), "3 consents, 1 that can still give access to bank data (*)")
}

func TestListConsentsFailsWithoutConfig(t *testing.T) {
	require.Error(t, listConsents(filepath.Join(t.TempDir(), "missing.json"), &bytes.Buffer{}))

	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte("not json"), 0o600))
	require.Error(t, listConsents(path, &bytes.Buffer{}))
}
