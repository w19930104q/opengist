package gist_test

import (
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/thomiceli/opengist/internal/db"
	"github.com/thomiceli/opengist/internal/index"
	webtest "github.com/thomiceli/opengist/internal/web/test"
	"gorm.io/gorm"
)

// TestDeleteExpiredGistsRemovesRepositoryData verifies the expiration cleanup
// deletes the database row and the on-disk bare Git repository through the
// Gist delete hook, while leaving a live gist's repository untouched.
func TestDeleteExpiredGistsRemovesRepositoryData(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)

	expiredRepoPath, expired, _, _ := s.CreateGist(t, "0")
	liveRepoPath, live, _, _ := s.CreateGist(t, "0")

	require.DirExists(t, expiredRepoPath)
	require.DirExists(t, liveRepoPath)

	expired.ExpiresAt = time.Now().Add(-time.Minute).Unix()
	require.NoError(t, expired.UpdateNoTimestamps())

	deleted, err := db.DeleteExpiredGists()
	require.NoError(t, err)
	require.Len(t, deleted, 1)
	require.Equal(t, expired.ID, deleted[0].ID)

	_, err = db.GetGistByID(strconv.FormatUint(uint64(expired.ID), 10))
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	_, err = os.Stat(expiredRepoPath)
	require.ErrorIs(t, err, os.ErrNotExist, "expired gist repository directory should be removed")

	_, err = db.GetGistByID(strconv.FormatUint(uint64(live.ID), 10))
	require.NoError(t, err)
	require.DirExists(t, liveRepoPath)
}

// TestExpiredGistHiddenFromSearchPage ensures a stale search-index hit cannot
// render an expired gist: the database fetch applies the same not-expired
// scope used by listings.
func TestExpiredGistHiddenFromSearchPage(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)

	s.Register(t, "thomas")
	s.Login(t, "thomas")

	resp := s.Request(t, "POST", "/", url.Values{
		"title":   {"UniqueExpiringSearchTitle"},
		"name":    {"search.txt"},
		"content": {"unique expiration search token zxqw"},
		"topics":  {"unique-expiring-topic"},
		"private": {"0"},
	}, 302)

	parts := splitLocationParts(t, resp.Header.Get("Location"))
	require.Len(t, parts, 2)
	gist, err := db.GetGist(parts[0], parts[1])
	require.NoError(t, err)

	// Wait for the asynchronous Bleve indexing so the test proves the DB-level
	// expiration filter hides an ID the index still returns.
	require.Eventually(t, func() bool {
		ids, _, _, searchErr := searchIndexForToken("unique expiration search token zxqw")
		return searchErr == nil && containsUint(ids, gist.ID)
	}, 10*time.Second, 50*time.Millisecond)

	gist.ExpiresAt = time.Now().Add(-time.Minute).Unix()
	require.NoError(t, gist.UpdateNoTimestamps())
	s.Logout()

	searchResp := s.Request(t, "GET", "/-/search?q=unique%20expiration%20search%20token%20zxqw", nil, 200)
	body := bodyString(t, searchResp)
	require.NotContains(t, body, "UniqueExpiringSearchTitle")
	require.NotContains(t, body, gist.Uuid)

	gists, ok := s.ContextData("gists")
	require.True(t, ok)
	require.Empty(t, gists)
}

func splitLocationParts(t *testing.T, location string) []string {
	t.Helper()
	trimmed := location
	for len(trimmed) > 0 && trimmed[0] == '/' {
		trimmed = trimmed[1:]
	}
	out := make([]string, 0, 2)
	current := ""
	for _, r := range trimmed {
		if r == '/' {
			if current != "" {
				out = append(out, current)
			}
			current = ""
			continue
		}
		current += string(r)
	}
	if current != "" {
		out = append(out, current)
	}
	return out
}

func containsUint(values []uint, wanted uint) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func searchIndexForToken(query string) ([]uint, uint64, map[string]int, error) {
	return index.SearchGists(index.SearchGistMetadata{Default: query}, 0, 1)
}
