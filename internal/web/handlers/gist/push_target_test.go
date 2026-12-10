package gist_test

import (
	"io"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/thomiceli/opengist/internal/actions"
	"github.com/thomiceli/opengist/internal/db"
	"github.com/thomiceli/opengist/internal/push"
	webtest "github.com/thomiceli/opengist/internal/web/test"
)

func TestGistPushTargetLifecycle(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)
	push.RegisterEnqueuer()

	_, gist, username, identifier := s.CreateGist(t, "0")
	remotePath := initBareRemote(t)
	remoteURL := "file://" + remotePath

	s.Login(t, "thomas")
	settingsPath := "/" + username + "/" + identifier + "/settings"
	s.Request(t, "POST", "/"+username+"/"+identifier+"/push-target", url.Values{
		"remote_url": {remoteURL},
	}, 302)

	target, err := db.GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Equal(t, db.GistPushStatusPending, target.Status)
	settingsResp := s.Request(t, "GET", settingsPath, nil, 200)
	settingsBody := settingsResp.Body
	t.Cleanup(func() { _ = settingsBody.Close() })
	require.Contains(t, readString(t, settingsBody), "Queued")

	actions.RunOnce(actions.PushGistTargets)

	target, err = db.GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Equal(t, db.GistPushStatusSucceeded, target.Status)
	settingsResp = s.Request(t, "GET", settingsPath, nil, 200)
	settingsBody = settingsResp.Body
	t.Cleanup(func() { _ = settingsBody.Close() })
	require.Contains(t, readString(t, settingsBody), "Synced")
	require.Empty(t, target.LastError)
	require.NotZero(t, target.LastPushedAt)

	require.Equal(t, "hello world", readRemoteFile(t, remotePath, "file.txt"))
	require.Equal(t, "other content", readRemoteFile(t, remotePath, "otherfile.txt"))

	remoteAuthors := gitLines(t, remotePath, "log", "--format=%an <%ae>")
	require.NotEmpty(t, remoteAuthors)
	for _, author := range remoteAuthors {
		require.Equal(t, "Opengist <opengist@localhost>", author)
		require.NotContains(t, author, "thomas")
	}

	s.Request(t, "POST", "/"+username+"/"+identifier+"/edit", url.Values{
		"name":    {"file.txt", "otherfile.txt"},
		"content": {"updated hello", "other content"},
	}, 302)

	target, err = db.GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Equal(t, db.GistPushStatusPending, target.Status)

	actions.RunOnce(actions.PushGistTargets)
	require.Equal(t, "updated hello", readRemoteFile(t, remotePath, "file.txt"))
	target, err = db.GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Equal(t, db.GistPushStatusSucceeded, target.Status)

	s.Request(t, "POST", "/"+username+"/"+identifier+"/push-target/remove", nil, 302)
	removedTarget, err := db.GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Nil(t, removedTarget)

	s.Request(t, "POST", "/"+username+"/"+identifier+"/edit", url.Values{
		"name":    {"file.txt", "otherfile.txt"},
		"content": {"after remove", "other content"},
	}, 302)
	actions.RunOnce(actions.PushGistTargets)
	require.Equal(t, "updated hello", readRemoteFile(t, remotePath, "file.txt"))

	settingsResp = s.Request(t, "GET", settingsPath, nil, 200)
	settingsBody = settingsResp.Body
	t.Cleanup(func() { _ = settingsBody.Close() })
	require.Contains(t, readString(t, settingsBody), "Repository URL")
	require.NotContains(t, readString(t, settingsBody), remotePath)
}

