package db

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/thomiceli/opengist/internal/config"
)

func TestValidateGistPushRemoteURL(t *testing.T) {
	valid := []string{
		"https://example.com/me/snippet.git",
		"http://user:pass@example.com/me/snippet.git",
		"ssh://git@example.com/me/snippet.git",
		"git@example.com:me/snippet.git",
		"file:///tmp/snippet.git",
	}
	for _, raw := range valid {
		require.NoError(t, ValidateGistPushRemoteURL(raw), raw)
	}

	invalid := []string{
		"",
		"   ",
		"example.com/me/snippet.git",
		"javascript:alert(1)",
		"https://example.com/a\nb",
	}
	for _, raw := range invalid {
		require.Error(t, ValidateGistPushRemoteURL(raw), raw)
	}
}

func TestMaskGistPushRemoteURL(t *testing.T) {
	masked := MaskGistPushRemoteURL("https://token:secret@example.com/me/snippet.git")
	require.Equal(t, "https://token:***@example.com/me/snippet.git", masked)
	require.Equal(t, "https://token@example.com/me/snippet.git", MaskGistPushRemoteURL("https://token@example.com/me/snippet.git"))
	require.Equal(t, "git:***@example.com:me/snippet.git", MaskGistPushRemoteURL("git:secret@example.com:me/snippet.git"))
	require.Equal(t, "git@example.com:me/snippet.git", MaskGistPushRemoteURL("git@example.com:me/snippet.git"))
}

func TestGistPushQueueLifecycle(t *testing.T) {
	setupPushDBTest(t)
	gist := createPushTestGist(t)

	require.NoError(t, SaveGistPushTarget(gist.ID, "file:///tmp/remote.git"))
	target, err := GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.NotNil(t, target)
	require.Equal(t, GistPushStatusPending, target.Status)

	jobs, err := DueGistPushJobs(10)
	require.NoError(t, err)
	require.Len(t, jobs, 1)

	claimedTarget, claimedJob, err := ClaimDueGistPushJob(gist.ID)
	require.NoError(t, err)
	require.Equal(t, "file:///tmp/remote.git", claimedTarget.RemoteURL)
	require.Equal(t, GistPushStatusSyncing, claimedJob.Status)

	require.NoError(t, MarkGistPushFailed(gist.ID, io.EOF))
	target, err = GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Equal(t, GistPushStatusFailed, target.Status)
	require.Equal(t, "EOF", target.LastError)

	require.NoError(t, EnqueueGistPush(gist.ID))
	target, err = GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Equal(t, GistPushStatusPending, target.Status)

	_, _, err = ClaimDueGistPushJob(gist.ID)
	require.NoError(t, err)
	require.NoError(t, DeleteGistPushTarget(gist.ID))
	var rawTarget GistPushTarget
	require.NoError(t, db.Where("gist_id = ?", gist.ID).First(&rawTarget).Error)
	require.True(t, rawTarget.PendingDelete)
	deletedTarget, err := GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Nil(t, deletedTarget)
	require.NoError(t, MarkGistPushSucceeded(gist.ID))

	target, err = GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Nil(t, target)
	jobs, err = DueGistPushJobs(10)
	require.NoError(t, err)
	require.Empty(t, jobs)
}

func setupPushDBTest(t *testing.T) {
	t.Helper()
	t.Setenv("OPENGIST_SKIP_GIT_HOOKS", "1")
	require.NoError(t, config.InitConfig("", io.Discard))
	config.C.OpengistHome = t.TempDir()
	config.C.DBUri = ":memory:"
	require.NoError(t, Setup(config.C.DBUri))
	t.Cleanup(func() { require.NoError(t, Close()) })
}

func createPushTestGist(t *testing.T) *Gist {
	t.Helper()
	user := &User{Username: "thomas", Email: "thomas@example.com", Password: "password"}
	require.NoError(t, user.Create())
	gist := &Gist{Uuid: "gist1", Title: "test", UserID: user.ID, User: *user}
	require.NoError(t, gist.Create())
	return gist
}
