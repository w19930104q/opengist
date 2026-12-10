package v1_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/thomiceli/opengist/internal/db"
	"github.com/thomiceli/opengist/internal/web/handlers/api/v1/types"
)

// TestUpdateGist_Expiration verifies PATCH /api/gists/:uuid can change, clear
// and preserve expiration with the same rules as the web forms.
func TestUpdateGist_Expiration(t *testing.T) {
	s, tok := setupCreateGist(t)
	id := createSeedGist(t, s, tok)

	// A preset is resolved from the PATCH time and returned as RFC3339.
	_, raw := s.APIRequest(t, "PATCH", "/api/gists/"+id, tok,
		`{"expire":"1day"}`, 200)
	var updated types.Gist
	require.NoError(t, json.Unmarshal(raw, &updated), string(raw))
	require.NotNil(t, updated.ExpiresAt)
	require.InDelta(t, time.Now().Add(24*time.Hour).Unix(), updated.ExpiresAt.Unix(), 5)

	stored, err := db.GetGistByUUID(id)
	require.NoError(t, err)
	require.InDelta(t, time.Now().Add(24*time.Hour).Unix(), stored.ExpiresAt, 5)

	// PATCHing another field without expiration leaves the timestamp alone.
	_, raw = s.APIRequest(t, "PATCH", "/api/gists/"+id, tok,
		`{"title":"expiration-preserved"}`, 200)
	require.NoError(t, json.Unmarshal(raw, &updated))
	require.NotNil(t, updated.ExpiresAt)

	preserved, err := db.GetGistByUUID(id)
	require.NoError(t, err)
	require.Equal(t, stored.ExpiresAt, preserved.ExpiresAt)

	// "never" clears the expiration and serializes as JSON null.
	_, raw = s.APIRequest(t, "PATCH", "/api/gists/"+id, tok,
		`{"expire":"never"}`, 200)
	require.NoError(t, json.Unmarshal(raw, &updated))
	require.Nil(t, updated.ExpiresAt)

	cleared, err := db.GetGistByUUID(id)
	require.NoError(t, err)
	require.Zero(t, cleared.ExpiresAt)

	// An absolute RFC3339 date sets a custom expiration.
	custom := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)
	_, raw = s.APIRequest(t, "PATCH", "/api/gists/"+id, tok,
		`{"expires_at":"`+custom+`"}`, 200)
	require.NoError(t, json.Unmarshal(raw, &updated))
	require.NotNil(t, updated.ExpiresAt)
	require.Equal(t, custom, updated.ExpiresAt.UTC().Format(time.RFC3339))

	customStored, err := db.GetGistByUUID(id)
	require.NoError(t, err)
	customAt, err := time.Parse(time.RFC3339, custom)
	require.NoError(t, err)
	require.Equal(t, customAt.Unix(), customStored.ExpiresAt)

	// Validation rejects unknown presets and past custom dates.
	s.APIRequest(t, "PATCH", "/api/gists/"+id, tok,
		`{"expire":"2days"}`, 422)
	s.APIRequest(t, "PATCH", "/api/gists/"+id, tok,
		`{"expires_at":"2000-01-01T00:00:00Z"}`, 422)

	afterInvalid, err := db.GetGistByUUID(id)
	require.NoError(t, err)
	require.Equal(t, customStored.ExpiresAt, afterInvalid.ExpiresAt)
}