func TestGistPushTargetFailureAndRetry(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)
	push.RegisterEnqueuer()

	_, gist, username, identifier := s.CreateGist(t, "0")
	missingRemote := "file://" + filepath.Join(t.TempDir(), "missing.git")

	s.Login(t, "thomas")
	s.Request(t, "POST", "/"+username+"/"+identifier+"/push-target", url.Values{
		"remote_url": {missingRemote},
	}, 302)

	actions.RunOnce(actions.PushGistTargets)
	target, err := db.GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Equal(t, db.GistPushStatusFailed, target.Status)
	require.Equal(t, 1, target.Attempts)
	require.NotEmpty(t, target.LastError)
	require.Greater(t, target.NextAttemptAt, int64(0))

	remotePath := initBareRemote(t)
	remoteURL := "file://" + remotePath
	require.NoError(t, db.SaveGistPushTarget(gist.ID, remoteURL))
	s.Request(t, "POST", "/"+username+"/"+identifier+"/push-target/retry", nil, 302)
	actions.RunOnce(actions.PushGistTargets)

	target, err = db.GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Equal(t, db.GistPushStatusSucceeded, target.Status)
}

func TestAPIGistEditEnqueuesPushTarget(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)
	push.RegisterEnqueuer()

	_, gist, _, _ := s.CreateGist(t, "0")
	remotePath := initBareRemote(t)
	require.NoError(t, db.SaveGistPushTarget(gist.ID, "file://"+remotePath))
	actions.RunOnce(actions.PushGistTargets)

	s.Login(t, "thomas")
	token := s.CreateAccessToken(t, "gist-write", db.ReadWritePermission, db.ReadPermission)
	s.APIRequest(t, "PATCH", "/api/gists/"+gist.Uuid, token, map[string]any{
		"files": map[string]any{
			"file.txt": map[string]string{"content": "from api"},
		},
	}, 200)

	target, err := db.GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Equal(t, db.GistPushStatusPending, target.Status)

	actions.RunOnce(actions.PushGistTargets)
	require.Equal(t, "from api", readRemoteFile(t, remotePath, "file.txt"))
}

func TestCheckboxEditEnqueuesPushTarget(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)
	push.RegisterEnqueuer()

	_, gist, username, identifier := s.CreateGist(t, "0")
	remotePath := initBareRemote(t)
	require.NoError(t, db.SaveGistPushTarget(gist.ID, "file://"+remotePath))
	actions.RunOnce(actions.PushGistTargets)

	s.Login(t, "thomas")
	s.Request(t, "POST", "/"+username+"/"+identifier+"/edit", url.Values{
		"name":    {"file.txt", "otherfile.txt"},
		"content": {"- [ ] hello", "other content"},
	}, 302)
	actions.RunOnce(actions.PushGistTargets)

	s.Request(t, "PUT", "/"+username+"/"+identifier+"/checkbox", url.Values{
		"file":     {"file.txt"},
		"checkbox": {"1"},
	}, 200)

	target, err := db.GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Equal(t, db.GistPushStatusPending, target.Status)

	actions.RunOnce(actions.PushGistTargets)
	require.Contains(t, readRemoteFile(t, remotePath, "file.txt"), "[X]")
}

func TestGistPushTargetValidation(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)

	_, gist, username, identifier := s.CreateGist(t, "0")
	s.Login(t, "thomas")

	s.Request(t, "POST", "/"+username+"/"+identifier+"/push-target", url.Values{
		"remote_url": {"javascript:alert(1)"},
	}, 302)
	target, err := db.GetGistPushTarget(gist.ID)
	require.NoError(t, err)
	require.Nil(t, target)
}

func initBareRemote(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "remote.git")
	cmd := exec.Command("git", "init", "--bare", path)
	require.NoError(t, cmd.Run())
	return path
}

func readRemoteFile(t *testing.T, remote, name string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", remote, "show", "HEAD:"+name).Output()
	require.NoError(t, err)
	return string(out)
}

func gitLines(t *testing.T, dir string, args ...string) []string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	require.NoError(t, err)
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

func readString(t *testing.T, f io.Reader) string {
	t.Helper()
	data, err := io.ReadAll(f)
	require.NoError(t, err)
	return string(data)
}
