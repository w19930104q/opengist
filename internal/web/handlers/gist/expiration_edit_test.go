package gist_test

import (
	"io"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/thomiceli/opengist/internal/db"
	webtest "github.com/thomiceli/opengist/internal/web/test"
)

func bodyString(t *testing.T, resp *http.Response) string {
	t.Helper()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(body)
}

// TestGistSettingsExpirationUpdates exercises the dedicated owner-only
// expiration section on the gist settings page.
func TestGistSettingsExpirationUpdates(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)

	_, gist, username, identifier := s.CreateGist(t, "0")
	s.Login(t, "thomas")
	gistPath := "/" + username + "/" + identifier
	settingsPath := gistPath + "/settings"

	page := s.Request(t, "GET", settingsPath, nil, 200)
	htmlBody := bodyString(t, page)
	require.Contains(t, htmlBody, `name="expire"`)
	require.Contains(t, htmlBody, "/expiration")
	require.Contains(t, htmlBody, "data-expire-select")

	// A duration preset is resolved from the submission time.
	s.Request(t, "POST", gistPath+"/expiration", url.Values{
		"expire": {"1day"},
	}, 302)

	updated, err := db.GetGist(username, identifier)
	require.NoError(t, err)
	require.InDelta(t, time.Now().Add(24*time.Hour).Unix(), updated.ExpiresAt, 2)
	require.NotEqual(t, gist.ExpiresAt, updated.ExpiresAt)

	expiringPage := bodyString(t, s.Request(t, "GET", settingsPath, nil, 200))
	require.Contains(t, expiringPage, "data-expires-at=\""+strconv.FormatInt(updated.ExpiresAt, 10)+"\"")

	// "never" clears the stored expiration.
	s.Request(t, "POST", gistPath+"/expiration", url.Values{
		"expire": {"never"},
	}, 302)

	updated, err = db.GetGist(username, identifier)
	require.NoError(t, err)
	require.Zero(t, updated.ExpiresAt)

	// A custom future datetime-local value is stored as an absolute timestamp.
	custom := time.Now().Add(2 * 24 * time.Hour).Truncate(time.Second).Format("2006-01-02T15:04:05")
	s.Request(t, "POST", gistPath+"/expiration", url.Values{
		"expire":    {"custom"},
		"expire_at": {custom},
	}, 302)

	updated, err = db.GetGist(username, identifier)
	require.NoError(t, err)
	customAt, err := time.ParseInLocation("2006-01-02T15:04:05", custom, time.Local)
	require.NoError(t, err)
	require.Equal(t, customAt.Unix(), updated.ExpiresAt)

	// Invalid custom dates are rejected with a redirect/flash and leave the
	// previous valid expiration untouched.
	beforeInvalid := updated.ExpiresAt
	s.Request(t, "POST", gistPath+"/expiration", url.Values{
		"expire":    {"custom"},
		"expire_at": {time.Now().Add(-time.Hour).Format("2006-01-02T15:04:05")},
	}, 302)

	updated, err = db.GetGist(username, identifier)
	require.NoError(t, err)
	require.Equal(t, beforeInvalid, updated.ExpiresAt)

	// Another logged-in user cannot change the expiration.
	s.Logout()
	s.Register(t, "alice")
	s.Login(t, "alice")
	s.Request(t, "POST", gistPath+"/expiration", url.Values{
		"expire": {"never"},
	}, 403)

	updated, err = db.GetGist(username, identifier)
	require.NoError(t, err)
	require.Equal(t, beforeInvalid, updated.ExpiresAt)
}

// TestEditFormExpirationUpdates verifies the file editor page can set and
// clear expiration, while ordinary file-only edits that omit the field keep
// the existing value.
func TestEditFormExpirationUpdates(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)

	_, _, username, identifier := s.CreateGist(t, "0")
	editPath := "/" + username + "/" + identifier + "/edit"
	s.Login(t, "thomas")

	editPage := s.Request(t, "GET", editPath, nil, 200)
	editHTML := bodyString(t, editPage)
	require.Contains(t, editHTML, `name="expire"`)
	require.Contains(t, editHTML, "data-expire-select")

	s.Request(t, "POST", editPath, url.Values{
		"name":    {"file.txt"},
		"content": {"updated from edit form"},
		"expire":  {"1hour"},
	}, 302)

	withExpiry, err := db.GetGist(username, identifier)
	require.NoError(t, err)
	require.InDelta(t, time.Now().Add(time.Hour).Unix(), withExpiry.ExpiresAt, 2)

	// An existing deadline is echoed as an absolute custom value. A browser
	// submission that leaves the control unchanged must preserve that exact
	// timestamp rather than turning the original preset into a fresh duration.
	expectedExpireAtInput := time.Unix(withExpiry.ExpiresAt, 0).Local().Format("2006-01-02T15:04:05")
	expiringEditPage := bodyString(t, s.Request(t, "GET", editPath, nil, 200))
	require.Contains(t, expiringEditPage, `<option value="custom" selected>`)
	require.Contains(t, expiringEditPage, `value="`+expectedExpireAtInput+`"`)

	s.Request(t, "POST", editPath, url.Values{
		"name":      {"file.txt"},
		"content":   {"browser-style unchanged expiration"},
		"expire":    {"custom"},
		"expire_at": {expectedExpireAtInput},
	}, 302)

	unchangedExpiry, err := db.GetGist(username, identifier)
	require.NoError(t, err)
	require.Equal(t, withExpiry.ExpiresAt, unchangedExpiry.ExpiresAt)

	// A file-only submission from clients that do not render the expiration
	// control must not clear the expiration.
	s.Request(t, "POST", editPath, url.Values{
		"name":    {"file.txt"},
		"content": {"file-only update"},
	}, 302)

	preserved, err := db.GetGist(username, identifier)
	require.NoError(t, err)
	require.Equal(t, unchangedExpiry.ExpiresAt, preserved.ExpiresAt)

	// Explicitly choosing "never" clears it through the same editor form.
	s.Request(t, "POST", editPath, url.Values{
		"name":    {"file.txt"},
		"content": {"cleared expiration"},
		"expire":  {"never"},
	}, 302)

	cleared, err := db.GetGist(username, identifier)
	require.NoError(t, err)
	require.Zero(t, cleared.ExpiresAt)
}

// TestGistListShowsExpirationRemaining ensures list cards expose the same
// live countdown metadata as the gist detail header.
func TestGistListShowsExpirationRemaining(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)

	s.Register(t, "thomas")
	s.Login(t, "thomas")
	expiresAt := time.Now().Add(48 * time.Hour).Truncate(time.Second).Format("2006-01-02T15:04:05")
	resp := s.Request(t, "POST", "/", url.Values{
		"title":     {"List Expiring"},
		"name":      {"file.txt"},
		"content":   {"content"},
		"private":   {"0"},
		"expire":    {"custom"},
		"expire_at": {expiresAt},
	}, 302)

	parts := splitLocationParts(t, resp.Header.Get("Location"))
	require.Len(t, parts, 2)
	gist, err := db.GetGist(parts[0], parts[1])
	require.NoError(t, err)
	require.NotZero(t, gist.ExpiresAt)
	expectedAt, err := time.ParseInLocation("2006-01-02T15:04:05", expiresAt, time.Local)
	require.NoError(t, err)
	require.Equal(t, expectedAt.Unix(), gist.ExpiresAt)

	page := bodyString(t, s.Request(t, "GET", "/-/all", nil, 200))
	require.Contains(t, page, `data-expires-at="`+strconv.FormatInt(gist.ExpiresAt, 10)+`"`)
	require.Contains(t, page, "data-expires-remaining")
}
