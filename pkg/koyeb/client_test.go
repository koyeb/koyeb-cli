package koyeb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDebugTransportHidesTheOrganizationToken(t *testing.T) {
	// With an organization set in the config, every command first calls
	// /v1/organizations/{id}/switch, whose response body carries the token
	// used for the rest of the session. --debug must not print it (#116).
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/organizations/org-id/switch", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		writeChecked(w, `{"token":{"id":"the-org-token","user_id":"user-id","organization_id":"org-id","expires_at":"2030-01-01T00:00:00Z"}}`)
	}))
	t.Cleanup(server.Close)

	oldURL := apiurl
	apiurl = server.URL
	t.Cleanup(func() { apiurl = oldURL })

	oldLevel := log.GetLevel()
	log.SetLevel(log.DebugLevel)
	t.Cleanup(func() { log.SetLevel(oldLevel) })
	read := captureLog(t)

	apiClient, err := getApiClient()
	require.NoError(t, err)

	token, err := GetOrganizationToken(apiClient.OrganizationApi, context.Background(), "org-id")
	require.NoError(t, err)
	assert.Equal(t, "the-org-token", token, "redaction must only affect the log, not the response")

	dump := read()
	assert.NotContains(t, dump, "the-org-token", "the token must be redacted by default")
	assert.Contains(t, dump, "<HIDDEN, add --debug-full to show the token>")
	assert.Contains(t, dump, "org-id", "non-secret fields stay visible")

	debugFull = true
	t.Cleanup(func() { debugFull = false })

	_, err = GetOrganizationToken(apiClient.OrganizationApi, context.Background(), "org-id")
	require.NoError(t, err)
	assert.Contains(t, read(), "the-org-token", "--debug-full must show the token")
}

func TestRedactResponseDump(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"compact": {
			`{"token":{"id":"secret","user_id":"u"}}`,
			`{"token":{"id":"<HIDDEN, add --debug-full to show the token>","user_id":"u"}}`,
		},
		"id after other fields, indented": {
			"{\n  \"token\": {\n    \"user_id\": \"u\",\n    \"id\": \"secret\"\n  }\n}",
			"{\n  \"token\": {\n    \"user_id\": \"u\",\n    \"id\": \"<HIDDEN, add --debug-full to show the token>\"\n  }\n}",
		},
		"other ids are left alone": {
			`{"app":{"id":"app-id","name":"token"}}`,
			`{"app":{"id":"app-id","name":"token"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, redactResponseDump(tc.in))
		})
	}
}
